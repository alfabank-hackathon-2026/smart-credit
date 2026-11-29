// Package settlement owns the durable RUB ledger and frozen commercial attribution.
package settlement

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	opentypes "github.com/oapi-codegen/runtime/types"
	"google.golang.org/protobuf/proto"

	common "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	partner "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	api "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated/settlements"
)

type Service struct {
	DB  *pgxpool.Pool
	Now func() time.Time
	// Optional renderer override; production uses the embedded Cyrillic PDF renderer.
	RenderPayoutDocument func(api.PayoutDocument) ([]byte, error)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}
func New(db *pgxpool.Pool) *Service { return &Service{DB: db} }

// A single transactional advisory lock also serializes direct confirmation with
// the relay and period closure. No process-local lock protects financial state.
func lock(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(739172640)`)
	return err
}

func encode(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func money(n int64) common.Money { return common.Money{AmountKopecks: n, Currency: currencyRUB} }

func signed(n int64) common.SignedMoney {
	return common.SignedMoney{AmountKopecks: n, Currency: currencyRUB}
}

func month(t time.Time) string {
	return t.In(time.FixedZone("Europe/Moscow", 3*3600)).Format("2006-01")
}

func percentage(n int64, bps int) int64 {
	x := new(big.Int).Mul(big.NewInt(n), big.NewInt(int64(bps)))
	x.Add(x, big.NewInt(5000))
	return x.Div(x, big.NewInt(10000)).Int64()
}

// SnapshotTariff freezes the commercial terms when the director confirms a dossier.
func SnapshotTariff(ctx context.Context, tx pgx.Tx, partnerID string, fixedAt time.Time) (partner.Tariff, error) {
	if err := lock(ctx, tx); err != nil {
		return partner.Tariff{}, err
	}
	period := fixedAt.In(time.FixedZone("Europe/Moscow", 10800))
	start := time.Date(period.Year(), period.Month(), 1, 0, 0, 0, 0, period.Location()).AddDate(0, -1, 0)
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM settlement_financed_companies WHERE partner_id=$1 AND first_financed_on >= $2::date AND first_financed_on < $3::date`, partnerID, start.Format("2006-01-02"), start.AddDate(0, 1, 0).Format("2006-01-02")).Scan(&count); err != nil {
		return partner.Tariff{}, err
	}
	rate := 100
	if count >= 5 {
		rate = 110
	}
	return partner.Tariff{RuleVersion: 2, RateBps: rate, Currency: currencyRUB, Basis: "POSTED_DISBURSEMENT", Incentive: &partner.AcquisitionIncentive{QualifyingPeriod: start.Format("2006-01"), FinancedCompanies: count, TierThreshold: 5, Bonus: money(200000), MinimumFunded: money(10000000)}}, nil
}

// ConfirmAttribution supports historical linked events and prepared commercial fixtures.
func (s *Service) ConfirmAttribution(ctx context.Context, tx pgx.Tx, a *partnerpb.Attribution) error {
	return s.attachAttribution(ctx, tx, a, nil, 0)
}

// LinkConfirmed attaches the application to the commercial terms sealed with the director's consent.
func (s *Service) LinkConfirmed(ctx context.Context, tx pgx.Tx, a *partnerpb.Attribution, tariff partner.Tariff, expectedFunding int64) error {
	return s.attachAttribution(ctx, tx, a, &tariff, expectedFunding)
}

func (s *Service) attachAttribution(ctx context.Context, tx pgx.Tx, a *partnerpb.Attribution, frozen *partner.Tariff, expectedFunding int64) error {
	if err := lock(ctx, tx); err != nil {
		return err
	}
	if a == nil || a.Channel != partnerpb.Attribution_AGENT || a.FixedAt == nil || a.FixedAt.CheckValid() != nil {
		return errors.New("invalid attribution")
	}
	for _, id := range []string{a.ApplicationId, a.CaseId, a.PartnerId, a.OriginatingAgentId} {
		if _, err := uuid.Parse(id); err != nil {
			return fmt.Errorf("invalid attribution id: %w", err)
		}
	}
	var existing []byte
	err := tx.QueryRow(ctx, `SELECT tariff FROM settlement_attributions WHERE application_id=$1 AND case_id=$2 AND partner_id=$3 AND originating_agent_id=$4 AND fixed_at=$5`, a.ApplicationId, a.CaseId, a.PartnerId, a.OriginatingAgentId, a.FixedAt.AsTime()).Scan(&existing)
	if err == nil {
		return s.process(ctx, tx, a.ApplicationId)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if frozen == nil {
		tariff, err := SnapshotTariff(ctx, tx, a.PartnerId, a.FixedAt.AsTime())
		if err != nil {
			return err
		}
		frozen = &tariff
	}
	_, err = tx.Exec(ctx, `INSERT INTO settlement_attributions(application_id,case_id,partner_id,originating_agent_id,fixed_at,tariff,expected_funding) VALUES($1,$2,$3,$4,$5,$6,$7)`, a.ApplicationId, a.CaseId, a.PartnerId, a.OriginatingAgentId, a.FixedAt.AsTime(), encode(frozen), expectedFunding)
	if err != nil {
		return err
	}
	return s.process(ctx, tx, a.ApplicationId)
}

// Apply participates in the relay's inbox transaction; all pending source facts,
// ledger components and bank outcomes commit atomically with event acceptance.
func (s *Service) Apply(ctx context.Context, tx pgx.Tx, event *partnerpb.PartnerEvent) error {
	if event == nil || event.EventId == "" {
		return errors.New("event id required")
	}
	if err := lock(ctx, tx); err != nil {
		return err
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(event)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(b)
	var previous []byte
	err = tx.QueryRow(ctx, `SELECT payload_hash FROM settlement_events WHERE event_id=$1`, event.EventId).Scan(&previous)
	if err == nil {
		if !bytes.Equal(previous, hash[:]) {
			return errors.New("event identity conflict")
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO settlement_events(event_id,payload_hash) VALUES($1,$2)`, event.EventId, hash[:])
	if err != nil {
		return err
	}
	switch p := event.Payload.(type) {
	case *partnerpb.PartnerEvent_CaseLinked:
		return s.ConfirmAttribution(ctx, tx, p.CaseLinked.Attribution)
	case *partnerpb.PartnerEvent_AcquisitionQualified:
		return s.qualify(ctx, tx, p.AcquisitionQualified)
	case *partnerpb.PartnerEvent_DisbursementPosted:
		posting := p.DisbursementPosted
		if posting == nil || posting.Amount == nil || posting.Amount.Currency != currencyRUB {
			return errors.New("RUB posting required")
		}
		return s.post(ctx, tx, posting.ApplicationId, posting.LoanId, posting.PostingId, "", posting.Amount.AmountKopecks, posting.BusinessDate, "")
	case *partnerpb.PartnerEvent_DisbursementReversed:
		posting := p.DisbursementReversed
		if posting == nil || posting.Amount == nil || posting.Amount.Currency != currencyRUB || posting.OriginalPostingId == "" || posting.Reason == "" {
			return errors.New("invalid reversal")
		}
		return s.post(ctx, tx, posting.ApplicationId, posting.LoanId, posting.PostingId, posting.OriginalPostingId, posting.Amount.AmountKopecks, posting.BusinessDate, posting.Reason)
	case *partnerpb.PartnerEvent_PayoutResult:
		return s.payoutResult(ctx, tx, p.PayoutResult)
	default:
		return nil
	}
}

func (s *Service) qualify(ctx context.Context, tx pgx.Tx, q *partnerpb.AcquisitionQualified) error {
	if q == nil || q.BorrowerKey == "" || q.FixedAt == nil || q.FixedAt.CheckValid() != nil {
		return errors.New("invalid qualification")
	}
	var borrower string
	var eligible bool
	var fixed time.Time
	err := tx.QueryRow(ctx, `SELECT borrower_key,eligible,fixed_at FROM settlement_qualifications WHERE application_id=$1`, q.ApplicationId).Scan(&borrower, &eligible, &fixed)
	switch {
	case err == nil:
		if borrower != q.BorrowerKey || eligible != q.EligibleForNewCustomerBonus || !fixed.Equal(q.FixedAt.AsTime()) {
			return errors.New("qualification identity conflict")
		}
	case errors.Is(err, pgx.ErrNoRows):
		_, err = tx.Exec(ctx, `INSERT INTO settlement_qualifications(application_id,borrower_key,eligible,fixed_at) VALUES($1,$2,$3,$4)`, q.ApplicationId, q.BorrowerKey, q.EligibleForNewCustomerBonus, q.FixedAt.AsTime())
		if err != nil {
			return err
		}
	default:
		return err
	}
	return s.process(ctx, tx, q.ApplicationId)
}

func (s *Service) post(ctx context.Context, tx pgx.Tx, app, loan, id, original string, amount int64, date, reason string) error {
	if amount <= 0 {
		return errors.New("posting amount must be positive")
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return err
	}
	for _, id := range []string{app, loan, id} {
		if parsed, err := uuid.Parse(id); err != nil || parsed == uuid.Nil {
			return errors.New("invalid posting id")
		}
	}
	var count int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM settlement_postings WHERE posting_id=$1 AND application_id=$2 AND loan_id=$3 AND amount=$4 AND COALESCE(original_posting_id::text,'')=$5 AND business_date=$6::date AND reason=$7`, id, app, loan, amount, original, date, reason).Scan(&count)
	if err != nil {
		return err
	}
	if count == 1 {
		return nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO settlement_postings(posting_id,application_id,loan_id,amount,original_posting_id,business_date,reason) VALUES($1,$2,$3,$4,NULLIF($5,'')::uuid,$6::date,$7)`, id, app, loan, amount, original, date, reason)
	if err != nil {
		return err
	}
	return s.process(ctx, tx, app)
}

type attribution struct {
	app, caseID, partner, origin     uuid.UUID
	fixed                            time.Time
	tariff                           partner.Tariff
	funded, percent, bonus, expected int64
}

func loadAttribution(ctx context.Context, tx pgx.Tx, app string) (attribution, error) {
	var a attribution
	var b []byte
	err := tx.QueryRow(ctx, `SELECT application_id,case_id,partner_id,originating_agent_id,fixed_at,tariff,funded,percent_total,bonus_total,expected_funding FROM settlement_attributions WHERE application_id=$1`, app).Scan(&a.app, &a.caseID, &a.partner, &a.origin, &a.fixed, &b, &a.funded, &a.percent, &a.bonus, &a.expected)
	if err == nil {
		err = json.Unmarshal(b, &a.tariff)
	}
	return a, err
}

type posting struct {
	id, loan uuid.UUID
	original *uuid.UUID
	amount   int64
	date     time.Time
	reason   string
}

func targetAcquisitionBonus(a attribution, eligible bool) int64 {
	if eligible && a.tariff.RuleVersion >= 2 && a.funded >= 10000000 {
		return 200000
	}
	return 0
}

func (s *Service) process(ctx context.Context, tx pgx.Tx, app string) error {
	a, err := loadAttribution(ctx, tx, app)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var borrower string
	var eligible bool
	err = tx.QueryRow(ctx, `SELECT borrower_key,eligible FROM settlement_qualifications WHERE application_id=$1`, app).Scan(&borrower, &eligible)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT posting_id,loan_id,original_posting_id,amount,business_date,reason FROM settlement_postings WHERE application_id=$1 AND NOT processed ORDER BY (original_posting_id IS NOT NULL),sequence`, app)
	if err != nil {
		return err
	}
	var pending []posting
	for rows.Next() {
		var p posting
		if err := rows.Scan(&p.id, &p.loan, &p.original, &p.amount, &p.date, &p.reason); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, p)
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	for _, p := range pending {
		delta := p.amount
		if p.original != nil {
			var remaining int64
			err := tx.QueryRow(ctx, `SELECT o.amount-COALESCE((SELECT sum(r.amount) FROM settlement_postings r WHERE r.original_posting_id=o.posting_id AND r.processed),0) FROM settlement_postings o WHERE o.posting_id=$1 AND o.application_id=$2 AND o.loan_id=$3 AND o.processed AND o.original_posting_id IS NULL`, *p.original, app, p.loan).Scan(&remaining)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if p.amount > remaining {
				return errors.New("reversal exceeds original remaining amount")
			}
			delta = -p.amount
		}
		if delta > 0 && a.funded > int64(^uint64(0)>>1)-delta {
			return errors.New("funded amount overflow")
		}
		a.funded += delta
		target := percentage(a.funded, a.tariff.RateBps)
		if err := s.entry(ctx, tx, a, p, "PERCENT", target-a.percent); err != nil {
			return err
		}
		a.percent = target
		bonus := targetAcquisitionBonus(a, eligible)
		if err := s.entry(ctx, tx, a, p, "BONUS", bonus-a.bonus); err != nil {
			return err
		}
		a.bonus = bonus
		_, err = tx.Exec(ctx, `UPDATE settlement_postings SET processed=true WHERE posting_id=$1`, p.id)
		if err != nil {
			return err
		}
	}
	// An AQ decision can follow already-posted cash. Use the last economic fact as
	// the component key so replay cannot mint a second acquisition bonus.
	targetBonus := targetAcquisitionBonus(a, eligible)
	if targetBonus != a.bonus {
		var p posting
		err = tx.QueryRow(ctx, `SELECT posting_id,loan_id,original_posting_id,amount,business_date,reason FROM settlement_postings WHERE application_id=$1 AND processed ORDER BY sequence DESC LIMIT 1`, app).Scan(&p.id, &p.loan, &p.original, &p.amount, &p.date, &p.reason)
		if err != nil {
			return err
		}
		if err := s.entry(ctx, tx, a, p, "BONUS", targetBonus-a.bonus); err != nil {
			return err
		}
		a.bonus = targetBonus
	}
	_, err = tx.Exec(ctx, `UPDATE settlement_attributions SET funded=$2,percent_total=$3,bonus_total=$4 WHERE application_id=$1`, app, a.funded, a.percent, a.bonus)
	if err != nil {
		return err
	}
	if borrower != "" && a.funded > 0 {
		_, err = tx.Exec(ctx, `INSERT INTO settlement_financed_companies(partner_id,borrower_key,first_financed_on) SELECT $1,$2,min(business_date) FROM settlement_postings WHERE application_id=$3 AND processed AND original_posting_id IS NULL HAVING min(business_date) IS NOT NULL ON CONFLICT(partner_id,borrower_key) DO UPDATE SET first_financed_on=LEAST(settlement_financed_companies.first_financed_on,EXCLUDED.first_financed_on)`, a.partner, borrower, app)
	}
	return err
}

func (s *Service) entry(ctx context.Context, tx pgx.Tx, a attribution, p posting, component string, delta int64) error {
	if delta == 0 {
		return nil
	}
	kind := partner.EntryKind("ACCRUAL")
	if component == "BONUS" {
		kind = "NEW_CUSTOMER_BONUS"
	}
	if p.original != nil {
		kind = "REVERSAL"
	}
	e := partner.WalletEntry{Id: uuid.New(), ApplicationId: a.app, CaseId: a.caseID, LoanId: &p.loan, PostingId: &p.id, PostedOn: &opentypes.Date{Time: p.date}, Amount: signed(delta), BasisAmount: ptr(money(p.amount)), Kind: kind, RecordedAt: time.Now().UTC(), Tariff: &a.tariff}
	if p.original != nil {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM settlement_entries WHERE posting_id=$1 AND component=$2`, *p.original, component).Scan(&id)
		if err == nil {
			e.OriginalEntryId = &id
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		e.Reason = &p.reason
	}
	_, err := tx.Exec(ctx, `INSERT INTO settlement_entries(id,partner_id,application_id,case_id,posting_id,component,amount,business_date,payload) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, e.Id, a.partner, a.app, a.caseID, p.id, component, delta, p.date, encode(e))
	return err
}
func ptr[T any](v T) *T { return &v }
func (s *Service) payoutResult(ctx context.Context, tx pgx.Tx, result *partnerpb.PartnerPayoutResult) error {
	if result == nil {
		return errors.New("missing payout result")
	}
	var b []byte
	if err := tx.QueryRow(ctx, `SELECT payload FROM settlement_payouts WHERE id=$1`, result.PayoutId).Scan(&b); err != nil {
		return err
	}
	var p partner.Payout
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if p.Status == statusPaid {
		return nil
	}
	if p.AttemptId.String() != result.AttemptId {
		return nil
	}
	switch r := result.Result.(type) {
	case *partnerpb.PartnerPayoutResult_Paid:
		if r.Paid == nil || r.Paid.ConfirmedAt == nil || r.Paid.ConfirmedAt.CheckValid() != nil {
			return errors.New("bank confirmation required")
		}
		id, err := uuid.Parse(r.Paid.MockTransferId)
		if err != nil || id == uuid.Nil {
			return errors.New("invalid transfer id")
		}
		p.Status = statusPaid
		p.ConfirmedAt = ptr(r.Paid.ConfirmedAt.AsTime())
		p.MockTransferId = &id
		p.Reason = nil
	case *partnerpb.PartnerPayoutResult_FailureReason:
		p.Status = statusFailed
		p.Reason = &r.FailureReason
	case *partnerpb.PartnerPayoutResult_UnknownReason:
		p.Status = "UNKNOWN"
		p.Reason = &r.UnknownReason
	default:
		return errors.New("missing bank outcome")
	}
	p.Version++
	if _, err := tx.Exec(ctx, `UPDATE settlement_payouts SET payload=$2 WHERE id=$1`, p.Id, encode(p)); err != nil {
		return err
	}
	var statement partner.Statement
	if err := tx.QueryRow(ctx, `SELECT payload FROM settlement_statements WHERE id=$1`, p.StatementId).Scan(&b); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &statement); err != nil {
		return err
	}
	statement.Version++
	switch p.Status {
	case statusPaid:
		statement.Status = statusPaid
	case statusFailed:
		statement.Status = statusApproved
	}
	_, err := tx.Exec(ctx, `UPDATE settlement_statements SET payload=$2 WHERE id=$1`, statement.Id, encode(statement))
	return err
}
