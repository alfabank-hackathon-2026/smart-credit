package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func workspaceScope(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand) ([]string, bool, error) {
	var scope []string
	err := tx.QueryRow(ctx, `SELECT r.allowed_items FROM client_assistances a JOIN agent_representations r ON r.id=a.representation_id WHERE a.id=$1 AND r.partner_id=$2 AND r.revoked_at IS NULL AND r.expires_at>clock_timestamp() FOR SHARE OF r`, c.AssistanceID, c.PartnerID).Scan(&scope)
	if errors.Is(err, pgx.ErrNoRows) {
		var bound bool
		if e := tx.QueryRow(ctx, `SELECT representation_id IS NOT NULL FROM client_assistances WHERE id=$1`, c.AssistanceID).Scan(&bound); e != nil {
			return nil, false, e
		}
		if bound {
			return nil, false, domain.ErrAssistanceNotFound
		}
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	rows, err := tx.Query(ctx, `SELECT selector FROM partner_collection_tasks t JOIN client_assistances a ON a.application_id=t.application_id WHERE a.id=$1 AND t.privacy_revoked`, c.AssistanceID)
	if err != nil {
		return nil, false, err
	}
	type privateItem struct {
		RequirementId string  `json:"requirement_id"`
		DocumentType  *string `json:"document_type"`
		FieldPath     *string `json:"field_path"`
	}
	hidden, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (privateItem, error) {
		var v privateItem
		err := row.Scan(&v)
		return v, err
	})
	if err != nil {
		return nil, false, err
	}
	for _, item := range hidden {
		scope = slices.DeleteFunc(scope, func(v string) bool {
			return v == item.RequirementId || item.FieldPath != nil && v == *item.FieldPath
		})
		// Explicit privacy wins over a broad document-type grant and over
		// another grant for the same requirement. Keep the deny selector.
		scope = append(scope, "private:requirement:"+item.RequirementId)
		if item.DocumentType != nil {
			// An old unbound file cannot be safely attributed to a distinct
			// public position of the same type.
			scope = append(scope, "private:unbound-type:"+*item.DocumentType)
		}
	}
	return scope, true, nil
}

func permittedDocument(d common.DocumentMetadata, scope []string) bool {
	if d.RequirementId == nil && slices.Contains(scope, "private:unbound-type:"+string(d.DocumentType)) {
		return false
	}
	if d.RequirementId != nil && slices.Contains(scope, "private:requirement:"+*d.RequirementId) {
		return false
	}
	return d.RequirementId != nil && slices.Contains(scope, *d.RequirementId) || slices.Contains(scope, string(d.DocumentType))
}

func maskProfile(p *common.CompanyProfile, scope []string) {
	if !slices.Contains(scope, "company.legal_form") {
		p.LegalForm = nil
	}
	if !slices.Contains(scope, "company.obligations_as_of") {
		p.ObligationsAsOf = nil
	}
	if !slices.Contains(scope, "company.financial_basis") {
		p.FinancialBasis = nil
	}
	if !slices.Contains(scope, "company.revenue_12m") {
		p.Revenue12m = nil
	}
	if !slices.Contains(scope, "company.profit_12m") {
		p.Profit12m = nil
	}
	if !slices.Contains(scope, "company.obligations") {
		p.Obligations = nil
		p.ObligationsAsOf = nil
	}
	if !slices.Contains(scope, "company.tax_periods") {
		p.TaxPeriods = nil
	}
	if !slices.Contains(scope, "company.financial_period") {
		p.FinancialPeriod = nil
		p.FinancialBasis = nil
	}
}

func privateWorkspace(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, w model.WorkflowWorkspace) (model.WorkflowWorkspace, error) {
	if !c.Agent {
		return w, nil
	}
	scope, documented, err := workspaceScope(ctx, tx, c)
	if err != nil {
		return w, err
	}
	if !documented {
		return w, nil
	}
	// Copy before redaction: financial validation and the durable borrower snapshot
	// still use the complete actual values within this transaction.
	raw, err := json.Marshal(w)
	if err != nil {
		return w, err
	}
	var out model.WorkflowWorkspace
	if err = json.Unmarshal(raw, &out); err != nil {
		return w, err
	}
	return redactWorkspace(out, scope), nil
}

func redactWorkspace(out model.WorkflowWorkspace, scope []string) model.WorkflowWorkspace {
	maskProfile(&out.Profile, scope)
	if !slices.Contains(scope, "form.purpose_description") {
		out.Need.PurposeDescription = nil
	}
	if !slices.Contains(scope, "form.amount") {
		out.Need.RequestedAmountKopecks = nil
	}
	if !slices.Contains(scope, "form.term_months") {
		out.Need.RequestedTermMonths = nil
	}
	if !slices.Contains(scope, "form.purpose") {
		out.Need.Purpose = nil
	}
	maskApplication := func(a *common.ClientApplication) {
		if a == nil {
			return
		}
		maskProfile(&a.Company, scope)
		maskPatch(a.DraftFields, scope)
		if a.Form != nil {
			// Required form fields cannot be omitted individually. Expose a
			// partial draft containing only permitted fields instead.
			f := a.Form
			a.DraftFields = &common.ApplicationFormPatch{Amount: &f.Amount, TermMonths: &f.TermMonths, Purpose: &f.Purpose, PurposeDescription: f.PurposeDescription, CreditRequest: f.CreditRequest}
			maskPatch(a.DraftFields, scope)
			a.Form = nil
		}
		if !slices.Contains(scope, "form.purpose_description") {
			a.PurposeDescription = nil
		}
		// Security descriptions, provider facts and references may originate
		// in private evidence; terms remain available through the offer.
		a.Securities = nil
		a.NextAction = "Действия по заявке доступны в кабинете сопровождения."
		a.Documents = slices.DeleteFunc(a.Documents, func(d common.DocumentMetadata) bool { return !permittedDocument(d, scope) })
		a.RequirementsPlan = nil
		a.PublicReason = nil
		if a.Offer != nil {
			a.Offer.Explanation = "Условия банка"
		}
		if a.InfoRequest != nil {
			a.InfoRequest.Message = "Банк запросил дополнительные сведения. Приватные позиции клиент передаёт напрямую."
			a.InfoRequest.RequiredFields = nil
			a.InfoRequest.RequiredDocumentTypes = nil
			a.InfoRequest.Requirements = nil
		}
	}
	maskApplication(out.Application)
	out.PreparedDocuments = slices.DeleteFunc(out.PreparedDocuments, func(d common.DocumentMetadata) bool { return !permittedDocument(d, scope) })
	out.RecommendationCheck = nil
	if out.Recommendation != nil {
		out.Recommendation.NoMatchProducts = nil
		out.Recommendation.Comment = nil
		out.Recommendation.Input.Reason = "Рекомендация агента"
	}
	if out.ChangeSet != nil {
		maskApplication(&out.ChangeSet.Before)
		maskPatch(out.ChangeSet.Input.Patch, scope)
		out.ChangeSet.Comment = nil
		visibleIDs := []uuid.UUID{}
		for _, d := range out.ChangeSet.Documents {
			if permittedDocument(d, scope) {
				visibleIDs = append(visibleIDs, d.Id)
			}
		}
		out.ChangeSet.Input.DocumentIds = visibleIDs
		if bindings := out.ChangeSet.Input.DocumentBindings; bindings != nil {
			filtered := slices.DeleteFunc(*bindings, func(b flow.DocumentBinding) bool { return !slices.Contains(visibleIDs, b.DocumentId) })
			out.ChangeSet.Input.DocumentBindings = &filtered
		}
		out.ChangeSet.Documents = slices.DeleteFunc(out.ChangeSet.Documents, func(d common.DocumentMetadata) bool { return !permittedDocument(d, scope) })
	}
	for i := range out.DocumentRequests {
		out.DocumentRequests[i].Items = slices.DeleteFunc(out.DocumentRequests[i].Items, func(item model.DocumentRequirement) bool {
			d := common.DocumentMetadata{DocumentType: item.DocumentType, RequirementId: item.RequirementID}
			return !permittedDocument(d, scope)
		})
		for j := range out.DocumentRequests[i].Items {
			item := &out.DocumentRequests[i].Items[j]
			item.Documents = slices.DeleteFunc(item.Documents, func(d common.DocumentMetadata) bool { return !permittedDocument(d, scope) })
		}
	}
	return out
}

func maskPatch(p *common.ApplicationFormPatch, scope []string) {
	if p == nil {
		return
	}
	if p.Company != nil {
		maskProfile(p.Company, scope)
	}
	if !slices.Contains(scope, "form.amount") {
		p.Amount = nil
	}
	if !slices.Contains(scope, "form.term_months") {
		p.TermMonths = nil
	}
	if !slices.Contains(scope, "form.purpose") {
		p.Purpose = nil
	}
	if !slices.Contains(scope, "form.purpose_description") {
		p.PurposeDescription = nil
	}
	if !slices.Contains(scope, "form.credit_request") {
		p.CreditRequest = nil
	}
}

func checkPackagePrivacy(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand) error {
	if !c.Agent {
		return nil
	}
	scope, documented, err := workspaceScope(ctx, tx, c)
	if err != nil {
		return err
	}
	if !documented {
		return nil
	}
	if c.Package != nil && c.Package.Patch != nil {
		p := c.Package.Patch
		for _, field := range []struct {
			name    string
			present bool
		}{
			{"form.amount", p.Amount != nil},
			{"form.term_months", p.TermMonths != nil},
			{"form.purpose", p.Purpose != nil},
			{"form.purpose_description", p.PurposeDescription != nil},
			{"form.credit_request", p.CreditRequest != nil},
		} {
			if field.present && !slices.Contains(scope, field.name) {
				return domain.WorkflowInvalid("PRIVATE_APPLICATION_FIELDS", "Сведения ограничены клиентом; используйте разрешённые позиции запроса банка.")
			}
		}
	}
	if c.Package != nil && c.Package.Patch != nil && c.Package.Patch.Company != nil {
		// A full company replacement could overwrite hidden values. Its individual
		// private facts instead go directly to the bank through the item response.
		for _, field := range []string{"company.legal_form", "company.revenue_12m", "company.profit_12m", "company.obligations", "company.obligations_as_of", "company.tax_periods", "company.financial_period", "company.financial_basis"} {
			if !slices.Contains(scope, field) {
				return domain.WorkflowInvalid("PRIVATE_COMPANY_FIELDS", "Сведения ограничены клиентом; используйте разрешённые позиции запроса банка.")
			}
		}
	}
	return nil
}

func checkDocumentMetadataPrivacy(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, d common.DocumentMetadata) error {
	if !c.Agent {
		return nil
	}
	scope, documented, err := workspaceScope(ctx, tx, c)
	if err != nil {
		return err
	}
	if documented && !permittedDocument(d, scope) {
		return domain.ErrDocumentNotFound
	}
	return nil
}

func checkDocumentPrivacy(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, id uuid.UUID) error {
	if !c.Agent {
		return nil
	}
	scope, documented, err := workspaceScope(ctx, tx, c)
	if err != nil {
		return err
	}
	if !documented {
		return nil
	}
	var d common.DocumentMetadata
	var kind string
	err = tx.QueryRow(ctx, `SELECT document_type,requirement_id FROM application_documents WHERE id=$1 AND application_id=(SELECT application_id FROM client_assistances WHERE id=$2)`, id, c.AssistanceID).Scan(&kind, &d.RequirementId)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT metadata FROM assistance_prepared_documents WHERE id=$1 AND assistance_id=$2`, id, c.AssistanceID).Scan(&d)
	} else {
		d.DocumentType = common.DocumentType(strings.TrimSpace(kind))
	}
	if err != nil {
		return err
	}
	if !permittedDocument(d, scope) {
		return domain.ErrDocumentNotFound
	}
	return nil
}
