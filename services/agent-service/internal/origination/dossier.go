package origination

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/oapi-codegen/runtime/types"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
)

func readUpload(w http.ResponseWriter, r *http.Request) (*fileResult, error) {
	r.Body = http.MaxBytesReader(w, r.Body, documentdelivery.MaxSize+(128<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, invalid
	}
	var upload fileResult
	fields := make(map[string]string, 3)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err == nil {
			err = readUploadPart(part, &upload, fields)
		}
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				return nil, failure{413, "DOCUMENT_TOO_LARGE"}
			}
			var rejected failure
			if errors.As(err, &rejected) {
				return nil, rejected
			}
			return nil, invalid
		}
	}
	if len(upload.content) == 0 {
		return nil, invalid
	}
	if !documentdelivery.ValidPDFUpload(upload.content) {
		return nil, failure{415, "PDF_REQUIRED"}
	}
	kind := common.DocumentType(fields["document_type"])
	if !kind.Valid() {
		return nil, invalid
	}
	var period *common.DatePeriod
	from, to := fields["coverage_from"], fields["coverage_to"]
	if from != "" || to != "" {
		first, e1 := time.Parse(time.DateOnly, from)
		last, e2 := time.Parse(time.DateOnly, to)
		if e1 != nil || e2 != nil || last.Before(first) {
			return nil, invalid
		}
		period = &common.DatePeriod{From: types.Date{Time: first}, To: types.Date{Time: last}}
	}
	n := int64(len(upload.content))
	mime := "application/pdf"
	digest := sha256.Sum256(upload.content)
	upload.meta = common.DocumentMetadata{
		Id: uuid.New(), DocumentType: kind, CoveragePeriod: period, ContentType: &mime,
		FileName: upload.meta.FileName, IsMock: true, Sha256: hex.EncodeToString(digest[:]), SizeBytes: &n, UploadedAt: time.Now().UTC(),
	}
	return &upload, nil
}

func readUploadPart(part *multipart.Part, upload *fileResult, fields map[string]string) error {
	field := part.FormName()
	name := part.FileName()
	switch field {
	case "file":
		if upload.meta.FileName != "" || name == "" || filepath.Base(name) != name || strings.ContainsAny(name, "\r\n\\") || len(name) > 256 {
			return invalid
		}
		data, err := io.ReadAll(io.LimitReader(part, documentdelivery.MaxSize+1))
		if err != nil {
			return err
		}
		if len(data) > documentdelivery.MaxSize {
			return failure{413, "DOCUMENT_TOO_LARGE"}
		}
		upload.meta.FileName = name
		upload.content = data
	case "document_type", "coverage_from", "coverage_to":
		if _, seen := fields[field]; seen || name != "" {
			return invalid
		}
		// Enum and ISO date fields are short; reject oversized metadata before buffering it.
		const maxField = 64
		data, err := io.ReadAll(io.LimitReader(part, maxField+1))
		if err != nil {
			return err
		}
		if len(data) > maxField {
			return invalid
		}
		fields[field] = string(data)
	default:
		return invalid
	}
	return nil
}

func (c *call) dossier() (partner.Dossier, error) {
	d := partner.Dossier{CaseId: c.kase.Id, Documents: []common.DocumentMetadata{}, Issues: []partner.DossierIssue{}}
	err := c.tx.QueryRow(c.ctx, "SELECT dossier_version,draft,collection_options FROM partner_cases WHERE id=$1", c.kase.Id).Scan(&d.Version, &d.Draft, &d.CollectionOptions)
	if err != nil {
		return d, err
	}
	rows, err := c.tx.Query(c.ctx, "SELECT metadata FROM partner_documents WHERE case_id=$1 AND NOT removed ORDER BY metadata->>'uploaded_at',id", c.kase.Id)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var meta common.DocumentMetadata
		if e := rows.Scan(&meta); e != nil {
			return d, e
		}
		d.Documents = append(d.Documents, meta)
	}
	if d.Draft.ProductId == nil {
		d.Issues = append(d.Issues, partner.DossierIssue{Code: "MISSING_PRODUCT", Severity: "BLOCKING", Message: "Выберите опубликованный продукт перед приглашением."})
	}
	return d, rows.Err()
}

func (h *Handler) getDossier(c *call) (result, error) {
	d, err := c.dossier()
	return jsonResult(200, d.Version, d), err
}

func (c *call) editing() (partner.Dossier, error) {
	d, err := c.dossier()
	if err != nil {
		return d, err
	}
	if c.kase.AssignedAgentId == nil || (c.kase.Status != partner.CaseStatusINPROGRESS && c.kase.Status != partner.CaseStatusAWAITINGCLIENT) || c.expected != d.Version {
		return d, conflict
	}
	return d, nil
}

func covers(d common.DocumentMetadata, i partner.CollectionItemSpec) bool {
	if i.DocumentType == nil || *i.DocumentType != d.DocumentType {
		return false
	}
	if i.Period == nil {
		return true
	}
	return d.CoveragePeriod != nil && !d.CoveragePeriod.From.After(i.Period.From.Time) && !d.CoveragePeriod.To.Before(i.Period.To.Time)
}

func validateDraft(d partner.Dossier, inn string) error {
	f := d.Draft.Fields
	if f != nil {
		if f.Company != nil && f.Company.Inn != inn {
			return rule
		}
		if f.TermMonths != nil && *f.TermMonths < 1 || f.Amount != nil && (f.Amount.Currency != "RUB" || f.Amount.AmountKopecks <= 0) || f.Purpose != nil && !f.Purpose.Valid() {
			return rule
		}
	}
	if err := validateSources(d); err != nil {
		return err
	}
	if d.Draft.RequestFromClient == nil {
		return nil
	}
	if len(*d.Draft.RequestFromClient) > 100 {
		return rule
	}
	seen := map[string]bool{}
	for _, item := range *d.Draft.RequestFromClient {
		if seen[item.RequirementId] || partnercheck.Validate(item) != nil {
			return rule
		}
		seen[item.RequirementId] = true
		if !slices.ContainsFunc(d.CollectionOptions, func(o partner.CollectionOption) bool { return o.Item.RequirementId == item.RequirementId }) {
			return rule
		}
		if slices.ContainsFunc(d.Documents, func(doc common.DocumentMetadata) bool { return covers(doc, item) }) {
			return rule
		}
		if item.FieldPath != nil && *item.FieldPath == "form.purpose_description" && f != nil && f.PurposeDescription != nil && strings.TrimSpace(*f.PurposeDescription) != "" {
			return rule
		}
	}
	return nil
}

func validateSources(d partner.Dossier) error {
	if d.Draft.Sources != nil {
		seen := map[string]bool{}
		for _, src := range *d.Draft.Sources {
			if src.ObservedAt.IsZero() || !src.Kind.Valid() || !strings.HasPrefix(src.Field, "/") || seen[src.Field] {
				return rule
			}
			seen[src.Field] = true
			if src.Kind == "UPLOADED_DOCUMENT" && src.DocumentId == nil {
				return rule
			}
			if src.DocumentId != nil && !slices.ContainsFunc(d.Documents, func(doc common.DocumentMetadata) bool { return doc.Id == *src.DocumentId }) {
				return rule
			}
		}
	}
	return nil
}

func (h *Handler) replaceDossier(c *call) (result, error) {
	d, err := c.editing()
	if err != nil {
		return result{}, err
	}
	var draft partner.DossierDraft
	if decode(c.raw, &draft) != nil {
		return result{}, invalid
	}
	if (draft.ProductId == nil) != (draft.ProductVersion == nil) {
		return result{}, rule
	}
	if draft.ProductId != nil {
		products, err := h.products(c)
		if err != nil {
			return result{}, err
		}
		if !slices.ContainsFunc(products.Items, func(p common.Product) bool { return p.Id == *draft.ProductId && p.Version == *draft.ProductVersion }) {
			return result{}, rule
		}
		d.CollectionOptions = partnercheck.Options(c.kase.CreatedAt)
	} else {
		d.CollectionOptions = []partner.CollectionOption{}
	}
	d.Draft = draft
	return h.saveDossier(c, d)
}

func (h *Handler) saveDossier(c *call, d partner.Dossier) (result, error) {
	var inn string
	if err := c.tx.QueryRow(c.ctx, "SELECT inn FROM partner_prospects WHERE id=$1", c.kase.ProspectId).Scan(&inn); err != nil {
		return result{}, err
	}
	if err := validateDraft(d, inn); err != nil {
		return result{}, err
	}
	if _, err := c.tx.Exec(c.ctx, "UPDATE partner_invitations SET status='REVOKED',version=version+1 WHERE case_id=$1 AND status='PENDING'", c.kase.Id); err != nil {
		return result{}, err
	}
	_, err := c.tx.Exec(c.ctx, `UPDATE partner_cases SET draft=$2,collection_options=$3,dossier_version=dossier_version+1,version=version+1,updated_at=now(),status='IN_PROGRESS',invitation_id=NULL WHERE id=$1`, c.kase.Id, d.Draft, d.CollectionOptions)
	if err != nil {
		return result{}, err
	}
	return h.getDossier(c)
}

func (h *Handler) uploadDocument(c *call) (result, error) {
	d, err := c.editing()
	if err != nil {
		return result{}, err
	}
	if c.upload == nil {
		return result{}, invalid
	}
	_, err = c.tx.Exec(c.ctx, "INSERT INTO partner_documents(id,case_id,metadata,content) VALUES($1,$2,$3,$4)", c.upload.meta.Id, c.kase.Id, c.upload.meta, c.upload.content)
	if err != nil {
		return result{}, err
	}
	d.Documents = append(d.Documents, c.upload.meta)
	return h.saveDossier(c, d)
}

func (h *Handler) removeDocument(c *call) (result, error) {
	d, err := c.editing()
	if err != nil {
		return result{}, err
	}
	id, err := uuid.Parse(c.PathValue("document_id"))
	if err != nil {
		return result{}, missing
	}
	tag, err := c.tx.Exec(c.ctx, "UPDATE partner_documents SET removed=true WHERE id=$1 AND case_id=$2 AND NOT removed", id, c.kase.Id)
	if err != nil {
		return result{}, err
	}
	if tag.RowsAffected() == 0 {
		return result{}, missing
	}
	d.Documents = slices.DeleteFunc(d.Documents, func(meta common.DocumentMetadata) bool { return meta.Id == id })
	if d.Draft.Sources != nil {
		src := slices.DeleteFunc(*d.Draft.Sources, func(f partner.FieldSource) bool { return f.DocumentId != nil && *f.DocumentId == id })
		d.Draft.Sources = &src
	}
	return h.saveDossier(c, d)
}

func (h *Handler) download(c *call) (result, error) {
	id, err := uuid.Parse(c.PathValue("document_id"))
	if err != nil {
		return result{}, missing
	}
	var f fileResult
	err = c.tx.QueryRow(c.ctx, "SELECT metadata,content FROM partner_documents WHERE case_id=$1 AND id=$2 AND NOT removed", c.kase.Id, id).Scan(&f.meta, &f.content)
	return result{file: &f}, err
}
