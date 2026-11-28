package assistanthelp

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// AdvisorEnabled gates both the read projection and public explanations so that a
// rolling rollback still accepts requests from an already deployed web client.
func AdvisorEnabled() bool {
	value, ok := os.LookupEnv("ASSISTANT_ADVISOR_ENABLED")
	if !ok || value == "" {
		return true
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

type adviceTopic string

const (
	knowledgeLookup         adviceTopic = "knowledge-lookup"
	reviewAdvice            adviceTopic = "current-review"
	statusAdvice            adviceTopic = "status"
	delayAdvice             adviceTopic = "delay"
	decisionDateAdvice      adviceTopic = "decision-date"
	statementReceiptAdvice  adviceTopic = "statement-receipt"
	statementReviewAdvice   adviceTopic = "statement-review"
	statementPeriodAdvice   adviceTopic = "statement-period"
	documentsAdvice         adviceTopic = "missing-documents"
	coverageAdvice          adviceTopic = "coverage"
	offerAmountAdvice       adviceTopic = "offer-amount"
	offerTermAdvice         adviceTopic = "offer-term"
	offerRateAdvice         adviceTopic = "offer-rate"
	offerExpiryAdvice       adviceTopic = "offer-expiry"
	earlyRepaymentFeeAdvice adviceTopic = "early-repayment-fee"
	offerPaymentAdvice      adviceTopic = "offer-payment"
	offerTermsAdvice        adviceTopic = "offer-terms"
	outsideAdvice           adviceTopic = "outside"
	callbackAdvice          adviceTopic = "callback"
	qualifiedAdvice         adviceTopic = "qualified"
	amountClarification     adviceTopic = "clarify-amount"
	periodClarification     adviceTopic = "clarify-period"
	offerTermClarification  adviceTopic = "clarify-offer-term"
	offerFeeClarification   adviceTopic = "clarify-offer-fee"
	ruleAdvice              adviceTopic = "rule"
	statementRuleAdvice     adviceTopic = "statement-rule"
	workflowAdvice          adviceTopic = "workflow"
	fileAdvice              adviceTopic = "file"
	restrictedAdvice        adviceTopic = "restricted"
	unrecognizedAdvice      adviceTopic = "unrecognized"
)

var (
	reviewQuestion = regexp.MustCompile(`^(?:(?:почему|как долго|долго ли) (?:банк )?(?:сейчас |все еще |еще )?рассматривает (?:мою |эту )?заявку|(?:как|на каком этапе) (?:сейчас )?(?:идет|проходит|находится) (?:рассмотрение|обработка) (?:моей |этой )?заявки|(?:что известно|какие есть сведения) о (?:текущем |ходе )?рассмотрении (?:этого |моего )?(?:дела|заявки))$`)
	contrastBreak  = regexp.MustCompile(`\s+(?:а|но)\s+`)
	clauseBreak    = regexp.MustCompile(`\s+(?:а также|и|а|но)\s+`)
	offerQuestion  = questionForms(
		`(?:сколько(?: денег)?|(?:на )?какую сумму) (?:(?:мне |нам )?предл(?:ожил|агает) банк|банк (?:мне |нам )?предл(?:ожил|агает))`,
		`(?:сколько денег|какая сумма) (?:в (?:оферте|предложении)|по (?:оферте|предложению))(?: банка)?`,
	)
	offerField = regexp.MustCompile(`^(?:(?:какие|какой|какая|какова|каковы|каков|покажи|назови|уточни) )?` +
		`(сумм[ау]|размер|срок(?: кредита| кредитования)?|(?:процентн(?:ая|ую) )?ставк[ау]|(?:ежемесячный )?платеж)` +
		`( (?:по |в |у )?(?:(?:действующ|текущ)(?:ей|его|ем|ему) )?(?:оферт[аыуе]|предложени[яиею])(?: банка)?)?$`)
	stageQuestion      = regexp.MustCompile(`^(?:на (?:какой стадии|каком этапе) (?:сейчас )?(?:находится )?(?:(?:моя|мое|наша|наше|эта|это) )?(?:заявка|обращение|дело)(?: сейчас)?|(?:каков|какой|покажи) (?:сейчас |текущий )?(?:статус|статсу|статусс) (?:у )?(?:моей |этой )?(?:заявки|обращения|дела))$`)
	docsQuestion       = regexp.MustCompile(`^(?:(?:какие|какие еще) документы (?:мне |нам )?(?:(?:еще )?(?:нужно|надо|нужны|требуется) ?)?(?:добавить|дослать|загрузить|приложить|предоставить|представить|донести)?(?: (?:для|по) (?:этой |моей )?заявк[ие])?|что (?:еще )?(?:нужно|надо) (?:дослать|приложить|загрузить) (?:из документов|к заявке)|(?:что|чего) (?:еще )?не хватает из документов)$`)
	otherSubject       = regexp.MustCompile(`(?:^| )(?:погод[аыуе]|прогноз погоды|расписание автобусов)(?: |$)|^(?:переведи(?:те)?|как (?:по-английски|переводится)) .*(?:на (?:английский|немецкий|французский)|слово|фразу|текст)|^как (?:по-английски|переводится) `)
	callbackQuestion   = regexp.MustCompile(`^(?:(?:можете|можно|можешь) (?:мне )?)?(?:(?:закажи(?:те)?|заказать|организуй(?:те)?|организовать|закажешь) (?:мне )?(?:обратный )?звонок|(?:перезвоните|перезвони|перезвонить|позвоните|позвони|позвонить)(?: мне)?)(?: из банка| пожалуйста)?$`)
	negativeRequest    = regexp.MustCompile(`(?:^| )(?:не (?:показывай(?:те)?|покажите|надо|рассчитывай(?:те)?|считай(?:те)?|говори(?:те)?|сообщай(?:те)?|называй(?:те)?|выводи(?:те)?)|без расчета)(?: |$)`)
	conditionalRequest = regexp.MustCompile(`(?:^|[, ])(?:если|только если|при условии|только после)(?: |$)`)
	otherObject        = regexp.MustCompile(`(?:^| )(?:заявк[аеиу]|дел[оау]|обращени[еяю]) (?:№ ?|номер |[а-яa-z]{1,4}-)?[0-9]|(?:^| )(?:тому|тому самому|второму|прошлому) (?:периоду|документу|предложению)(?: |$)`)
	cleanAdvice        = strings.NewReplacer("ё", "е", "?", "", "!", "", ".", "", ",", "")
)

func questionForms(forms ...string) *regexp.Regexp {
	return regexp.MustCompile(`^(?:` + strings.Join(forms, "|") + `)$`)
}

// The same field can be asked on its own or share an offer reference with
// another field, as in "сумма и срок предложения".
func offerFieldFor(q string, scoped bool) adviceTopic {
	m := offerField.FindStringSubmatch(trimAdvicePoliteness(strings.TrimSpace(q)))
	if m == nil || (m[2] != "") != scoped {
		return ""
	}
	switch {
	case strings.HasPrefix(m[1], "сумм"), m[1] == "размер":
		return offerAmountAdvice
	case strings.HasPrefix(m[1], "срок"):
		return offerTermAdvice
	case strings.Contains(m[1], "ставк"):
		return offerRateAdvice
	default:
		return offerPaymentAdvice
	}
}

// Strip the request to speak, while keeping the requested action ("можете
// перезвонить", for example) intact for its own route.
var speakingRequest = regexp.MustCompile(`^(?:(?:вы )?можете|(?:ты )?можешь|не могли бы вы|не мог бы ты) (?:ли )?(?:вы |ты )?(?:мне |нам )?(?:сказать|назвать|подсказать|показать|уточнить|сообщить) `)

func trimAdvicePoliteness(q string) string {
	words := strings.Fields(q)
	for i := range words {
		words[i] = strings.Trim(words[i], ",")
	}
	for len(words) > 0 && (words[0] == "подскажи" || words[0] == "подскажите" || words[0] == "пожалуйста") {
		words = words[1:]
	}
	if len(words) > 0 && words[len(words)-1] == "пожалуйста" {
		words = words[:len(words)-1]
	}
	return strings.TrimSpace(speakingRequest.ReplaceAllString(strings.Join(words, " "), ""))
}

// A term without a duration or an acceptance event has two meanings.
var (
	bareOfferTerm = questionForms(`(?:а )?(?:(?:и |до )?како(?:й|го)|какие|что (?:там )?(?:со|по)) (?:(?:там|тогда|же|тут|у меня|у нас|у него|в нем) )?(?:срок|срока|сроки|срокам|сроками|сроком)(?: по (?:моей заявке|предложению))?`)
	bareOfferFee  = questionForms(`(?:а )?(?:(?:и )?какая|сколько|какова|есть ли|будет ли|что (?:с|по)) (?:комисси[яиейю]+|доплата|сбор)(?: по предложению)?`)
)

func ambiguousOfferField(q string) adviceTopic {
	if bareOfferTerm.MatchString(q) {
		return offerTermClarification
	}
	if bareOfferFee.MatchString(q) {
		return offerFeeClarification
	}
	return ""
}

func topicForClause(q string) adviceTopic {
	if t := ambiguousOfferField(q); t != "" {
		return t
	}
	if negativeRequest.MatchString(q) || otherObject.MatchString(q) || qualifiedIntent(q) {
		return qualifiedAdvice
	}
	if t := caseFieldFor(q); t != "" {
		return t
	}
	switch {
	case reviewQuestion.MatchString(q):
		return reviewAdvice
	case offerQuestion.MatchString(q):
		return offerAmountAdvice
	case stageQuestion.MatchString(q):
		return statusAdvice
	case docsQuestion.MatchString(q):
		return documentsAdvice
	case callbackQuestion.MatchString(q):
		return callbackAdvice
	case otherSubject.MatchString(q):
		return outsideAdvice
	}
	switch q {
	case "какие условия кредита", "какие условия по оферте", "какие условия банк предложил", "какие условия предложил банк", "какие у меня условия по кредиту", "условия предложения", "условия оферты", "какие условия предложения банка":
		return offerTermsAdvice
	case "какая сумма", "какую сумму", "сколько денег", "какой размер суммы", "о какой сумме речь":
		return amountClarification
	case "за какой период", "какой период нужен", "за какое время", "какой именно период":
		return periodClarification
	case "пока банк рассматривает заявку что от меня требуется", "почему банк сейчас рассматривает мою заявку", "что известно о текущем рассмотрении этого дела", "что известно о текущем рассмотрении заявки", "почему моя заявка сейчас на рассмотрении":
		return reviewAdvice
	case "какой статус", "какой текущий статус", "какой статус заявки", "какой текущий статус заявки", "какой у заявки статус", "какой сейчас статус заявки", "статус заявки", "статус", "на каком этапе заявка", "на каком этапе моя заявка", "где сейчас заявка", "что со статусом заявки":
		return statusAdvice
	case "почему статус не меняется", "почему не меняется статус", "почему заявка не движется", "почему заявка стоит", "почему так долго", "почему статус заявки не меняется", "почему заявка зависла", "почему заявка застряла", "почему застряла заявка", "почему зависла заявка", "почему моя заявка застряла", "почему моя заявка зависла", "почему заявка еще на рассмотрении":
		return delayAdvice
	case "каких документов не хватает", "каких документов не хватает по заявке", "каких документов еще не хватает", "какие документы нужны", "какие документы нужны по заявке", "какие документы нужны для заявки", "какие документы еще нужны", "какие документы добавить", "что из документов нужно приложить", "какие документы нужно приложить", "чего не хватает из документов", "покажи список недостающих документов", "список недостающих документов":
		return documentsAdvice
	case "посчитай покрытие", "рассчитай покрытие", "покрытие закупки", "рассчитай покрытие закупки", "посчитай покрытие закупки", "хватит ли денег на закупку", "хватит ли предложения на закупку", "хватит ли кредита на закупку", "покроет ли предложение закупку", "покрывает ли предложение закупку", "сколько не хватает на закупку":
		return coverageAdvice
	case "объясни правило", "объясни правило банка", "какое правило применяется", "зачем эти документы", "почему нужен этот документ":
		return ruleAdvice
	case "когда будет решение", "когда будет решение по заявке", "когда банк примет решение", "когда ждать решение", "когда ждать решения", "когда будет ответ банка":
		return decisionDateAdvice
	case "зачем нужна выписка", "зачем вам выписка", "зачем банку выписка", "почему нужна выписка", "почему нужна банковская выписка", "зачем нужна банковская выписка", "что значит cash_flow", "объясни правило по выписке":
		return statementRuleAdvice
	case "проверь выписку", "проверь документ", "проверь документы", "проверь файл", "сравни выписки", "сравни две выписки":
		return fileAdvice
	default:
		if isWorkflowQuestion(q) {
			return workflowAdvice
		}
		if t := knowledge.searchTopic(q); t != "" {
			return t
		}
		if generalKnowledgeQuestion(q) {
			return knowledgeLookup
		}
		if !bankQuestion(q) && !mentionsTerm(q, []string{"эт", "его", "там", "так", "меня", "уточни"}) && len(strings.Fields(q)) > 2 {
			return outsideAdvice
		}
		return unrecognizedAdvice
	}
}

// Match complete clauses only. Extra conditions, amounts and periods typed in chat
// may change a question's meaning and must not be dropped by a substring match.
func adviceTopics(in SelectionRequest) []adviceTopic {
	if !AdvisorEnabled() {
		return nil
	}
	if in.Mode == modeRequirement && len(in.TargetIDs) == 1 {
		return []adviceTopic{ruleAdvice}
	}
	if in.Mode != modeQuestion {
		return nil
	}
	var topics []adviceTopic
	var previous adviceTopic
	statementMentioned := false
	text := strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(in.Question), "ё", "е")), " ")
	if q := strings.TrimSpace(cleanAdvice.Replace(text)); len(in.TargetIDs) == 0 && topicForClause(q) == reviewAdvice {
		return []adviceTopic{delayAdvice, workflowAdvice}
	}
	for _, part := range adviceClauses(text) {
		q := strings.TrimSpace(part)
		q = trimAdvicePoliteness(strings.TrimPrefix(q, "а "))
		if q == "" {
			continue
		}
		t := topicForFollowingClause(q, previous)
		previous = t
		if t == reviewAdvice || t == offerTermsAdvice {
			items := []adviceTopic{delayAdvice, workflowAdvice}
			if t == offerTermsAdvice {
				items = []adviceTopic{offerAmountAdvice, offerTermAdvice, offerRateAdvice}
			}
			for _, item := range items {
				if !slices.Contains(topics, item) {
					topics = append(topics, item)
				}
			}
			continue
		}
		if t == fileAdvice && strings.Contains(q, "выписк") {
			statementMentioned = true
		}
		if !slices.Contains(topics, t) {
			topics = append(topics, t)
		}
	}
	if idx := slices.Index(topics, ruleAdvice); idx >= 0 && statementMentioned && !slices.Contains(topics, statementRuleAdvice) {
		topics[idx] = statementRuleAdvice
	}
	if len(in.TargetIDs) > 0 {
		// A clarification button replays the original question with its selected requirement.
		if len(in.TargetIDs) == 1 && strings.HasPrefix(in.TargetIDs[0], "requirement:") {
			for _, t := range topics {
				if t == ruleAdvice || t == statementRuleAdvice {
					return topics
				}
			}
		}
		return nil
	}
	if len(topics) == 1 && (topics[0] == unrecognizedAdvice || topics[0] == workflowAdvice) {
		return nil
	}
	return topics
}

// A comma can introduce a subordinate clause or appear in currency and dates.
// Keep those qualifiers attached to their question. Split independent requests
// only after checking the entire sentence for conditions and exclusions.
func adviceClauses(text string) []string {
	var parts []string
	for _, sentence := range cabinetClauses(text) {
		sentence = strings.Trim(strings.TrimSpace(sentence), ".")
		// Keep an article's conditions and reported questions in one lookup.
		// Personal fields may still share their trailing offer reference.
		if generalKnowledgeQuestion(sentence) {
			parts = append(parts, sentence)
			continue
		}
		if conditionalRequest.MatchString(sentence) {
			parts = append(parts, sentence)
			continue
		}
		if negativeRequest.MatchString(sentence) {
			parts = append(parts, contrastBreak.Split(sentence, -1)...)
			continue
		}
		// Keep runs of coordinated fields within one sentence. A full stop
		// between digits belongs to a date or amount.
		runes := []rune(sentence)
		start := 0
		var clauses []string
		for i, ch := range runes {
			if ch != ',' && ch != '.' || i > 0 && i+1 < len(runes) && unicode.IsDigit(runes[i-1]) && unicode.IsDigit(runes[i+1]) {
				continue
			}
			clauses = append(clauses, clauseBreak.Split(string(runes[start:i]), -1)...)
			if ch == '.' {
				parts = append(parts, bindOfferFields(clauses)...)
				clauses = nil
			}
			start = i + 1
		}
		clauses = append(clauses, clauseBreak.Split(string(runes[start:]), -1)...)
		parts = append(parts, bindOfferFields(clauses)...)
	}
	return splitStatementAlternatives(parts)
}

// A receipt and a completed review are different statuses of the same file.
// Only split "or" when both sides can be resolved to those document statuses.
func splitStatementAlternatives(parts []string) []string {
	for i := 0; i < len(parts); i++ {
		left, right, ok := strings.Cut(parts[i], " или ")
		if !ok {
			continue
		}
		var previous adviceTopic
		if i > 0 {
			previous = caseFieldFor(trimAdvicePoliteness(parts[i-1]))
		}
		leftTopic := referencedCaseField(trimAdvicePoliteness(left), previous)
		if leftTopic != statementReceiptAdvice && leftTopic != statementReviewAdvice {
			continue
		}
		rightTopic := referencedCaseField(trimAdvicePoliteness(right), leftTopic)
		if rightTopic == statementReceiptAdvice || rightTopic == statementReviewAdvice {
			parts[i] = left
			parts = slices.Insert(parts, i+1, right)
			i++
		}
	}
	return parts
}

func bindOfferFields(clauses []string) []string {
	for i, clause := range clauses {
		q := trimAdvicePoliteness(strings.TrimSpace(clause))
		words, ok := readFieldWords(q)
		explicitOffer := ok && words.has(offerWord) && offerFieldWords(words) != ""
		if !explicitOffer && offerFieldFor(q, true) == "" {
			continue
		}
		for j := i - 1; j >= 0 && offerFieldFor(clauses[j], false) != ""; j-- {
			clauses[j] = strings.TrimSpace(clauses[j]) + " предложения"
		}
	}
	return clauses
}

// A subordinate condition on a known fact may change the correct answer.
func qualifiedIntent(q string) bool {
	i := conditionalRequest.FindStringIndex(q)
	if i == nil {
		return false
	}
	head := strings.TrimSpace(strings.Trim(q[:i[0]], ","))
	tail := strings.TrimSpace(q[i[1]:])
	if after := strings.LastIndex(tail, ","); head == "" && after >= 0 {
		head = strings.TrimSpace(tail[after+1:])
	}
	if head == "" {
		return false
	}
	for _, clause := range adviceClauses(head) {
		switch topicForClause(strings.TrimSpace(clause)) {
		case statusAdvice, delayAdvice, coverageAdvice, offerAmountAdvice, offerTermAdvice, offerRateAdvice, offerExpiryAdvice, earlyRepaymentFeeAdvice, offerPaymentAdvice, offerTermsAdvice, documentsAdvice, workflowAdvice, ruleAdvice, statementRuleAdvice, fileAdvice:
			return true
		}
	}
	return false
}

func bankQuestion(q string) bool {
	if sourceMentions(q) > 0 || assessmentFactorQuestion(q) {
		return true
	}
	// Topic terms are prefixes of tokens. A substring inside a different word
	// (for example, «ставк» in «доставка») is no evidence of a banking intent.
	words := articleWords(q)
	hasTerm := func(terms []string) bool {
		return slices.ContainsFunc(terms, func(term string) bool {
			return matchesArticleTerm(words, articleWords(term))
		})
	}
	for _, terms := range questionPolicy.Topics {
		if hasTerm(terms) {
			return true
		}
	}
	return hasTerm([]string{"банк", "кредит", "заявк", "обращени", "ипотек", "заем", "займ", "договор", "долг", "взнос", "счет", "карточк", "доход", "выручк", "налог", "поручител", "залог", "погаш", "задолжен", "комисси", "тариф", "выдач", "выборк", "финансирован", "личный кабинет"})
}

func clarificationReply(t adviceTopic) string {
	switch t {
	case knowledgeLookup:
		return "Пока не могу дать точный ответ на этот вопрос."
	case qualifiedAdvice:
		return "Уточните, пожалуйста, о каком документе, периоде или условии текущей заявки вы спрашиваете."
	case amountClarification:
		return "Вы спрашиваете о запрошенной сумме, сумме предложения банка или стоимости закупки?"
	case offerTermClarification:
		return "Вы имеете в виду срок кредита или дату, до которой можно принять предложение банка?"
	case offerFeeClarification:
		return "Вы спрашиваете о комиссии за досрочное погашение или за другую услугу?"
	case periodClarification:
		return "Для какого документа или расчёта нужно уточнить период?"
	default:
		return ""
	}
}

func adviceNeedsOffer(topics []adviceTopic) bool {
	return slices.ContainsFunc(topics, func(t adviceTopic) bool {
		switch t {
		case offerAmountAdvice, offerTermAdvice, offerRateAdvice, offerExpiryAdvice, earlyRepaymentFeeAdvice, offerPaymentAdvice, coverageAdvice, workflowAdvice:
			return true
		}
		return false
	})
}

// Two complete, independent sentences may ask for status and an unavailable
// disclosure. A condition, reference or quoted passage keeps the request whole.
func independentStatusQuestion(q string) adviceTopic {
	key := questionKey(q)
	for _, s := range []string{"«", "»", "\"", "если", "только", "при условии", "кроме", "тогда", "иначе", "после этого"} {
		if strings.Contains(key, s) {
			return ""
		}
	}
	parts := strings.FieldsFunc(key, func(r rune) bool { return r == '?' || r == ';' })
	if len(parts) != 2 {
		return ""
	}
	var allowed adviceTopic
	denied := false
	for _, part := range parts {
		t := topicForClause(trimAdvicePoliteness(strings.TrimSpace(part)))
		if t == statusAdvice || t == delayAdvice {
			allowed = t
			continue
		}
		decision, _ := classifyHelpQuestion(part)
		if decision != decisionDeny {
			return ""
		}
		denied = true
	}
	if !denied {
		return ""
	}
	return allowed
}
