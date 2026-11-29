package requirements

import (
	"slices"
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

// DocumentPeriodMatches accepts a full period, or a contributing bank statement for a cash-flow requirement.
func DocumentPeriodMatches(req *commonpb.Requirement, d *commonpb.DocumentMetadata) bool {
	if req.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT || d.GetRequirementId() != req.GetId() || !slices.Contains(req.GetAcceptedDocumentTypes(), d.GetDocumentType()) {
		return false
	}
	from, okFrom := day(d.GetCoveragePeriod().GetFrom())
	to, okTo := day(d.GetCoveragePeriod().GetTo())
	start, okStart := day(req.GetPeriod().GetFrom())
	end, okEnd := day(req.GetPeriod().GetTo())
	if !okFrom || !okTo || !okStart || !okEnd || from.After(to) || start.After(end) {
		return false
	}
	if req.GetCode() == cashFlowCode && d.GetDocumentType() == commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT {
		return !from.After(end) && !to.Before(start)
	}
	return !from.After(start) && !to.Before(end)
}

func MatchDocuments(req *commonpb.Requirement, documents []*commonpb.DocumentMetadata) []string {
	if req.GetPeriod() == nil {
		return nil
	}
	var full, parts []*commonpb.DocumentMetadata
	for _, d := range documents {
		if d.GetDocumentId() == "" || !DocumentPeriodMatches(req, d) {
			continue
		}
		if d.GetCoveragePeriod().From <= req.GetPeriod().From && d.GetCoveragePeriod().To >= req.GetPeriod().To {
			full = append(full, d)
		} else {
			parts = append(parts, d)
		}
	}
	matches := full
	if len(full) == 0 {
		if len(parts) == 0 {
			return nil
		}
		// Only count intervals from distinct documents, without a gap between consecutive days.
		sort.SliceStable(parts, func(i, j int) bool {
			a, b := parts[i], parts[j]
			if a.CoveragePeriod.From != b.CoveragePeriod.From {
				return a.CoveragePeriod.From < b.CoveragePeriod.From
			}
			if a.CoveragePeriod.To != b.CoveragePeriod.To {
				return a.CoveragePeriod.To > b.CoveragePeriod.To
			}
			return a.DocumentId < b.DocumentId
		})
		next, _ := day(req.Period.From)
		end, _ := day(req.Period.To)
		usedIDs, usedHashes := map[string]bool{}, map[string]bool{}
		for _, d := range parts {
			if usedIDs[d.DocumentId] || (d.Sha256 != "" && usedHashes[d.Sha256]) {
				continue
			}
			from, _ := day(d.CoveragePeriod.From)
			to, _ := day(d.CoveragePeriod.To)
			if from.After(next) {
				break
			}
			if to.Before(next) {
				continue
			}
			matches = append(matches, d)
			usedIDs[d.DocumentId], usedHashes[d.Sha256] = true, true
			next = to.AddDate(0, 0, 1)
		}
		if !next.After(end) {
			return nil
		}
	}
	stamp := func(d *commonpb.DocumentMetadata) time.Time {
		if d.UploadedAt == nil {
			return time.Time{}
		}
		return d.UploadedAt.AsTime()
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := stamp(matches[i]), stamp(matches[j])
		if a.Equal(b) {
			return matches[i].DocumentId > matches[j].DocumentId
		}
		return a.After(b)
	})
	ids := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, d := range matches {
		if !seen[d.DocumentId] {
			ids = append(ids, d.DocumentId)
			seen[d.DocumentId] = true
		}
	}
	return ids
}

func SelectRequest(plan *commonpb.RequirementsPlan, ids []string) ([]*commonpb.Requirement, error) {
	if plan == nil || len(ids) == 0 {
		return nil, &RuleError{Code: UnknownRequirement, Issues: []Issue{issue("requirement_ids", UnknownRequirement, "Выберите требования")}}
	}
	index := map[string]*commonpb.Requirement{}
	for _, r := range plan.GetItems() {
		if r != nil {
			index[r.GetId()] = r
		}
	}
	seen := map[string]bool{}
	selected := make([]*commonpb.Requirement, 0, len(ids))
	for _, id := range ids {
		r := index[id]
		if id == "" || seen[id] || r == nil || r.GetKind() == commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT && !requestableDocument(r) {
			return nil, &RuleError{Code: UnknownRequirement, Issues: []Issue{issue("requirement_ids", UnknownRequirement, "Неизвестное, повторное или недоступное требование: "+id)}}
		}
		seen[id] = true
		selected = append(selected, proto.Clone(r).(*commonpb.Requirement))
	}
	return selected, nil
}

func requestableDocument(r *commonpb.Requirement) bool {
	return r.GetStatus() == commonpb.RequirementStatus_REQUIREMENT_STATUS_MISSING ||
		r.GetStatus() == commonpb.RequirementStatus_REQUIREMENT_STATUS_PROVIDED && len(r.GetDocumentIds()) > 0
}

// DocumentReplyProvided checks a replacement against the IDs captured when the analyst sent the request.
func DocumentReplyProvided(requested, current *commonpb.Requirement, documents ...*commonpb.DocumentMetadata) bool {
	if current.GetStatus() != commonpb.RequirementStatus_REQUIREMENT_STATUS_PROVIDED {
		return false
	}
	if requested.GetStatus() != commonpb.RequirementStatus_REQUIREMENT_STATUS_PROVIDED || len(requested.GetDocumentIds()) == 0 {
		return true
	}
	type revision struct {
		SHA256, From, To string
		Kind             commonpb.DocumentType
	}
	previous := map[revision]bool{}
	byID := map[string]revision{}
	for _, doc := range documents {
		if doc.GetSha256() == "" {
			continue
		}
		key := revision{
			SHA256: doc.GetSha256(),
			From:   doc.GetCoveragePeriod().GetFrom(),
			To:     doc.GetCoveragePeriod().GetTo(),
			Kind:   doc.GetDocumentType(),
		}
		byID[doc.GetDocumentId()] = key
		if slices.Contains(requested.GetDocumentIds(), doc.GetDocumentId()) {
			previous[key] = true
		}
	}
	if requested.GetCode() == cashFlowCode && slices.ContainsFunc(documents, func(d *commonpb.DocumentMetadata) bool {
		return d.GetRequirementId() == requested.GetId() && d.GetCoveragePeriod() != nil
	}) {
		var replacements []*commonpb.DocumentMetadata
		for _, d := range documents {
			if !slices.Contains(requested.GetDocumentIds(), d.GetDocumentId()) && !previous[byID[d.GetDocumentId()]] {
				replacements = append(replacements, d)
			}
		}
		return len(MatchDocuments(requested, replacements)) > 0
	}
	for _, id := range current.GetDocumentIds() {
		if id != "" && !slices.Contains(requested.GetDocumentIds(), id) && !previous[byID[id]] {
			return true
		}
	}
	return false
}

func ValidateResponse(request []*commonpb.Requirement, current *commonpb.RequirementsPlan, answeredFieldIDs []string, documents ...*commonpb.DocumentMetadata) []Issue {
	if current == nil {
		return []Issue{issue("requirements_plan", RequirementsNotMet, "Не удалось пересчитать требования")}
	}
	currentByID := map[string]*commonpb.Requirement{}
	if current != nil {
		for _, r := range current.GetItems() {
			if r != nil {
				currentByID[r.GetId()] = r
			}
		}
	}
	requested := map[string]*commonpb.Requirement{}
	for _, r := range request {
		if r != nil {
			requested[r.GetId()] = r
		}
	}
	var issues []Issue
	answered := map[string]bool{}
	for _, id := range answeredFieldIDs {
		r := requested[id]
		if id == "" || answered[id] || r == nil || r.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_FIELD {
			issues = append(issues, issue("answered_requirement_ids", UnknownRequirement, "Недопустимый ID поля: "+id))
		}
		answered[id] = true
	}
	for _, r := range request {
		if r == nil {
			continue
		}
		now := currentByID[r.GetId()]
		if now == nil {
			continue
		}
		if r.GetKind() == commonpb.RequirementKind_REQUIREMENT_KIND_FIELD {
			if !answered[r.GetId()] || now.GetStatus() != commonpb.RequirementStatus_REQUIREMENT_STATUS_PROVIDED {
				issues = append(issues, issue(strings.TrimSpace(r.GetFieldPath()), RequirementsNotMet, "На запрошенное поле нужен явный ответ"))
			}
		} else if !DocumentReplyProvided(r, now, documents...) {
			issues = append(issues, issue(r.GetId(), RequirementsNotMet, "Приложите запрошенный документ или его исправленную версию"))
		}
	}
	return issues
}
