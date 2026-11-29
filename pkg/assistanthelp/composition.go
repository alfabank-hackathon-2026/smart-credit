package assistanthelp

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

//go:embed composition-policy.json
var compositionPolicyJSON []byte

type relatedTopicRule struct {
	Source, Topic string
	Terms         []string
	Analyst       bool
}

type sourceReviewPolicy struct {
	Disagreement, Compare, Continuation []string
	Sources                             [][]string
	SentencePattern                     string `json:"sentence_pattern"`
}

type compositionPolicyConfig struct {
	FixedAdvisorFields    []adviceTopic       `json:"fixed_advisor_fields"`
	OfferAmountSentence   string              `json:"offer_amount_sentence"`
	KnowledgeVersion      string              `json:"knowledge_version"`
	SourceReview          sourceReviewPolicy  `json:"source_review"`
	FactorTerms           []string            `json:"factor_terms"`
	PhraseEquivalents     [][2]string         `json:"phrase_equivalents"`
	PeriodWordOrder       string              `json:"period_word_order"`
	PurposeWordOrder      string              `json:"purpose_word_order"`
	PurposeFirst          string              `json:"purpose_first"`
	RequirementWording    string              `json:"requirement_wording"`
	NavigationSuffixes    []string            `json:"navigation_suffixes"`
	OpeningObjects        map[string]string   `json:"opening_objects"`
	RubleWording          string              `json:"ruble_wording"`
	SentencePrefixes      []string            `json:"sentence_prefixes"`
	RequirementPrefixes   []string            `json:"requirement_prefixes"`
	NeutralSentences      []string            `json:"neutral_sentences"`
	PrivateScore          string              `json:"private_score_pattern"`
	StagingDenied         string              `json:"staging_denied_pattern"`
	StagingRecommendation string              `json:"staging_recommendation_pattern"`
	Notification          string              `json:"notification_pattern"`
	DisabledCommands      map[string]string   `json:"disabled_command_patterns"`
	PlanVersion           string              `json:"plan_version"`
	TemplateVersion       string              `json:"template_version"`
	ModelVersion          string              `json:"model_version"`
	TopicOrder            []string            `json:"topic_order"`
	RelatedTopics         []relatedTopicRule  `json:"related_topics"`
	QualityQuestions      []string            `json:"quality_questions"`
	QuestionClausePattern string              `json:"question_clause_pattern"`
	QuestionTopics        map[string][]string `json:"question_topics"`
	Product               string              `json:"product"`
	Version               string              `json:"version"`
	Forbidden             []string            `json:"forbidden_patterns"`
	Grounded              []string            `json:"grounded_patterns"`
}

var compositionPolicy = func() compositionPolicyConfig {
	var policy compositionPolicyConfig
	if err := json.Unmarshal(compositionPolicyJSON, &policy); err != nil {
		panic(err)
	}
	return policy
}()

var offerAmountSentence = regexp.MustCompile(compositionPolicy.OfferAmountSentence)

var sourceReviewSentences = regexp.MustCompile(compositionPolicy.SourceReview.SentencePattern)

var (
	questionClauses      = regexp.MustCompile(compositionPolicy.QuestionClausePattern)
	compositionForbidden = compileCompositionPatterns(compositionPolicy.Forbidden)
	compositionGrounded  = compileCompositionPatterns(compositionPolicy.Grounded)
)

func compileCompositionPatterns(patterns []string) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		compiled = append(compiled, regexp.MustCompile(pattern))
	}
	return compiled
}

// These guards reject known dangerous mutations; they do not prove semantic entailment.
func validateComposedText(text, source string, limit int) error {
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > limit {
		return errors.New("INVALID_COMPOSITION_TEXT")
	}
	for _, r := range text {
		if (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) && r != '\n' && r != '\t' {
			return errors.New("INVALID_COMPOSITION_TEXT")
		}
	}
	for _, pattern := range compositionForbidden {
		if pattern.MatchString(strings.ToLower(text)) {
			return errors.New("UNSUPPORTED_COMPOSITION_PRODUCT")
		}
	}
	return validateProseClaims(text, source)
}

func compositionSource(r *pb.HelpRequest, canonical *pb.HelpResponse) (string, map[string]bool, []*pb.Statement) {
	source := []string{compositionPolicy.Product}
	selected := map[string]bool{}
	for _, block := range canonical.Plan.Blocks {
		for _, selection := range block.Selections {
			selected[selection.StatementId] = true
		}
	}
	protected := map[string]bool{}
	facts := []*pb.Statement{}
	for _, statement := range r.Context.Statements {
		if statement.Id == statementCurrentOffer || statement.Required || statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_DATA_QUALITY || statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_OPTION || statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY {
			protected[statement.Id] = true
		}
		for _, id := range statement.CompanionIds {
			protected[id] = true
		}
		if selected[statement.Id] {
			facts = append(facts, statement)
			for _, variant := range statement.Variants {
				source = append(source, variant.Text)
			}
		}
	}
	for _, action := range canonical.Actions {
		source = append(source, action.Label)
	}
	return strings.Join(source, " "), protected, facts
}

// Keep all authoritative fields from Render. Only a versioned paragraph may cross the RPC boundary.
func applyComposition(r *pb.HelpRequest, canonical, received *pb.HelpResponse) (*pb.HelpResponse, error) {
	if received.PromptVersion == advisorFactsVersion {
		return applyAdvisorFacts(r, canonical, received)
	}
	if invalidCompositionEnvelope(r, canonical, received) {
		return nil, errors.New("INVALID_COMPOSITION")
	}
	text := received.Blocks[0].Items[0].Text
	source, protected, facts := compositionSource(r, canonical)
	limit := 180
	if r.Context.Audience == pb.Audience_AUDIENCE_ANALYST {
		limit = 800
	}
	if r.Detail == pb.Detail_DETAIL_DETAILED {
		limit = 900
	}
	commands, err := commandSupport(text, canonical.Actions, r.Context.InterfaceContext)
	if err != nil {
		return nil, err
	}
	source += " " + commands
	if err := validateComposedText(text, source, limit); err != nil {
		return nil, err
	}
	if received.PromptVersion == compositionPolicy.KnowledgeVersion {
		return applyKnowledgeComposition(r, canonical, received, facts, text)
	}
	if !sourceBound(text, facts, canonical.Actions, r.Context.GetInterfaceContext().GetCommands()) {
		return nil, errors.New("UNSUPPORTED_CASE_CLAIM")
	}
	out := proto.Clone(canonical).(*pb.HelpResponse)
	out.Blocks = composedBlocks(strings.TrimSpace(text), canonical.Blocks, facts, protected)
	totalLimit := 1800
	if r.Context.Audience == pb.Audience_AUDIENCE_ANALYST {
		totalLimit = 5000
	}
	length := 0
	for _, block := range out.Blocks {
		for _, item := range block.Items {
			length += utf8.RuneCountInString(item.Text)
		}
	}
	if length > totalLimit {
		return nil, errors.New("COMPOSITION_TOO_LONG")
	}
	out.PromptVersion = compositionPolicy.Version
	return out, nil
}

// Keep a numeric statement whole: a later amount can refer to an earlier product.
func compositionUnits(text string) []string {
	if compositionContainsNumber.MatchString(text) {
		return []string{text}
	}
	return boundSentences(text)
}

func composedBlocks(text string, canonical []*pb.Block, facts []*pb.Statement, protected map[string]bool) []*pb.Block {
	summary := &pb.BlockItem{Text: text}
	blocks := []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{summary}}}
	keys := map[string]bool{boundKey(text): true}
	for _, sentence := range boundSentences(text) {
		keys[boundKey(sentence)] = true
	}
	owners, ambiguous, requirements, subjects := compositionOwners(facts)
	for _, sentence := range boundSentences(text) {
		if len(subjects) == 1 {
			lower := strings.ToLower(sentence)
			for _, prefix := range compositionPolicy.SentencePrefixes {
				if remainder, ok := strings.CutPrefix(lower, strings.ToLower(prefix)); ok {
					keys[boundKey(remainder)] = true
				}
			}
			for _, prefix := range compositionPolicy.RequirementPrefixes {
				if remainder, ok := strings.CutPrefix(lower, strings.ToLower(prefix)); ok && requirements[boundKey(remainder)] {
					keys[boundKey(remainder)] = true
				}
			}
		}
		for _, parts := range claimPairs(sentence) {
			left, right := boundKey(parts[0]), boundKey(parts[1])
			if owners[left] != "" && owners[left] == owners[right] && !ambiguous[left] && !ambiguous[right] {
				keys[left], keys[right] = true, true
			}
		}
	}
	covered := func(unit string) bool {
		key := boundKey(unit)
		return keys[key] && !ambiguous[key]
	}
	evidence := map[string]bool{}
	for _, fact := range facts {
		for _, variant := range fact.Variants {
			if slices.ContainsFunc(compositionUnits(variant.Text), covered) {
				for _, id := range fact.EvidenceIds {
					evidence[id] = true
				}
				break
			}
		}
	}
	for id := range evidence {
		summary.EvidenceIds = append(summary.EvidenceIds, id)
	}
	slices.Sort(summary.EvidenceIds)
	for _, block := range canonical {
		kept := &pb.Block{Kind: block.Kind}
		for _, item := range block.Items {
			if !protected[item.StatementId] {
				continue
			}
			units := slices.DeleteFunc(compositionUnits(item.Text), covered)
			if len(units) != 0 {
				copy := proto.Clone(item).(*pb.BlockItem)
				copy.Text = strings.Join(units, " ")
				kept.Items = append(kept.Items, copy)
			}
		}
		if len(kept.Items) != 0 {
			blocks = append(blocks, kept)
		}
	}
	return blocks
}

var (
	compositionSentenceBreak  = regexp.MustCompile(`([.!?])\s+([А-ЯЁA-Z])`)
	compositionContainsNumber = regexp.MustCompile(`[0-9]`)
	compositionPeriodFirst    = regexp.MustCompile(compositionPolicy.PeriodWordOrder)
	compositionPurposeLast    = regexp.MustCompile(compositionPolicy.PurposeWordOrder)
	compositionPurposeFirst   = regexp.MustCompile(compositionPolicy.PurposeFirst)
	compositionRequirement    = regexp.MustCompile(compositionPolicy.RequirementWording)
	compositionCoordination   = regexp.MustCompile(`, (?:а )?|; `)
	compositionRubles         = regexp.MustCompile(compositionPolicy.RubleWording)
)

func claimPairs(sentence string) [][2]string {
	boundaries := compositionCoordination.FindAllStringIndex(sentence, -1)
	if len(boundaries) == 0 {
		return nil
	}
	pairs := make([][2]string, 0, len(boundaries))
	for _, boundary := range boundaries {
		pairs = append(pairs, [2]string{sentence[:boundary[0]] + ".", sentence[boundary[1]:]})
	}
	return pairs
}

func boundSentences(text string) []string {
	return strings.Split(compositionSentenceBreak.ReplaceAllString(text, "${1}\n${2}"), "\n")
}

func boundKey(text string) string {
	key := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if match := offerAmountSentence.FindStringSubmatch(key); match != nil {
		if values := proseQuantities(match[1]); len(values) == 1 && values[0].unit == "rub" {
			return "offer amount " + values[0].value
		}
	}
	if compositionContainsNumber.MatchString(key) {
		if normalized, _, err := proseCanonicalDates(key); err == nil {
			key = normalized
		}
		key = compositionRubles.ReplaceAllStringFunc(key, func(raw string) string {
			parts := compositionRubles.FindStringSubmatch(raw)
			ending := parts[4]
			if ending == "" && strings.HasSuffix(parts[3], ".") {
				ending = "."
			}
			return strings.ReplaceAll(parts[1], " ", "") + "." + (parts[2] + "00")[:2] + " ₽" + ending
		})
	}
	for _, pair := range compositionPolicy.PhraseEquivalents {
		key = strings.ReplaceAll(key, pair[0], pair[1])
	}
	key = compositionPeriodFirst.ReplaceAllString(key, `${2} за ${1}.`)
	key = compositionRequirement.ReplaceAllString(key, `нужна ${1}.`)
	key = compositionPurposeLast.ReplaceAllString(key, `для продолжения ${1} ${2}.`)
	key = compositionPurposeFirst.ReplaceAllString(key, `для продолжения ${1} ${2}.`)
	if noun, ok := strings.CutPrefix(key, "начните с открытия "); ok {
		if obj, found := compositionPolicy.OpeningObjects[strings.TrimSuffix(noun, ".")]; found && strings.HasSuffix(noun, ".") {
			return "для продолжения откройте " + obj + "."
		}
	}
	return strings.ReplaceAll(key, "ё", "е")
}

func sourceBound(text string, facts []*pb.Statement, actions []*pb.Action, commands []*pb.CommandAvailability) bool {
	targets := map[string]bool{}
	exact := false
	for _, s := range facts {
		if s.TargetId != "" {
			targets[s.TargetId] = true
		}
		for _, v := range s.Variants {
			if boundKey(text) == boundKey(v.Text) {
				exact = true
			}
		}
	}
	if len(targets) > 1 && compositionContainsNumber.MatchString(text) {
		return exact
	}
	allowed := map[string]bool{}
	add := func(text string) { allowed[boundKey(text)] = true }
	for _, s := range compositionPolicy.NeutralSentences {
		add(s)
	}
	addBoundFactPhrases(facts, add)
	for _, action := range actions {
		phrases := []string{}
		for _, template := range []string{"Нажмите кнопку «%s».", "Нажмите на кнопку «%s».", "Нажмите «%s».", "Нажмите кнопку %s."} {
			phrases = append(phrases, fmt.Sprintf(template, action.Label))
		}
		if object, ok := strings.CutPrefix(action.Label, "Открыть "); ok {
			phrases = append(phrases, "Откройте "+object+".")
		}
		for _, phrase := range phrases {
			add(phrase)
			for _, suffix := range compositionPolicy.NavigationSuffixes {
				add(strings.TrimSuffix(phrase, ".") + suffix)
			}
		}
	}
	for _, command := range commands {
		if command.Label != "" && !command.Enabled {
			add(command.Label + " пока нельзя.")
			add("Кнопка «" + command.Label + "» сейчас недоступна.")
		}
	}
	return allowed[boundKey(text)] || !slices.ContainsFunc(boundSentences(text), func(s string) bool {
		if allowed[boundKey(s)] {
			return false
		}
		return len(targets) != 1 || !slices.ContainsFunc(claimPairs(s), func(parts [2]string) bool {
			return allowed[boundKey(parts[0])] && allowed[boundKey(parts[1])]
		})
	})
}

func applyKnowledgeComposition(r *pb.HelpRequest, canonical, received *pb.HelpResponse, facts []*pb.Statement, text string) (*pb.HelpResponse, error) {
	// Only the internal knowledge verifier can return this version. Bind it to
	// the exact published article, never to an offer, action or case status.
	if len(facts) != 1 || sourceNarration.MatchString(text) || !verifiedArticleRequest(r, canonical, facts[0]) || !slices.Equal(received.Blocks[0].Items[0].EvidenceIds, facts[0].EvidenceIds) || len(received.Blocks) != 1 {
		return nil, errors.New("INVALID_KNOWLEDGE_COMPOSITION")
	}
	if articleCopy(text, facts[0].Variants[0].Text) || !preservesArticleMeaning(facts[0].Id, text) {
		return nil, errors.New("VERBATIM_KNOWLEDGE_REPLY")
	}
	out := proto.Clone(canonical).(*pb.HelpResponse)
	out.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: strings.TrimSpace(text), EvidenceIds: slices.Clone(facts[0].EvidenceIds)}}}}
	out.PromptVersion = received.PromptVersion
	return out, nil
}

func compositionOwners(facts []*pb.Statement) (map[string]string, map[string]bool, map[string]bool, map[string]bool) {
	owners := map[string]string{}
	ambiguous := map[string]bool{}
	requirements := map[string]bool{}
	subjects := map[string]bool{}
	for _, fact := range facts {
		target := fact.TargetId
		if target == "" {
			target = fact.Id
		}
		subjects[target] = true
		for _, variant := range fact.Variants {
			for _, unit := range compositionUnits(variant.Text) {
				key := boundKey(unit)
				if owner, ok := owners[key]; ok && owner != target {
					ambiguous[key] = true
				}
				owners[key] = target
				if topic(fact) == modeRequirement {
					requirements[key] = true
				}
			}
		}
	}
	return owners, ambiguous, requirements, subjects
}

func addBoundFactPhrases(facts []*pb.Statement, add func(string)) {
	for _, s := range facts {
		if s.Id == statementCurrentOffer || s.Required || topic(s) == topicOption || topic(s) == topicAffordability {
			add("Условия приведены ниже.")
		}
		for _, v := range s.Variants {
			pieces := []string{v.Text}
			for _, sentence := range boundSentences(v.Text) {
				if !compositionContainsNumber.MatchString(sentence) {
					pieces = append(pieces, sentence)
				}
			}
			for _, piece := range pieces {
				add(piece)
				for _, prefix := range compositionPolicy.SentencePrefixes {
					add(prefix + piece)
				}
				if topic(s) == modeRequirement {
					for _, prefix := range compositionPolicy.RequirementPrefixes {
						add(prefix + piece)
					}
				}
			}
		}
	}
}

func invalidCompositionEnvelope(r *pb.HelpRequest, canonical, received *pb.HelpResponse) bool {
	return (r.Context.Audience != pb.Audience_AUDIENCE_CLIENT && r.Context.Audience != pb.Audience_AUDIENCE_ANALYST) || !compositionVersion(received.PromptVersion) ||
		received.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL || received.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE ||
		canonical.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL ||
		(canonical.Status != pb.AnswerStatus_ANSWER_STATUS_ANSWERED && canonical.Status != pb.AnswerStatus_ANSWER_STATUS_PARTIAL) ||
		len(received.Blocks) == 0 || received.Blocks[0] == nil || received.Blocks[0].Kind != pb.BlockKind_BLOCK_KIND_SUMMARY ||
		len(received.Blocks[0].Items) != 1 || received.Blocks[0].Items[0] == nil || received.Blocks[0].Items[0].StatementId != ""
}
