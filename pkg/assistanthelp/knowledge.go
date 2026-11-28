package assistanthelp

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

//go:embed knowledge-rules.json
var knowledgeJSON []byte

type ruleCard struct {
	ID, Version, Code, Stage, Title, Explanation string
	Types, Policies, Audiences                   []string
	TaxRegime                                    string `json:"tax_regime"`
	EffectiveFrom                                string `json:"effective_from"`
	EffectiveTo                                  string `json:"effective_to"`
}

type knowledgeRelease struct {
	SchemaVersion  int `json:"schema_version"`
	Release        string
	SourceRevision string `json:"source_revision"`
	PublishedOn    string `json:"published_on"`
	Owner          string
	ReviewBasis    string `json:"review_basis"`
	Sources        []string
	ReviewerRole   string `json:"reviewer_role"`
	Rules          []ruleCard
}

var (
	knowledgeDigest = fmt.Sprintf("%x", sha256.Sum256(knowledgeJSON))
	knowledge       = func() knowledgeRelease {
		var k knowledgeRelease
		if err := json.Unmarshal(knowledgeJSON, &k); err != nil {
			panic(err)
		}
		if k.SchemaVersion != 1 || k.Release == "" || k.SourceRevision == "" || k.ReviewerRole == "" || k.Owner == "" || k.ReviewBasis == "" || len(k.Sources) == 0 || len(k.Rules) == 0 {
			panic("incomplete embedded knowledge release")
		}
		return k
	}()
)

func (k *knowledgeRelease) applicable(p *commonpb.RequirementsPlan, q *commonpb.Requirement, audience pb.Audience) *ruleCard {
	if q.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT || len(q.GetAcceptedDocumentTypes()) == 0 {
		return nil
	}
	ref := p.GetReferenceDate()
	if _, err := time.Parse(time.DateOnly, ref); err != nil {
		return nil
	}
	from, to := q.GetPeriod().GetFrom(), q.GetPeriod().GetTo()
	if _, err := time.Parse(time.DateOnly, from); err != nil {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, to); err != nil || to < from {
		return nil
	}
	stage := strings.TrimPrefix(q.RequiredAt.String(), "REQUIREMENT_STAGE_")
	regime := strings.TrimPrefix(q.TaxRegime.String(), "TAX_REGIME_")
	role := strings.TrimPrefix(audience.String(), "AUDIENCE_")
	var result *ruleCard
	for i := range k.Rules {
		card := &k.Rules[i]
		if !slices.Contains(card.Policies, p.GetPolicyVersion()) || !slices.Contains(card.Audiences, role) || card.Code != q.Code || card.Stage != stage || card.TaxRegime != regime ||
			card.EffectiveFrom != "" && ref < card.EffectiveFrom || card.EffectiveTo != "" && ref >= card.EffectiveTo {
			continue
		}
		if slices.ContainsFunc(q.GetAcceptedDocumentTypes(), func(kind commonpb.DocumentType) bool {
			return !slices.Contains(card.Types, strings.TrimPrefix(kind.String(), "DOCUMENT_TYPE_"))
		}) {
			continue
		}
		// Overlapping published cards must never be resolved by document order.
		if result != nil {
			return nil
		}
		result = card
	}
	return result
}
