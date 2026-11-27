package assistanthelp

import (
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

//go:embed composition-policy.json
var compositionPolicyJSON []byte

type compositionPolicyConfig struct {
	PrivateScore          string            `json:"private_score_pattern"`
	StagingDenied         string            `json:"staging_denied_pattern"`
	StagingRecommendation string            `json:"staging_recommendation_pattern"`
	Notification          string            `json:"notification_pattern"`
	DisabledCommands      map[string]string `json:"disabled_command_patterns"`
	Product               string            `json:"product"`
	Version               string            `json:"version"`
	Forbidden             []string          `json:"forbidden_patterns"`
	Grounded              []string          `json:"grounded_patterns"`
}

var compositionPolicy = func() compositionPolicyConfig {
	var policy compositionPolicyConfig
	if err := json.Unmarshal(compositionPolicyJSON, &policy); err != nil {
		panic(err)
	}
	return policy
}()

var (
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
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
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

func compositionSource(r *pb.HelpRequest, canonical *pb.HelpResponse) (string, map[string]bool, bool) {
	source := []string{compositionPolicy.Product}
	selected := map[string]bool{}
	for _, block := range canonical.Plan.Blocks {
		for _, selection := range block.Selections {
			selected[selection.StatementId] = true
		}
	}
	protected := map[string]bool{}
	financial := false
	for _, statement := range r.Context.Statements {
		if statement.Id == statementCurrentOffer || statement.Required || statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_DATA_QUALITY || statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_OPTION || statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY {
			protected[statement.Id] = true
		}
		for _, id := range statement.CompanionIds {
			protected[id] = true
		}
		clarifying := len(selected) == 0 && r.Mode == pb.HelpMode_HELP_MODE_QUESTION && (canonical.Status == pb.AnswerStatus_ANSWER_STATUS_CLARIFY || canonical.Status == pb.AnswerStatus_ANSWER_STATUS_INSUFFICIENT_DATA || canonical.Status == pb.AnswerStatus_ANSWER_STATUS_OUT_OF_SCOPE) && relevant(statement, r)
		if selected[statement.Id] || clarifying {
			financial = financial || selected[statement.Id] && (statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_OPTION || statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY || statement.Id == statementCurrentOffer || strings.HasPrefix(statement.Id, "s:coverage:"))
			for _, variant := range statement.Variants {
				source = append(source, variant.Text)
			}
		}
	}
	for _, action := range canonical.Actions {
		source = append(source, action.Label)
	}
	return strings.Join(source, " "), protected, financial
}

// Keep all authoritative fields from Render. Only a versioned paragraph may cross the RPC boundary.
func applyComposition(r *pb.HelpRequest, canonical, received *pb.HelpResponse) (*pb.HelpResponse, error) {
	if (r.Context.Audience != pb.Audience_AUDIENCE_CLIENT && r.Context.Audience != pb.Audience_AUDIENCE_ANALYST) || received.PromptVersion != compositionPolicy.Version ||
		received.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL || received.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE ||
		canonical.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL ||
		(canonical.Status < pb.AnswerStatus_ANSWER_STATUS_ANSWERED || canonical.Status > pb.AnswerStatus_ANSWER_STATUS_CLARIFY) ||
		len(received.Blocks) == 0 || received.Blocks[0] == nil || received.Blocks[0].Kind != pb.BlockKind_BLOCK_KIND_SUMMARY ||
		len(received.Blocks[0].Items) != 1 || received.Blocks[0].Items[0] == nil || received.Blocks[0].Items[0].StatementId != "" {
		return nil, errors.New("INVALID_COMPOSITION")
	}
	text := received.Blocks[0].Items[0].Text
	source, protected, _ := compositionSource(r, canonical)
	limit := 180
	if r.Context.Audience == pb.Audience_AUDIENCE_ANALYST {
		limit = 800
	}
	if r.Detail == pb.Detail_DETAIL_DETAILED {
		limit = 1300
	}
	commands, err := commandSupport(text, canonical.Actions, r.Context.InterfaceContext)
	if err != nil {
		return nil, err
	}
	source += " " + commands
	if err := validateComposedText(text, source, limit); err != nil {
		return nil, err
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
