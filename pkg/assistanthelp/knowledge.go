package assistanthelp

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

//go:embed knowledge-rules.json
var knowledgeJSON []byte

type ruleCard struct {
	ID, Version, Code, Stage, Title, Explanation string
	Types, Policies, Audiences, Sources          []string
	SearchTerms                                  []string `json:"search_terms"`
	SearchConcepts                               []string `json:"search_concepts"`
	TaxRegime                                    string   `json:"tax_regime"`
	EffectiveFrom                                string   `json:"effective_from"`
	EffectiveTo                                  string   `json:"effective_to"`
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
	Articles       []ruleCard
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

// Only requirement rules participate in plan eligibility. General search can
// additionally use guides about application stages, documents and offers.
func (k *knowledgeRelease) cards() []ruleCard {
	return slices.Concat(k.Rules, k.Articles)
}

func earlyRepaymentFeeQuestion(q string) bool {
	return strings.Contains(q, "комисси") && strings.Contains(q, "досрочн") && strings.Contains(q, "погашен")
}

// An open question about a recognized concept need not use a particular verb.
var casePossessive = regexp.MustCompile(`(?:^| )(?:мо(?:й|я|е|ю|и|ей|его|ему|ем|их|им|ими)|наш(?:а|е|и|у|ей|его|ему|ем|их|им|ими)?)(?: |$)`)

var articleQuestionStart = regexp.MustCompile(`^(?:как|что|чем|кто|кем|зачем|почему|куда|где|когда|для чего|из чего|в чем|в каких|объясни(?:те)?|расскажи(?:те)?|поясни(?:те)?)(?: |$)`)

// General explanations can be quoted outside a particular requirements plan.
// Eligibility of an actual file or an individual application still uses applicable.
func generalKnowledgeQuestion(q string) bool {
	if mentionsTerm(q, []string{"базе знаний", "базы знаний", "база знаний"}) || earlyRepaymentFeeQuestion(q) {
		return true
	}
	if casePossessive.MatchString(q) || assessmentFactorQuestion(q) {
		return false
	}
	// Asking why reports are compared is a policy question. A request to
	// compare the actual reports still belongs to the analyst's case review.
	comparisonPurpose := mentionsTerm(q, []string{questionPurposePhrase, questionWhyPhrase, questionPurposeDetailPhrase}) &&
		mentionsTerm(q, []string{"сравнивают", "сопоставляют", "сверяют"})
	if sourceReviewQuestion(q) && !comparisonPurpose {
		return false
	}
	if otherObject.MatchString(q) || negativeRequest.MatchString(q) || otherSubject.MatchString(q) || caseFieldFor(q) != "" {
		return false
	}
	words := articleWords(q)
	if slices.ContainsFunc(knowledge.cards(), func(card ruleCard) bool { return card.relevance(words) > 0 }) &&
		(articleQuestionStart.MatchString(q) || mentionsTerm(q, []string{" ли ", "на какую дату", "можно", "имеет право"})) {
		return true
	}
	return bankQuestion(q) && !strings.Contains(q, "статус") && mentionsTerm(q, []string{questionPurposePhrase, questionWhyPhrase, "что такое", "что означает", "что банк", "объясни термин", questionPurposeDetailPhrase})
}

func (k *knowledgeRelease) searchTopic(question string) adviceTopic {
	if !mentionsTerm(question, []string{questionWhyPhrase, "почему", questionPurposePhrase, questionPurposeDetailPhrase, "для какой цели", "что провер", "что банк провер", "что свер", "что банк свер", "что показывает", "для чего нужен", "что означает", "в чем смысл", "для чего банк", "чем помогает"}) {
		return ""
	}
	if mentionsTerm(question, []string{rateStem, "штраф", "срок выдачи", "отказ", "одобр", "стоимост", "просроч", "замен", "налоговая ставк", "не нужен", "не нужна", "не запрос", "не принят", "не принял"}) {
		return ""
	}
	var topic adviceTopic
	for _, card := range k.cards() {
		if !card.matches(question) {
			continue
		}
		candidate := card.topic()
		if topic != "" && topic != candidate {
			return ""
		}
		topic = candidate
	}
	return topic
}

func (card ruleCard) matches(question string) bool {
	words := articleWords(question)
	return slices.ContainsFunc(card.SearchTerms, func(term string) bool { return matchesArticleTerm(words, strings.Fields(term)) })
}

func articleWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(text, "ё", "е")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
}

// Phrase aliases match adjacent word stems. Concepts require all their stems
// within the question, allowing Russian word order and intervening modifiers.
// A specific condition outranks a bare document name.
func (card ruleCard) relevance(words []string) int {
	best := 0
	for _, term := range card.SearchTerms {
		stems := strings.Fields(term)
		if matchesArticleTerm(words, stems) {
			best = max(best, len(stems))
		}
	}
	for _, concept := range card.SearchConcepts {
		stems := strings.Fields(concept)
		if !slices.ContainsFunc(stems, func(stem string) bool {
			return !slices.ContainsFunc(words, func(word string) bool { return strings.HasPrefix(word, stem) })
		}) {
			best = max(best, len(stems))
		}
	}
	return best
}

func matchesArticleTerm(words, stems []string) bool {
	if len(stems) == 0 {
		return false
	}
	for i := 0; i+len(stems) <= len(words); i++ {
		if slices.EqualFunc(words[i:i+len(stems)], stems, strings.HasPrefix) {
			return true
		}
	}
	return false
}

func (card ruleCard) topic() adviceTopic {
	return adviceTopic("knowledge-" + strings.ToLower(card.Code))
}

// Rank only articles published for the recipient. The verifier decides whether
// a best-matching passage actually answers the independent question.
func (k *knowledgeRelease) lookupTopics(question string, audience pb.Audience, now time.Time) []adviceTopic {
	return k.lookupCabinetTopics(question, audience, now, strings.TrimPrefix(audience.String(), "AUDIENCE_"))
}

func (k *knowledgeRelease) lookupCabinetTopics(question string, audience pb.Audience, now time.Time, recipient string) []adviceTopic {
	words := articleWords(question)
	var topics []adviceTopic
	best := 0
	for _, card := range k.cards() {
		if !slices.Contains(card.Audiences, recipient) || k.published(card.topic(), audience, now) == nil {
			continue
		}
		score := card.relevance(words)
		if score == 0 || score < best {
			continue
		}
		if score > best {
			topics = nil
			best = score
		}
		topics = append(topics, card.topic())
	}
	return topics
}

func (k *knowledgeRelease) published(topic adviceTopic, role pb.Audience, now time.Time) *ruleCard {
	day := now.UTC().Format(time.DateOnly)
	var result *ruleCard
	for _, card := range k.cards() {
		c := &card
		if c.topic() != topic || !slices.Contains(c.Audiences, strings.TrimPrefix(role.String(), "AUDIENCE_")) || day < k.PublishedOn || day < c.EffectiveFrom || c.EffectiveTo != "" && day >= c.EffectiveTo {
			continue
		}
		if result != nil {
			return nil
		}
		result = c
	}
	return result
}

const questionPurposePhrase = "для чего"

const (
	questionWhyPhrase           = "зачем"
	questionPurposeDetailPhrase = "с какой целью"
)
