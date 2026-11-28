package assistanthelp

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantrpc"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

// An empty topic list delegates this original span to the ordinary help route.
type intentPart struct {
	question string
	topics   []adviceTopic
}

var questionIntentTopics = map[pb.QuestionIntent]adviceTopic{
	pb.QuestionIntent_QUESTION_INTENT_RATE:           offerRateAdvice,
	pb.QuestionIntent_QUESTION_INTENT_AMOUNT:         offerAmountAdvice,
	pb.QuestionIntent_QUESTION_INTENT_TERM:           offerTermAdvice,
	pb.QuestionIntent_QUESTION_INTENT_EXPIRY:         offerExpiryAdvice,
	pb.QuestionIntent_QUESTION_INTENT_EARLY_FEE:      earlyRepaymentFeeAdvice,
	pb.QuestionIntent_QUESTION_INTENT_AMBIGUOUS_TERM: offerTermClarification,
	pb.QuestionIntent_QUESTION_INTENT_AMBIGUOUS_FEE:  offerFeeClarification,
}

var (
	ordinaryAcceptance = regexp.MustCompile(`(?:^|[, ])если (?:я |мы )?(?:соглашусь|согласимся|приму|примем)(?: (?:на )?(?:(?:это|ваше|текущее) )?(?:предложение|оферту))?(?:[,—–-]| +[—–-]|$)`)
	foreignOffer       = regexp.MustCompile(`чуж|(?:друг(?:ой|ого|ом|их|ие|ую)|сторонн[а-яё]*|соседн[а-яё]*) (?:банк|заявк|компани|клиент|предложен|оферт)|сосед`)
	differentFee       = regexp.MustCompile(`(?:комисси[а-яё]*|плат[а-яё]*|сбор[а-яё]*) (?:за |при |по |для )?(?:выдач|обслуживан|оформлен|перевод|сняти|посредник|агент)|агентск[а-яё]* (?:комисси|вознагражден)`)
)

// Cross-case references, other transactions, calculations and definitions
// cannot be answered by reading a value from the selected offer.
var differentOfferSubject = regexp.MustCompile(`(?i)поставщик|аренд|рефинансирован|депозит|вклад|ключев[а-яё]* ставк|запрошенн[а-яё]* сумм|что (?:такое|означает|значит)|в чем разниц|от (?:чего|чем) завис|рассчитай|посчитай|пересчитай`)

func parseQuestion(ctx context.Context, target string, audience pb.Audience, question string) []intentPart {
	if target == "" || !AdvisorEnabled() {
		return nil
	}
	if decision, _ := classifyHelpQuestion(question); decision == decisionDeny || decision == decisionClarify {
		return nil
	}
	if _, definition := questionPolicy.Definitions[questionKey(question)]; definition {
		return nil
	}
	conn, err := assistantrpc.Dial(target)
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()
	request := &pb.ParseQuestionRequest{Question: question, Audience: audience}
	reply, err := pb.NewAssistantHelpServiceClient(conn).ParseQuestion(ctx, request)
	if err != nil || reply.GetModelVersion() != compositionPolicy.ModelVersion {
		return nil
	}
	return validatedIntentParts(question, reply.Parts)
}

func validatedIntentParts(question string, parts []*pb.QuestionPart) []intentPart {
	key := strings.ReplaceAll(questionKey(question), "ё", "е")
	if len(parts) == 0 || len(parts) > 12 || negativeRequest.MatchString(key) || otherObject.MatchString(key) || foreignOffer.MatchString(key) {
		return nil
	}
	remaining := question
	var parsed []intentPart
	financial, hasBackground := false, false
	for _, part := range parts {
		if part.GetSpan() == "" || !strings.HasPrefix(remaining, part.Span) {
			return nil
		}
		remaining = remaining[len(part.Span):]
		q := intentQuestion(part.Span)
		if q == "" {
			return nil
		}
		topics, ok := spanIntentTopics(part.Span, part.Intents)
		if !ok {
			return nil
		}
		if len(parts) > 1 && isBackgroundStatement(part.Span, slices.Contains(part.Intents, pb.QuestionIntent_QUESTION_INTENT_CONTEXT)) {
			hasBackground = true
			continue
		}
		if len(topics) > 0 {
			financial = true
		} else if i := len(parsed) - 1; i >= 0 && (len(parsed[i].topics) == 0 || offerReferenceFragment.MatchString(strings.ReplaceAll(questionKey(q), "ё", "е"))) {
			// Bind a standalone offer reference to its field and rejoin
			// neighbouring ordinary spans before invoking their usual route.
			parsed[i].question += part.Span
			continue
		}
		if i := len(parsed) - 1; i >= 0 && len(topics) > 0 && len(parsed[i].topics) == 0 && offerReferenceFragment.MatchString(strings.ReplaceAll(questionKey(intentQuestion(parsed[i].question)), "ё", "е")) {
			parsed[i].topics = topics
			parsed[i].question += part.Span
		} else {
			parsed = append(parsed, intentPart{question: part.Span, topics: topics})
		}
	}
	if remaining != "" || len(parsed) == 0 || !financial && !hasBackground {
		return nil
	}
	for i := range parsed {
		parsed[i].question = intentQuestion(parsed[i].question)
	}
	return parsed
}

func intentQuestion(span string) string {
	q := strings.Trim(span, " \n\t\r,;.!?")
	for _, prefix := range []string{"а также ", "и ", "а "} {
		if strings.HasPrefix(strings.ToLower(q), prefix) {
			return strings.TrimSpace(q[len(prefix):])
		}
	}
	return q
}

// Model spans can contain standalone grammatical fragments such as "по
// моему предложению". Keep them with their field, not as unanswered requests.
var offerReferenceFragment = questionForms(
	`(?:(?:у|в|по|из|для) )?(?:(?:мо[её][а-яё]*|наш[а-яё]*|эт[а-яё]*|текущ[а-яё]*|действующ[а-яё]*) )?(?:предложени[а-яё]*|оферт[а-яё]*|заявк[а-яё]*)(?: банка)?`,
	`(?:банк )?(?:в итоге |все же |в итоге банк )?(?:вписал|указал|записал|предложил|поставил)[аи]? (?:в|по) (?:мо[её][а-яё]* |наш[а-яё]* )?(?:предложени[а-яё]*|оферт[а-яё]*)`,
)

var earlyReturn = regexp.MustCompile(`досроч|раньше|заранее|досрок|до (?:окончания|истечения|срока|конца|последнего|назначенн|установленн|положенн|даты|графика)`)

// The customer's stated expectation qualifies a later question. It is
// neither a requested field nor evidence for the bank's actual offer.
var (
	statedExpectation = regexp.MustCompile(`^(?:я (?:думал[аи]?|считал[аи]?|ожидал[аи]?|рассчитывал[аи]?)|мне казалось|мы (?:думали|ожидали|считали))[, ]`)
	planningStatement = regexp.MustCompile(`^(?:(?:мне|нам) (?:надо|нужно|важно|необходимо) |(?:я |мы )?(?:хотим|хочу|собираюсь|собираемся|планирую|планируем) )?(?:заложить|спланировать|распланировать|запланировать|составить|учесть|распределить|прикинуть|(?:я |мы )?(?:планирую|планируем|составляю|составляем|сверяю|сверяем|закладываю|учитываю))(?: |$)`)
	planningObject    = regexp.MustCompile(`бюджет|расход|затрат|финанс|плат[её]ж|поступлени`)
	// First-person indicative morphology covers activities that need no
	// domain dictionary, such as preparing, comparing or budgeting.
	firstPersonVerb   = regexp.MustCompile(`^(?:(?:я|мы|сейчас|уже|пока) )*(?:[а-яё]{2,}(?:аю|яю|ую|ою|ею|лю|рю|аем|яем|уем|им|аюсь|яюсь|уюсь|юсь|аемся|яемся|уемся|имся)|(?:я|мы) [а-яё]{2,}(?:л|ла|ли|у|ю))(?: |$)`)
	reportedSituation = regexp.MustCompile(`^(?:(?:у меня|у нас) (?:уже |пока )?(?:есть|был[аио]?|оформлен[ао]?|открыт[ао]?|загружен[ао]?)|(?:мне|нам) предстоит|(?:раньше|в прошлом|прежде) (?:мне|нам)) (?:[^.?!;]+)$`)
	indirectRequest   = regexp.MustCompile(`(?:^|[ ,])(?:хочу|хотим|хочется|хотел(?:[аи])? бы|желани[ея]|требу[юе][а-яё]*|нужна помощь|нужен ответ|нужны данные|прошу|пожалуйста|[а-яё]{3,}(?:йте|ьте))(?:[ ,.?!]|$)`)
	requestMarker     = regexp.MustCompile(`(?:^|[ ,])(?:кто|что|чем|куда|где|сколько|зачем|когда|почему|как|как[а-яё]+|каки[а-яё]+|ли|уточн[а-яё]+|подскаж[а-яё]+|скаж[а-яё]+|назов[а-яё]+|покаж[а-яё]+|сообщ[а-яё]+|объясн[а-яё]+|расскаж[а-яё]+|перечисл[а-яё]+|пришл[а-яё]+|нужен ответ|интересует|просьба|прошу|узнать|понять|пришли|напиши[а-яё]*|сравни(?:те)?|подбери[а-яё]*|рассчита[а-яё]*|проверь[а-яё]*)(?:[ ,.?!]|$)`)
)

// Never hide a question or imperative solely because the model called it
// context. Only a complete, affirmative first-person premise can be omitted.
func isBackgroundStatement(span string, marked bool) bool {
	q := questionKey(span)
	if !strings.HasSuffix(q, ".") || strings.ContainsAny(strings.TrimSuffix(q, "."), ".?!;:") {
		return false
	}
	// A comma after "I thought" can introduce a declarative subordinate clause.
	q = strings.Replace(q, ", что ", ", ", 1)
	if requestMarker.MatchString(q) {
		return false
	}
	if statedExpectation.MatchString(q) || planningStatement.MatchString(q) && planningObject.MatchString(q) {
		return true
	}
	return marked && !indirectRequest.MatchString(q) && (firstPersonVerb.MatchString(q) || reportedSituation.MatchString(strings.TrimSuffix(q, ".")))
}

func spanIntentTopics(span string, intents []pb.QuestionIntent) ([]adviceTopic, bool) {
	if slices.Equal(intents, []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_OTHER}) || slices.Equal(intents, []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_CONTEXT}) {
		return nil, true
	}
	if len(intents) == 0 {
		return nil, false
	}
	seen := make(map[pb.QuestionIntent]bool, len(intents))
	for _, intent := range intents {
		if _, known := questionIntentTopics[intent]; !known || seen[intent] {
			return nil, false
		}
		seen[intent] = true
	}
	q := intentQuestion(span)
	if explicitlyNonfinancial(q) || isBackgroundStatement(span, false) {
		return nil, true
	}
	// An ambiguity label also needs a subject in this clause. A model
	// can otherwise ask about a term when the user mentioned only status.
	intents = slices.DeleteFunc(slices.Clone(intents), func(intent pb.QuestionIntent) bool {
		return intent == pb.QuestionIntent_QUESTION_INTENT_AMBIGUOUS_TERM && !termSubject.MatchString(q) ||
			intent == pb.QuestionIntent_QUESTION_INTENT_AMBIGUOUS_FEE && !feeSubject.MatchString(q)
	})
	if len(intents) == 0 {
		return nil, true
	}
	topics := validateFinancialIntents(q, intents)
	return topics, len(topics) > 0
}

func explicitlyNonfinancial(q string) bool {
	key := questionKey(q)
	if otherSubject.MatchString(key) {
		return true
	}
	for _, topic := range adviceTopics(SelectionRequest{Mode: modeQuestion, Question: q}) {
		switch topic {
		case statementReceiptAdvice, statementReviewAdvice, statementPeriodAdvice, documentsAdvice, callbackAdvice:
			return true
		default:
			if articleTopic(topic) && knowledge.searchTopic(key) != "" {
				return true
			}
		}
	}
	return false
}

var (
	termSubject = regexp.MustCompile(`(?i)срок|период|когда|дат[а-яё]*|длительн|долго|врем[ея]|длит[ьс]`)
	feeSubject  = regexp.MustCompile(`(?i)комисси|плат|сбор|расход|стои|возьм|спиш|удерж|взим|обойд[её]тся`)
	termMention = regexp.MustCompile(`(?:^|[ ,])срок(?:а|и|е|у|ом|ам|ами|ах)?(?:$|[ ,])`)
	termMeaning = regexp.MustCompile(`на (?:какой |какое время |сколько |весь )?срок|кредитован|срок (?:самого )?кредита|кредит (?:дают|выдают|предлагают)|действ|годен|истеч|истек|истеч[её]т|заканчива|окончани|кончится|решени|согласи|соглаш|приня|приму|примем|подпис|акцепт|возвр|погаш|погас|выплат|верну|верн[её]м|отда[вт]|рассчитан|месяц|лет|год[аоу]? |длительн|период кредит|за какой период|сколько времени|до како(?:й|го) (?:дат|числ|дня)`)
)

func validateFinancialIntents(q string, intents []pb.QuestionIntent) []adviceTopic {
	key := strings.ReplaceAll(questionKey(q), "ё", "е")
	if differentOfferSubject.MatchString(key) || differentFee.MatchString(key) || strings.ContainsFunc(key, unicode.IsDigit) {
		return nil
	}
	// The local full-clause grammar fails on unrecognised words. When it
	// does prove a single financial field, a different model suggestion
	// would disclose an additional value the user did not ask for.
	if fixed := explicitOfferField(key); fixed != "" {
		return []adviceTopic{fixed}
	}
	var topics []adviceTopic
	for _, intent := range intents {
		topic := questionIntentTopics[intent]
		if (topic == offerTermAdvice || topic == offerExpiryAdvice) && termMention.MatchString(key) && !termMeaning.MatchString(key) {
			topic = offerTermClarification
		}
		if topic == earlyRepaymentFeeAdvice && !earlyReturn.MatchString(key) {
			topic = offerFeeClarification
		}
		topics = appendIntentTopics(topics, topic)
	}
	if conditionalRequest.MatchString(ordinaryAcceptance.ReplaceAllString(key, " ")) && !slices.Equal(topics, []adviceTopic{earlyRepaymentFeeAdvice}) {
		return nil
	}
	return retainExplicitTopics(q, topics)
}

func explicitOfferField(q string) adviceTopic {
	if field := ambiguousOfferField(q); field != "" {
		return field
	}
	field := caseFieldFor(q)
	switch field {
	case offerRateAdvice, offerAmountAdvice, offerTermAdvice, offerExpiryAdvice, earlyRepaymentFeeAdvice:
		if (field == offerTermAdvice || field == offerExpiryAdvice) && termMention.MatchString(q) && !termMeaning.MatchString(q) {
			return offerTermClarification
		}
		return field
	}
	return ""
}

// Full span coverage alone does not establish that every requested field made
// it into the model's list. Preserve unambiguous fields proven by the local
// grammar. A span swallowing a separate known nonfinancial request is invalid.
func retainExplicitTopics(q string, topics []adviceTopic) []adviceTopic {
	if len(topics) == 0 {
		return nil
	}
	for _, proven := range adviceTopics(SelectionRequest{Mode: modeQuestion, Question: q}) {
		switch proven {
		case offerTermAdvice, offerExpiryAdvice:
			if slices.Contains(topics, offerTermClarification) {
				continue
			}
		case offerAmountAdvice, offerRateAdvice, earlyRepaymentFeeAdvice:
		case offerTermClarification:
			topics = slices.DeleteFunc(topics, func(t adviceTopic) bool { return t == offerTermAdvice || t == offerExpiryAdvice })
		case offerFeeClarification:
			topics = slices.DeleteFunc(topics, func(t adviceTopic) bool { return t == earlyRepaymentFeeAdvice })
		default:
			continue
		}
		topics = appendIntentTopics(topics, proven)
	}
	return topics
}

func appendIntentTopics(topics []adviceTopic, more ...adviceTopic) []adviceTopic {
	for _, topic := range more {
		if !slices.Contains(topics, topic) {
			topics = append(topics, topic)
		}
	}
	return topics
}

func cardIntentTopics(parts []intentPart) []adviceTopic {
	var all []adviceTopic
	for _, part := range parts {
		topics := part.topics
		if len(topics) == 0 {
			topics = adviceTopics(SelectionRequest{Mode: modeQuestion, Question: part.question})
			if len(topics) == 0 {
				topics = []adviceTopic{unrecognizedAdvice}
			}
		}
		all = appendIntentTopics(all, topics...)
	}
	return all
}

// An unclassified request about an offer must not fall through to a general
// case summary. Such a summary could include documents or unrelated values.
func unresolvedOfferQuestion(question string, topics []adviceTopic) bool {
	if len(topics) > 0 || generalKnowledgeQuestion(questionKey(question)) {
		return false
	}
	q := strings.ReplaceAll(questionKey(question), "ё", "е")
	return mentionsTerm(q, []string{"предложен", "оферт", "досроч", "погас", "погаш", "согласи", "процент", rateStem, "выплат", "комисси", "сколько дадут"})
}
