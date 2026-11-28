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
	SourceReview          sourceReviewPolicy  `json:"source_review"`
	FactorTerms           []string            `json:"factor_terms"`
	PhraseEquivalents     [][2]string         `json:"phrase_equivalents"`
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
	if (r.Context.Audience != pb.Audience_AUDIENCE_CLIENT && r.Context.Audience != pb.Audience_AUDIENCE_ANALYST) || received.PromptVersion != compositionPolicy.Version ||
		received.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL || received.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE ||
		canonical.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL ||
		(canonical.Status != pb.AnswerStatus_ANSWER_STATUS_ANSWERED && canonical.Status != pb.AnswerStatus_ANSWER_STATUS_PARTIAL) ||
		len(received.Blocks) == 0 || received.Blocks[0] == nil || received.Blocks[0].Kind != pb.BlockKind_BLOCK_KIND_SUMMARY ||
		len(received.Blocks[0].Items) != 1 || received.Blocks[0].Items[0] == nil || received.Blocks[0].Items[0].StatementId != "" {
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
	if !sourceBound(text, facts, canonical.Actions, r.Context.GetInterfaceContext().GetCommands()) {
		return nil, errors.New("UNSUPPORTED_CASE_CLAIM")
	}
	out := proto.Clone(canonical).(*pb.HelpResponse)
	out.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: strings.TrimSpace(text)}}}}
	length := utf8.RuneCountInString(text)
	for _, block := range canonical.Blocks {
		kept := &pb.Block{Kind: block.Kind}
		for _, item := range block.Items {
			if protected[item.StatementId] {
				kept.Items = append(kept.Items, proto.Clone(item).(*pb.BlockItem))
				length += utf8.RuneCountInString(item.Text)
			}
		}
		if len(kept.Items) > 0 {
			out.Blocks = append(out.Blocks, kept)
		}
	}
	totalLimit := 1800
	if r.Context.Audience == pb.Audience_AUDIENCE_ANALYST {
		totalLimit = 5000
	}
	if length > totalLimit {
		return nil, errors.New("COMPOSITION_TOO_LONG")
	}
	out.PromptVersion = compositionPolicy.Version
	return out, nil
}

var (
	compositionSentenceBreak  = regexp.MustCompile(`([.!?])\s+([А-ЯЁA-Z])`)
	compositionContainsNumber = regexp.MustCompile(`[0-9]`)
)

func boundSentences(text string) []string {
	return strings.Split(compositionSentenceBreak.ReplaceAllString(text, "${1}\n${2}"), "\n")
}

func boundKey(text string) string {
	key := strings.ToLower(strings.Join(strings.Fields(text), " "))
	for _, pair := range compositionPolicy.PhraseEquivalents {
		key = strings.ReplaceAll(key, pair[0], pair[1])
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
	for _, action := range actions {
		for _, template := range []string{"Нажмите кнопку «%s».", "Нажмите на кнопку «%s».", "Нажмите «%s».", "Нажмите кнопку %s."} {
			phrase := fmt.Sprintf(template, action.Label)
			add(phrase)
			add(strings.TrimSuffix(phrase, ".") + ", чтобы продолжить рассмотрение.")
		}
	}
	for _, command := range commands {
		if command.Label != "" && !command.Enabled {
			add(command.Label + " пока нельзя.")
			add("Кнопка «" + command.Label + "» сейчас недоступна.")
		}
	}
	return allowed[boundKey(text)] || !slices.ContainsFunc(boundSentences(text), func(s string) bool { return !allowed[boundKey(s)] })
}
