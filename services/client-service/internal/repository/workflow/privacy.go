package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
			return v == item.RequirementId || item.DocumentType != nil && v == *item.DocumentType || item.FieldPath != nil && v == *item.FieldPath
		})
	}
	return scope, true, nil
}

func permittedDocument(d common.DocumentMetadata, scope []string) bool {
	return d.RequirementId != nil && slices.Contains(scope, *d.RequirementId) || slices.Contains(scope, string(d.DocumentType))
}

func maskProfile(p *common.CompanyProfile, scope []string) {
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
	maskProfile(&out.Profile, scope)
	maskApplication := func(a *common.ClientApplication) {
		if a == nil {
			return
		}
		maskProfile(&a.Company, scope)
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
	}
	if out.ChangeSet != nil {
		maskApplication(&out.ChangeSet.Before)
		if out.ChangeSet.Input.Patch != nil && out.ChangeSet.Input.Patch.Company != nil {
			maskProfile(out.ChangeSet.Input.Patch.Company, scope)
		}
		out.ChangeSet.Documents = slices.DeleteFunc(out.ChangeSet.Documents, func(d common.DocumentMetadata) bool { return !permittedDocument(d, scope) })
	}
	for i := range out.DocumentRequests {
		out.DocumentRequests[i].Items = slices.DeleteFunc(out.DocumentRequests[i].Items, func(item model.DocumentRequirement) bool {
			d := common.DocumentMetadata{DocumentType: item.DocumentType, RequirementId: item.RequirementID}
			return !permittedDocument(d, scope)
		})
	}
	return out, nil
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
	if c.Package != nil && c.Package.Patch != nil && c.Package.Patch.Company != nil {
		// A full company replacement could overwrite hidden values. Its individual
		// private facts instead go directly to the bank through the item response.
		for _, field := range []string{"company.revenue_12m", "company.profit_12m", "company.obligations", "company.tax_periods", "company.financial_period"} {
			if !slices.Contains(scope, field) {
				return domain.WorkflowInvalid("PRIVATE_COMPANY_FIELDS", "Сведения ограничены клиентом; используйте разрешённые позиции запроса банка.")
			}
		}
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
