package assistanthelp

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

type cabinetPart struct {
	Question string `json:"question"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
}

// Only split punctuation and conjunctions that introduce an independent question.
// Keep document names, numeric amounts and subordinate conditions intact.
var cabinetClauseStart = regexp.MustCompile(`(?i)(?:,\s*|\s+(?:и|а|а также)\s+|,\s*(?:и|а|а также)\s+)(что|где|зачем|когда|почему|кто|кем|как(?:ая|ие|ой|их|ого|ую|ом|ов|ова|овы)?|сколько|чем|для чего|на каком|на какой|за какой|за какие|до какого|до какой|в какие|в ч[её]м|на сколько|под какой|под сколько|чему равн[ао]?|[а-яё]+ ли|покажи|объясни(?:те)?|подскажи(?:те)?|проверь)(?:[ ,]|$)`)

// The comma in "расскажите, что ..." or "посмотрите, что ..." introduces
// the object of the verb. A leading time clause qualifies the main question.
var (
	introducesClause = regexp.MustCompile(`(?i)(?:^| )(?:объясни(?:те)?|подскажи(?:те)?|расскажи(?:те)?|уточни(?:те)?|скажите|поясни(?:те)?|понять|узнать|посмотреть|уточнить)(?: пожалуйста)?$`)
	// A completed event after a bare comma qualifies the action being asked about.
	// An explicit conjunction still introduces a separate question about timing.
	completedEvent = regexp.MustCompile(`(?i)^когда (?:[а-яё-]+ ){0,5}(?:приня(?:т[аоы]?|л[аи]?)|согласова(?:н[аоы]?|л[аи]?)|подписа(?:н[аоы]?|л[аи]?)|отправ(?:лен[аоы]?|ил[аи]?)|одобр(?:ен[аоы]?|ил[аи]?))(?:[ ,]|$)`)
)

var leadingTimeClause = regexp.MustCompile(`(?i)^когда (?:банк |у нас )?(?:прос[яи]т|запрашива|требу)`)

// A full stop can end an independent request or belong to a date or unit.
var (
	sentenceBreak    = regexp.MustCompile(`[?!;\n]+|\.(?:\s+|$)`)
	unitAbbreviation = regexp.MustCompile(`(?i)(?:^| )(?:руб|коп|тыс|млн|млрд|г|гг|мес)$`)
)

func questionSentences(question string) []string {
	var sentences []string
	start := 0
	for _, bound := range sentenceBreak.FindAllStringIndex(question, -1) {
		head := strings.TrimSpace(question[start:bound[0]])
		if question[bound[0]] == '.' && unitAbbreviation.MatchString(head) {
			continue
		}
		if head != "" {
			sentences = append(sentences, head)
		}
		start = bound[1]
	}
	if tail := strings.TrimSpace(question[start:]); tail != "" {
		sentences = append(sentences, tail)
	}
	return sentences
}

func cabinetClauses(question string) []string {
	var parts []string
	for _, sentence := range questionSentences(question) {
		if strings.HasPrefix(questionKey(sentence), "и ") {
			sentence = strings.TrimSpace(sentence[len("и "):])
		}
		start := 0
		key := questionKey(sentence)
		if !conditionalRequest.MatchString(key) && !negativeRequest.MatchString(key) {
			for _, index := range cabinetClauseStart.FindAllStringSubmatchIndex(sentence, -1) {
				clause := strings.TrimSpace(sentence[start:index[0]])
				if strings.TrimSpace(sentence[index[0]:index[2]]) == "," && (introducesClause.MatchString(clause) ||
					leadingTimeClause.MatchString(clause) || completedEvent.MatchString(sentence[index[2]:])) {
					continue
				}
				if clause != "" {
					parts = append(parts, clause)
				}
				start = index[2]
			}
		}
		if clause := strings.TrimSpace(sentence[start:]); clause != "" {
			parts = append(parts, clause)
		}
	}
	return parts
}

const (
	cabinetAnswer  = "answer"
	cabinetMissing = "missing"
	cabinetAnalyst = "ANALYST"
)

func cabinetPartKind(question string) string {
	q := strings.ReplaceAll(questionKey(question), "ё", "е")
	q = trimAdvicePoliteness(strings.Trim(q, ".?! "))
	if otherSubject.MatchString(q) {
		return string(outsideAdvice)
	}
	if casePossessive.MatchString(q) || (mentionsTerm(q, []string{"получили ли", "уже получ"}) && mentionsTerm(q, []string{"выписк", "файл", "документ"})) ||
		caseFieldFor(q) != "" || offerFieldFor(q, false) != "" || otherObject.MatchString(q) || mentionsTerm(q, []string{
		"выписку получили", "уже загруз", "когда решение", "когда будет решение",
		"моя заявк", "моей заявк", "мою заявк", "моему делу", "моего дела", "моим документ", "мою выписк",
		"моя ставк", "мое предложени", "мне предлож", "эта заявк", "этой заявк", "у меня", "мой лимит",
	}) {
		return targetApplication
	}
	if knowledge.searchTopic(q) != "" || generalKnowledgeQuestion(q) {
		return cabinetAnswer
	}
	switch topicForClause(q) {
	case outsideAdvice, callbackAdvice:
		return string(outsideAdvice)
	case knowledgeLookup:
		return cabinetAnswer
	case unrecognizedAdvice:
		if !bankQuestion(q) {
			return string(outsideAdvice)
		}
		return cabinetAnswer
	default:
		return targetApplication
	}
}

func cabinetKnowledge(ctx context.Context, target, recipient, question string) (string, bool) {
	if target == "" || !AdvisorEnabled() || ctx.Err() != nil {
		return "", false
	}
	audience := pb.Audience_AUDIENCE_CLIENT
	if recipient == cabinetAnalyst {
		audience = pb.Audience_AUDIENCE_ANALYST
	}
	now := time.Now().UTC()
	// The RPC envelope requires an application UUID. Nil denotes public guidance:
	// no case is looked up and no selected-case values are populated.
	c := &pb.HelpContext{
		SchemaVersion: 1, ContextId: knowledgeDigest, ApplicationId: uuid.Nil.String(),
		Audience: audience, CatalogVersion: CatalogVersion, SourceRevision: knowledge.Release, PolicyVersion: knowledge.Release,
		GeneratedAt: timestamppb.New(now), ValidUntil: timestamppb.New(now.Add(90 * time.Second)), Freshness: pb.Freshness_FRESHNESS_CURRENT,
		Targets: []*pb.Target{{Id: targetApplication, Label: "Заявка", Kind: pb.TargetKind_TARGET_KIND_PROFILE}},
	}
	req := &pb.HelpRequest{
		RequestId: uuid.NewString(), Context: c, Mode: pb.HelpMode_HELP_MODE_QUESTION,
		Detail: pb.Detail_DETAIL_CONCISE, Question: question, Locale: helpLocale,
	}
	topics := knowledge.lookupCabinetTopics(question, audience, now, recipient)
	reply, err := lookupPublishedTopics(ctx, target, req, View{}, now, topics)
	if err != nil || reply.GetFallbackReason() != pb.FallbackReason_FALLBACK_REASON_NONE {
		return "", false
	}
	if reply.Status == pb.AnswerStatus_ANSWER_STATUS_ANSWERED && reply.PromptVersion == compositionPolicy.KnowledgeVersion && len(reply.Blocks) == 1 && len(reply.Blocks[0].Items) == 1 {
		return reply.Blocks[0].Items[0].Text, true
	}
	return "", true
}

func cabinetIntentParts(ctx context.Context, target, recipient, question string, clauses []string) []intentPart {
	var planned []intentPart
	if recipient == "CLIENT" || recipient == cabinetAnalyst {
		audience := pb.Audience_AUDIENCE_CLIENT
		if recipient == cabinetAnalyst {
			audience = pb.Audience_AUDIENCE_ANALYST
		}
		planned = parseQuestion(ctx, target, audience, question)
	}
	if len(planned) == 0 {
		for _, clause := range clauses {
			planned = append(planned, intentPart{question: clause})
		}
	} else {
		var split []intentPart
		for _, part := range planned {
			if len(part.topics) > 0 {
				split = append(split, part)
				continue
			}
			for _, clause := range cabinetClauses(part.question) {
				split = append(split, intentPart{question: clause})
			}
		}
		planned = split
	}
	return planned
}

// ServeCabinet answers general product questions without loading any application.
// Application-specific clauses are handed back to the authenticated case flow.
func ServeCabinet(w http.ResponseWriter, r *http.Request, target, recipient string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
		return
	}
	if !authorizeSource(w, r, assistantauth.Check) {
		return
	}
	var input struct {
		Question string `json:"question"`
	}
	if readAssistantJSON(w, r, &input) != nil || utf8.RuneCountInString(input.Question) > 1000 ||
		strings.ContainsFunc(input.Question, func(r rune) bool { return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' }) {
		httpjson.Problem(w, 400, "INVALID_HELP_REQUEST")
		return
	}
	clauses := cabinetClauses(input.Question)
	if len(clauses) == 0 {
		httpjson.Problem(w, 400, "INVALID_HELP_REQUEST")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), rpcTimeout())
	defer cancel()
	planned := cabinetIntentParts(ctx, target, recipient, input.Question, clauses)
	parts := make([]cabinetPart, 0, len(planned))
	failed := 0
	for _, intent := range planned {
		part := cabinetPart{Question: intent.question}
		decision, normalized := classifyHelpQuestion(intent.question)
		if decision == decisionDeny || decision == decisionClarify {
			part.Kind, part.Text = cabinetMissing, "Уточните вопрос о продукте или о своей заявке."
		} else {
			part.Kind = cabinetPartKind(normalized)
			if len(intent.topics) > 0 {
				part.Kind = targetApplication
				var questions []string
				for _, topic := range intent.topics {
					if topic == offerTermClarification || topic == offerFeeClarification {
						questions = append(questions, clarificationReply(topic))
					}
				}
				if len(questions) == len(intent.topics) {
					parts = append(parts, cabinetPart{Question: intent.question, Kind: cabinetMissing, Text: strings.Join(questions, " ")})
					continue
				}
			}
			switch part.Kind {
			case targetApplication:
				part.Text = "Чтобы уточнить это по вашим данным, выберите заявку."
			case string(outsideAdvice):
				part.Text = "Могу помочь с заявкой, документами или условиями предложения."
			default:
				answer, available := cabinetKnowledge(ctx, target, recipient, normalized)
				part.Text = answer
				if answer == "" {
					part.Kind, part.Text = cabinetMissing, "По этому вопросу у меня нет подтверждённых сведений."
				}
				if !available {
					part.Text = "Сейчас не удалось получить ответ. Попробуйте чуть позже."
					failed++
				}
			}
		}
		parts = append(parts, part)
	}
	if !authorizeSource(w, r, assistantauth.Check) {
		return
	}
	if failed == len(parts) {
		w.Header().Set("Retry-After", "2")
		httpjson.Problem(w, 503, "HELP_SOURCE_UNAVAILABLE")
		return
	}
	httpjson.Write(w, 200, struct {
		Parts []cabinetPart `json:"parts"`
	}{parts})
}
