package settlement

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-pdf/fpdf"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/image/font/gofont/goregular"

	common "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	partner "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	api "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated/settlements"
)

type documentFile struct {
	name    string
	content []byte
}

// The request attests only facts owned by this service. Bank account requisites
// are resolved separately by bank-service and are not available at request time.
func (s *Service) createPayoutDocument(ctx context.Context, tx pgx.Tx, p partner.Payout, st partner.Statement) error {
	var legal string
	if err := tx.QueryRow(ctx, `SELECT legal_name FROM settlement_partners WHERE id=$1 FOR SHARE`, p.PartnerId).Scan(&legal); err != nil {
		return err
	}
	d := api.PayoutDocument{
		Id: uuid.New(), PayoutId: p.Id, PartnerId: p.PartnerId, Number: "PR-" + p.Id.String(), CreatedAt: p.RequestedAt, Status: api.PENDING,
		Snapshot: api.PayoutDocumentSnapshot{
			BankName: "Демонстрационный банк Smart Credit", RecipientLegalName: legal, RecipientPartnerId: p.PartnerId, Amount: p.Amount, RequestedAt: p.RequestedAt,
			Basis:          "Выплата накопленного партнёрского вознаграждения по согласованному реестру. Не является выдачей кредита.",
			RequisitesNote: "Документ фиксирует юридическое имя и идентификатор получателя. Банковский счёт и БИК в этой заявке не указаны.",
			Statements:     []api.PayoutDocumentStatement{},
		},
	}
	seen := map[uuid.UUID]bool{}
	for {
		if seen[st.Id] || st.PartnerId != p.PartnerId {
			return errors.New("invalid settlement carry chain")
		}
		seen[st.Id] = true
		line := api.PayoutDocumentStatement{Id: st.Id, Period: st.Period, Total: st.Total, OpeningCarry: st.OpeningCarry, EntryNet: signed(0)}
		if err := tx.QueryRow(ctx, `SELECT count(*),COALESCE(sum(amount),0) FROM settlement_entries WHERE statement_id=$1 AND partner_id=$2`, st.Id, p.PartnerId).Scan(&line.EntryCount, &line.EntryNet.AmountKopecks); err != nil {
			return err
		}
		// Checked in PostgreSQL numeric to avoid overflow while verifying signed sums.
		var balanced bool
		if err := tx.QueryRow(ctx, `SELECT $1::numeric+$2::numeric=$3::numeric`, line.EntryNet.AmountKopecks, st.OpeningCarry.AmountKopecks, st.Total.AmountKopecks).Scan(&balanced); err != nil {
			return err
		}
		if !balanced {
			return errors.New("settlement total does not match entries and carry")
		}
		d.Snapshot.Statements = append(d.Snapshot.Statements, line)
		if st.OpeningCarry.AmountKopecks == 0 {
			break
		}
		if st.PreviousStatementId == nil {
			return errors.New("missing carried statement")
		}
		previous, err := statement(ctx, tx, *st.PreviousStatementId, scope{partner: p.PartnerId})
		if err != nil {
			return err
		}
		if previous.Status != statusCarriedForward || previous.Total.AmountKopecks != st.OpeningCarry.AmountKopecks {
			return errors.New("invalid carried balance")
		}
		st = previous
	}
	if _, err := tx.Exec(ctx, `INSERT INTO settlement_payout_documents(id,payout_id,partner_id,number,created_at,snapshot,status) VALUES($1,$2,$3,$4,$5,$6,'PENDING')`, d.Id, d.PayoutId, d.PartnerId, d.Number, d.CreatedAt, encode(d.Snapshot)); err != nil {
		return err
	}
	_, err := s.generateDocument(ctx, tx, &d)
	return err
}

// Rendering errors persist FAILED while the original payout transaction commits.
// Recovery touches only this row, never settlement entries, payouts or outbox.
func (s *Service) generateDocument(ctx context.Context, tx pgx.Tx, d *api.PayoutDocument) ([]byte, error) {
	render := s.RenderPayoutDocument
	if render == nil {
		render = renderPayoutDocument
	}
	content, err := render(*d)
	if err != nil || !documentdelivery.ValidPDFUpload(content) {
		d.Status = api.FAILED
		_, dbErr := tx.Exec(ctx, `UPDATE settlement_payout_documents SET status='FAILED' WHERE id=$1`, d.Id)
		return nil, dbErr
	}
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	if _, err = tx.Exec(ctx, `UPDATE settlement_payout_documents SET status='READY',content=$2,sha256=$3 WHERE id=$1`, d.Id, content, digest); err != nil {
		return nil, err
	}
	d.Status = api.READY
	d.Sha256 = &digest
	return content, nil
}

func scanDocument(row pgx.Row, content *[]byte) (api.PayoutDocument, error) {
	var d api.PayoutDocument
	var snapshot []byte
	err := row.Scan(&d.Id, &d.PayoutId, &d.PartnerId, &d.Number, &d.CreatedAt, &snapshot, &d.Status, &d.Sha256, content)
	if err == nil {
		err = json.Unmarshal(snapshot, &d.Snapshot)
	}
	return d, err
}

const documentColumns = `id,payout_id,partner_id,number,created_at,snapshot,status,sha256`

func (h *Handler) ListPartnerPayoutDocuments(w http.ResponseWriter, r *http.Request, p api.ListPartnerPayoutDocumentsParams) {
	h.listPayoutDocuments(w, r, p.PayoutId, p.Cursor, p.Limit)
}

func (h *Handler) ListSettlementPayoutDocuments(w http.ResponseWriter, r *http.Request, p api.ListSettlementPayoutDocumentsParams) {
	h.listPayoutDocuments(w, r, p.PayoutId, p.Cursor, p.Limit)
}

func (h *Handler) listPayoutDocuments(w http.ResponseWriter, r *http.Request, payoutID *uuid.UUID, c *common.Cursor, l *common.Limit) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		id, n, err := page(c, l)
		if err != nil {
			return result{}, err
		}
		if payoutID != nil {
			if _, err := payout(ctx, tx, *payoutID, sc); err != nil {
				return result{}, err
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+documentColumns+`,NULL::bytea FROM settlement_payout_documents WHERE ($1::uuid IS NULL OR partner_id=$1) AND ($2::uuid IS NULL OR payout_id=$2) AND id>$3 ORDER BY id LIMIT $4`, optionalPartner(sc), payoutID, id, n+1)
		if err != nil {
			return result{}, err
		}
		defer rows.Close()
		v := api.PayoutDocumentPage{Items: []api.PayoutDocument{}}
		for rows.Next() {
			var content []byte
			d, err := scanDocument(rows, &content)
			if err != nil {
				return result{}, err
			}
			v.Items = append(v.Items, d)
		}
		if len(v.Items) > n {
			v.Items = v.Items[:n]
			v.NextCursor = cursor(v.Items[n-1].Id)
		}
		return result{body: v}, rows.Err()
	})
}

func (h *Handler) DownloadPartnerPayoutDocument(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.downloadPayoutDocument(w, r, id)
}

func (h *Handler) DownloadSettlementPayoutDocument(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.downloadPayoutDocument(w, r, id)
}

func (h *Handler) downloadPayoutDocument(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		var content []byte
		d, err := scanDocument(tx.QueryRow(ctx, `SELECT `+documentColumns+`,content FROM settlement_payout_documents WHERE id=$1 AND ($2::uuid IS NULL OR partner_id=$2) FOR UPDATE`, id, optionalPartner(sc)), &content)
		if err != nil {
			return result{}, err
		}
		if d.Status != api.READY {
			content, err = h.service.generateDocument(ctx, tx, &d)
			if err != nil {
				return result{}, err
			}
		}
		if d.Status != api.READY {
			return result{failureCode: "DOCUMENT_GENERATION_FAILED"}, nil
		}
		sum := sha256.Sum256(content)
		if d.Sha256 == nil || hex.EncodeToString(sum[:]) != *d.Sha256 {
			return result{}, errors.New("payout PDF integrity mismatch")
		}
		return result{file: &documentFile{name: d.Number + ".pdf", content: content}, etag: `"` + *d.Sha256 + `"`}, nil
	})
}

func rubles(n int64) string {
	// Format signed kopecks without floating point or negating MinInt64.
	whole, frac := n/100, n%100
	if frac < 0 {
		frac = -frac
	}
	sign := ""
	if n < 0 && whole == 0 {
		sign = "-"
	}
	return fmt.Sprintf("%s%d,%02d руб.", sign, whole, frac)
}

func renderPayoutDocument(d api.PayoutDocument) ([]byte, error) {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetCatalogSort(true)
	pdf.SetCreationDate(d.CreatedAt)
	pdf.SetModificationDate(d.CreatedAt)
	pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	pdf.SetMargins(18, 18, 18)
	pdf.SetAutoPageBreak(true, 18)
	pdf.AddPage()
	pdf.SetFont("Go", "", 16)
	pdf.MultiCell(0, 8, "Заявка на выплату вознаграждения", "", "L", false)
	pdf.SetFont("Go", "", 10)
	line := func(s string) { pdf.MultiCell(0, 6, s, "", "L", false); pdf.Ln(1) }
	line("№ " + d.Number)
	line("Дата заявки: " + d.Snapshot.RequestedAt.In(time.FixedZone("Europe/Moscow", 3*3600)).Format("02.01.2006 15:04:05 MST"))
	line("Банк: " + d.Snapshot.BankName)
	line("Получатель: " + d.Snapshot.RecipientLegalName)
	line("Идентификатор получателя: " + d.Snapshot.RecipientPartnerId.String())
	line("Сумма к выплате: " + rubles(d.Snapshot.Amount.AmountKopecks))
	line("Идентификатор выплаты: " + d.PayoutId.String())
	line("Основание: " + d.Snapshot.Basis)
	line(d.Snapshot.RequisitesNote)
	line("Состав основания (перенос отражён отдельно и не является новым начислением):")
	for _, st := range d.Snapshot.Statements {
		line(fmt.Sprintf("Реестр %s за %s\nНачислений/корректировок: %d; сумма записей: %s\nВходящий перенос: %s; итог реестра: %s", st.Id, st.Period, st.EntryCount, rubles(st.EntryNet.AmountKopecks), rubles(st.OpeningCarry.AmountKopecks), rubles(st.Total.AmountKopecks)))
	}
	pdf.Ln(3)
	line("Демонстрационный документ. Не является платёжным поручением, юридически значимым актом или подтверждением получения денег. Фиксирует только запрос выплаты; не подтверждает исполнение перевода независимо от его текущего статуса.")
	var b bytes.Buffer
	if err := pdf.Output(&b); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
