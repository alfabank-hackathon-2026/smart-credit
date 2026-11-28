package assistanthelp

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

// The advisor has already resolved each clause against the owner's snapshot.
// This closed packet contains exactly the material needed to phrase its answer.
func isAdvisorComposition(r *pb.HelpRequest) bool {
	if r.Mode != pb.HelpMode_HELP_MODE_QUESTION || len(r.Context.GetStatements()) == 0 || r.Context.InterfaceContext != nil {
		return false
	}
	for _, s := range r.Context.Statements {
		if (!s.Required && !strings.HasPrefix(s.Id, "s:advice:knowledge-")) || s.TargetId == "" || len(s.EvidenceIds) == 0 || !slices.Contains(questionPolicy.AdvisorStatements, s.Id) {
			return false
		}
	}
	return true
}

func advisorCompositionPlan(r *pb.HelpRequest) *pb.AnswerPlan {
	if !slices.ContainsFunc(r.Context.Statements, func(s *pb.Statement) bool { return s.Required }) {
		return &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_INSUFFICIENT_DATA}
	}
	variant := variantConcise
	if r.Detail == pb.Detail_DETAIL_DETAILED {
		variant = variantDetailed
	}
	block := &pb.PlanBlock{Kind: mainBlock(r)}
	for _, s := range r.Context.Statements {
		block.Selections = append(block.Selections, &pb.Selection{StatementId: s.Id, VariantId: variant})
	}
	p := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_ANSWERED, Blocks: []*pb.PlanBlock{block}}
	for _, action := range r.Context.Actions {
		p.ActionIds = append(p.ActionIds, action.Id)
	}
	return p
}

func composeAdvisor(ctx context.Context, target string, req *pb.HelpRequest, canonical *pb.HelpResponse) *pb.HelpResponse {
	packet := minimizeHelpRequest(req)
	packet.Context.InterfaceContext = nil
	for _, s := range packet.Context.Statements {
		s.Required = true
	}
	if !isAdvisorComposition(packet) {
		return canonical
	}
	ctx, cancel := context.WithDeadline(ctx, canonical.ValidUntil.AsTime())
	defer cancel()
	received, err := Call(ctx, target, packet)
	if err != nil {
		switch {
		case errors.Is(err, ErrModelBusy):
			canonical.FallbackReason = pb.FallbackReason_FALLBACK_REASON_QUEUE_FULL
		case errors.Is(err, context.DeadlineExceeded):
			canonical.FallbackReason = pb.FallbackReason_FALLBACK_REASON_MODEL_TIMEOUT
		default:
			canonical.FallbackReason = pb.FallbackReason_FALLBACK_REASON_INVALID_MODEL_OUTPUT
		}
		return canonical
	}
	// Only the per-item protocol can bind a mixed reply to every fixed field.
	if received.Source == pb.ResponseSource_RESPONSE_SOURCE_MODEL && received.PromptVersion != advisorFactsVersion &&
		slices.ContainsFunc(packet.Context.Statements, func(s *pb.Statement) bool {
			return fixedAdviceTopic(adviceTopic(strings.TrimPrefix(s.Id, "s:advice:")))
		}) {
		canonical.FallbackReason = pb.FallbackReason_FALLBACK_REASON_INVALID_MODEL_OUTPUT
		return canonical
	}
	if received.Status == pb.AnswerStatus_ANSWER_STATUS_INSUFFICIENT_DATA && verifiedArticleRequest(packet, canonical, packet.Context.Statements[0]) {
		return received
	}
	if received.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL || !compositionVersion(received.PromptVersion) || received.Status != canonical.Status {
		canonical.FallbackReason = received.FallbackReason
		return canonical
	}
	// The RPC may choose another order or emphasize only one clause. Rebuild
	// from the owner's plan, actions and evidence. Every clause is required.
	base := proto.Clone(canonical).(*pb.HelpResponse)
	base.Source, base.ModelVersion, base.GeneratedAt = received.Source, received.ModelVersion, received.GeneratedAt
	out, err := applyComposition(packet, base, received)
	if err != nil {
		canonical.FallbackReason = pb.FallbackReason_FALLBACK_REASON_INVALID_MODEL_OUTPUT
		return canonical
	}
	return out
}

func compositionVersion(version string) bool {
	return version == advisorFactsVersion || version == compositionPolicy.Version || version == compositionPolicy.KnowledgeVersion
}

func verifiedArticleRequest(r *pb.HelpRequest, out *pb.HelpResponse, fact *pb.Statement) bool {
	if !isAdvisorComposition(r) || len(r.Context.Actions) != 0 || len(r.TargetIds) != 0 ||
		slices.ContainsFunc(r.Context.Statements, func(s *pb.Statement) bool { return !strings.HasPrefix(s.Id, "s:advice:knowledge-") }) || len(out.Actions) != 0 || len(out.Evidence) != 1 || out.Status != pb.AnswerStatus_ANSWER_STATUS_ANSWERED {
		return false
	}
	topic, ok := strings.CutPrefix(fact.Id, "s:advice:knowledge-")
	if !ok {
		return false
	}
	card := knowledge.published(adviceTopic("knowledge-"+topic), r.Context.Audience, r.Context.GeneratedAt.AsTime())
	if card == nil {
		return false
	}
	ref := "rule:" + card.ID + "@" + card.Version
	e := out.Evidence[0]
	return fact.TargetId == targetApplication && len(fact.Variants) > 0 &&
		!slices.ContainsFunc(fact.Variants, func(v *pb.StatementVariant) bool { return v.GetText() != card.Explanation }) &&
		slices.Equal(fact.EvidenceIds, []string{ref}) && e.GetId() == ref && e.GetSourceRef() == ref &&
		e.GetKind() == pb.EvidenceKind_EVIDENCE_KIND_POLICY && e.GetState() == pb.EvidenceState_EVIDENCE_STATE_VERIFIED
}

// Search the published articles in one RPC when the case routes do not
// supply an answer. Candidate articles are optional: only the selected source
// may appear in the reply. A failed search must never display the entire pool.
func lookupKnowledge(ctx context.Context, target string, req *pb.HelpRequest, v View, now time.Time) (*pb.HelpResponse, error) {
	topics := knowledge.lookupTopics(req.Question, req.Context.Audience, now)
	return lookupPublishedTopics(ctx, target, req, v, now, topics)
}

func lookupPublishedTopics(ctx context.Context, target string, req *pb.HelpRequest, v View, now time.Time, topics []adviceTopic) (*pb.HelpResponse, error) {
	if len(topics) == 0 {
		return localHelpDecision(req, decisionClarify, []adviceTopic{knowledgeLookup}), nil
	}
	packet := minimizeHelpRequest(req)
	deadline := packet.Context.ValidUntil
	if _, err := advisorAnswer(packet, v, topics, now); err != nil {
		return nil, err
	}
	if deadline.AsTime().Before(packet.Context.ValidUntil.AsTime()) {
		packet.Context.ValidUntil = deadline
	}
	packet.Context.InterfaceContext = nil
	answer, err := Call(ctx, target, packet)
	if err == nil && answer.PromptVersion == compositionPolicy.KnowledgeVersion {
		return answer, nil
	}
	missing := localHelpDecision(req, decisionClarify, []adviceTopic{knowledgeLookup})
	if err != nil {
		if !errors.Is(err, ErrModelRejected) && !errors.Is(err, ErrModelBusy) {
			return nil, err
		}
		missing.FallbackReason = pb.FallbackReason_FALLBACK_REASON_INVALID_MODEL_OUTPUT
		if errors.Is(err, ErrModelBusy) {
			missing.FallbackReason = pb.FallbackReason_FALLBACK_REASON_QUEUE_FULL
		}
	} else {
		missing.FallbackReason = answer.FallbackReason
	}
	if missing.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE {
		missing.Blocks[0].Items[0].Text = "Сейчас не удалось получить ответ. Попробуйте чуть позже."
	}
	return missing, nil
}

const advisorFactsVersion = "help-advisor-facts-v1"

var sourceNarration = regexp.MustCompile(`(?i)баз[а-яё]* знани[а-яё]*|(?:согласно|из|в|по) (?:этой |нашей |данной )?стать[еияиью]|предоставленн[а-яё]* контекст`)

func preservesCaseField(id, text, source string) bool {
	return text == source || !fixedAdviceTopic(adviceTopic(strings.TrimPrefix(id, "s:advice:")))
}

// The private verifier has checked meaning in both directions for each item.
// Rebind every rewritten item to its own authorized fact, including all dates
// and amounts, before accepting any prose from that service.
func applyAdvisorFacts(req *pb.HelpRequest, canonical, received *pb.HelpResponse) (*pb.HelpResponse, error) {
	invalid := errors.New("INVALID_ADVISOR_COMPOSITION")
	if !isAdvisorComposition(req) || received.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL ||
		received.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE || received.Status != canonical.Status ||
		len(canonical.Blocks) == 0 || len(canonical.Blocks) != len(received.Blocks) {
		return nil, invalid
	}
	out := proto.Clone(canonical).(*pb.HelpResponse)
	length := 0
	for i, block := range out.Blocks {
		remote := received.Blocks[i]
		if remote == nil || block.Kind != remote.Kind || len(block.Items) != len(remote.Items) {
			return nil, invalid
		}
		for j, fact := range block.Items {
			item := remote.Items[j]
			if item == nil || fact.StatementId == "" || item.StatementId != fact.StatementId ||
				!slices.Equal(item.EvidenceIds, fact.EvidenceIds) || len(item.EvidenceIds) == 0 {
				return nil, invalid
			}
			text := strings.TrimSpace(item.Text)
			if sourceNarration.MatchString(text) || !preservesCaseField(fact.StatementId, text, fact.Text) {
				return nil, invalid
			}
			if text != fact.Text && (validateComposedText(text, fact.Text, 900) != nil ||
				validateProseQuantities(fact.Text, text) != nil) {
				return nil, invalid
			}
			fact.Text = text
			length += utf8.RuneCountInString(text)
		}
	}
	limit := 1800
	if req.Context.Audience == pb.Audience_AUDIENCE_ANALYST {
		limit = 5000
	}
	if length > limit {
		return nil, invalid
	}
	out.PromptVersion = advisorFactsVersion
	return out, nil
}

func articleCopy(answer, article string) bool {
	words := func(s string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ReplaceAll(strings.ToLower(s), "ё", "е"), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r)
		}), " ") + " "
	}
	a, b := words(answer), words(article)
	return strings.Contains(a, b) || strings.Contains(b, a)
}

// The semantic verifier has occasionally confused the date named in a request
// with its creation date, and the right to submit with being an employee.
var (
	wrongPatentDate      = regexp.MustCompile(`(?i)(?:дат[а-яё]*|момент|день) (?:подачи|выдачи|оформления|создания|отправки|получения)|(?:подан|выдан)[а-яё]* (?:заявк|требован)`)
	submissionActor      = regexp.MustCompile(`(?i)(?:сотрудник|пользователь|клиент|вы |вам )[а-яё ]{0,28}(?:отправ|подат|пода[её]т)|(?:отправ|подат)[а-яё ]{0,32}(?:сотрудник|пользователь)`)
	submissionPermission = regexp.MustCompile(`(?i)(?:с |есть |име[а-яё]* |облада[а-яё]* |соответствующ[а-яё]* )(?:необходим[а-яё]* |соответствующ[а-яё]* )?(?:прав[а-яё]*|полномочи[а-яё]*)|уполномоченн[а-яё]*|разрешен[а-яё]* (?:подача|отправка)`)
)

func preservesArticleMeaning(id, text string) bool {
	switch id {
	case "s:advice:knowledge-patent_right":
		return !wrongPatentDate.MatchString(text)
	case "s:advice:knowledge-app_draft_submission":
		return !submissionActor.MatchString(text) || submissionPermission.MatchString(text)
	default:
		return true
	}
}
