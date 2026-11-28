package assistanthelp

import (
	"regexp"
	"strings"
)

// The word order in a field question is free. Read the quantity, object and
// action independently, but require every word to belong to the resulting
// interpretation. An unknown qualifier must not turn into a personal figure.
type fieldWords uint64

const (
	askAmount fieldWords = 1 << iota
	moneyWord
	amountWord
	rateWord
	monthWord
	termWord
	dateWord
	periodWord
	feeWord
	earlyWord
	repayWord
	debitWord
	offerWord
	loanWord
	bankWord
	caseWord
	personalWord
	coveringWord
	referenceWord
	offeredWord
	durationWord
	validityWord
	untilWord
	acceptWord
	possibleWord
	knownWord
	statementWord
	documentReference
	accountWord
	operationsWord
	needWord
	receiptWord
	reviewWord
	haveWord
	borrowerWord
	debtWord
	conditionWord
	attachmentWord
	statusModifier
)

// Word families encode inflection rather than whole questions. Unknown
// objects, user-supplied numbers, exclusions and hypothetical clauses do not
// belong to this vocabulary and stay available to other routes.
var fieldVocabulary = []struct {
	kind fieldWords
	word *regexp.Regexp
}{
	{0, questionForms(`в|во|по|на|под|к|для|у|из|с|о|от|при|ли|уже|еще|сейчас|конкретно|именно|лично|пожалуйста|теперь|это|таков[аы]?|как(?:ов[аы]?|ой|ая|ую|ое|ие|ого|их)|чему|чем|рав(?:ен|на|но|ны)|состав(?:ит|ляет)|будет|назов(?:и|ите)|покаж(?:и|ите)|подскаж(?:и|ите)|скаж(?:и|ите)|успел[аи]?|готов[аы]?|банковск(?:ая|ую|ому|ого|ое|ий)|расчетному|крайн(?:яя|ий)|последн(?:яя|ий)|текущ(?:ее|его|ей)|фактическ(?:ая|ий)`)},
	{coveringWord, questionForms(`за`)},
	{askAmount, questionForms(`сколько`)},
	{moneyWord, questionForms(`денег|деньги|руб(?:лей|лях|ля|ли|ль)|средств`)},
	{amountWord, questionForms(`сумм[аыуе]|размер[ае]?`)},
	{rateWord, questionForms(`ставк(?:[аеуи]|ой)|процент(?:ов|а|ы|ная|ной|ную|ам)?|годов(?:ых|ая|ую|ой)`)},
	{monthWord, questionForms(`месяц(?:ев|а|ы)|лет`)},
	{termWord, questionForms(`срок(?:а|и|ом)?|продолжительность|длительность`)},
	{dateWord, questionForms(`когда|дат[ауы]|числ[ао]|момент[а]?|день|дня|время|времени|пор`)},
	{periodWord, questionForms(`период[ау]?`)},
	{feeWord, questionForms(`комисси[яию]|(?:до)?плат[ауы]|сбор[а]?`)},
	{earlyWord, questionForms(`досрочн(?:ое|ого|ом|ый|о)|пораньше`)},
	{repayWord, questionForms(`погашени[еяию]|погаси(?:ть|м|те|т)|погашу|погашать|возврат[ае]?|верн(?:уть|у|ем)|возвращать|выплачивать|выплачу|платить|закры(?:ть|ваю|л[аи]?)|закрою`)},
	{debitWord, questionForms(`спиш(?:ут|ет)|удерж(?:ат|ит)|списание|заплатить|допла(?:чивать|тить|чу)|доплачива(?:ть|ю)|возьм(?:ет|ут)|взимает(?:ся)?|берут`)},
	{offerWord, questionForms(`предложени[еяию]|оферт[аыуе]`)},
	{loanWord, questionForms(`кредит(?:а|у|ом|е|ования)?|заем|займ[ауе]?|финансировани[еяю]`)},
	{bankWord, questionForms(`банк[ауе]?|банком`)},
	{caseWord, questionForms(`заявк[аеуи]|карточк[аеуи]`)},
	{personalWord, questionForms(`мой|мо[еяю]|моей|моем|моему|моего|наш[иеау]?|нашей|нашего|нашему|этой|этого|этом|этот|эту|вам|вас|вы|я|мы|мне|меня|нам|нас`)},
	{referenceWord, questionForms(`нем|нему|ней|ее|его|она|оно|он|него`)},
	{offeredWord, questionForms(`одобр(?:ил[аи]?|ено|ен[ао]?)|предлож(?:ил[аи]?|ено|ен[ао]?|ить)|предлага(?:ет|ют)(?:ся)?|дать|да(?:ет|ют)|выдать|выда(?:ет|ют)|выдал[аи]?|выдан[ао]?`)},
	{durationWord, questionForms(`растянется|рассчитан[ао]?|продлит(?:ся|ься)|длит(?:ся|ься)|предоставлен[ао]?|выдается`)},
	{validityWord, questionForms(`действ(?:ует|ия|ительн[ао]|ителен)|силе|истеч[её]т|истечени[яе]|истекает|заканчивается|окончания|актуальн[ао]`)},
	{untilWord, questionForms(`до`)},
	{acceptWord, questionForms(`принять|принятия|ответить|ответа|акцепта|согласиться|подтвердить`)},
	{possibleWord, questionForms(`могу|можем|можно|вправе|успеть`)},
	{knownWord, questionForms(`извест(?:ен|н[аоы])|указан[ао]?|предусмотрен[ао]?|установлен[ао]?`)},
	{statementWord, questionForms(`выписк[ауие]`)},
	{documentReference, questionForms(`файл[ауе]?|документ[ауе]?|вложени[еяию]`)},
	{accountWord, questionForms(`счет[уае]?`)},
	{operationsWord, questionForms(`операци[ияй]|оборот[ыа]?`)},
	{needWord, questionForms(`нуж(?:ен|н[аыо])|необходим[аыо]?|требу(?:ется|ются|ет)|запрашива(?:ет|ют)|запросил[аи]?|прос(?:ит|ят)|предоставить|прислать|приложить`)},
	{receiptWord, questionForms(`получ(?:ил[аи]?|ен[аоы]?)|приложен[аоы]?|загружен[аоы]?|прикреплен[аоы]?|дошла|пришла|поступила|видит(?:е)?|видна`)},
	{reviewWord, questionForms(`провери(?:л[аи]?|ть)|проверена|проверк[ауи]|посмотрел[аи]?|завершил[аи]?|прошла`)},
	{haveWord, questionForms(`есть`)},
	{borrowerWord, questionForms(`буду|будем|придется|захочу|захотим|решу|решим|потом|дополнительн[а-я]*`)},
	{debtWord, questionForms(`долг[ауы]?`)},
	{conditionWord, questionForms(`если`)},
	{attachmentWord, questionForms(`лежит|находится`)},
	{statusModifier, questionForms(`пока|просто|только`)},
}

func (words fieldWords) has(any fieldWords) bool { return words&any != 0 }

func (words fieldWords) only(allowed fieldWords) bool {
	return words&^(allowed|bankWord|caseWord|personalWord|knownWord) == 0
}

// Preserve idiomatic time expressions as units. Spaces bound the replacement
// to entire words, so an unrelated condition or object still fails parsing.
var fieldPhrases = strings.NewReplacer(
	" сколько времени ", " продолжительность ", " как долго ", " продолжительность ",
	" раньше срока ", " досрочно ", " раньше графика ", " досрочно ",
	" раньше положенного срока ", " досрочно ", " раньше времени ", " досрочно ",
)

func readFieldWords(q string) (fieldWords, bool) {
	q = fieldPhrases.Replace(" " + q + " ")
	var words fieldWords
	for token := range strings.FieldsSeq(q) {
		matched := false
		for _, entry := range fieldVocabulary {
			if entry.word.MatchString(token) {
				words |= entry.kind
				matched = true
				break
			}
		}
		if !matched {
			return 0, false
		}
	}
	return words, true
}

func offerFieldWords(w fieldWords) adviceTopic {
	const subject = offerWord | loanWord | offeredWord
	switch {
	case w.has(feeWord|debitWord) && w.has(earlyWord) && w.has(repayWord) &&
		w.has(knownWord|askAmount|amountWord|debitWord|offerWord|personalWord|debtWord) && w.only(subject|debtWord|earlyWord|repayWord|feeWord|debitWord|askAmount|amountWord|moneyWord|haveWord|needWord|coveringWord|borrowerWord|conditionWord):
		return earlyRepaymentFeeAdvice
	case w.has(repayWord) && w.has(termWord|monthWord) && w.has(offerWord|loanWord|debtWord) &&
		!w.has(bankWord) && w.only(subject|debtWord|repayWord|termWord|monthWord|durationWord|borrowerWord|moneyWord|askAmount):
		return offerTermAdvice
	case w.has(offerWord) && w.has(validityWord|acceptWord) && w.only(offerWord|termWord|dateWord|untilWord|validityWord|acceptWord|possibleWord|needWord):
		return offerExpiryAdvice
	case w.has(rateWord) && (w.only(subject|rateWord|askAmount|amountWord) ||
		w.has(offeredWord) && w.only(subject|rateWord|moneyWord)):
		return offerRateAdvice
	case w.has(termWord|monthWord) && (w.has(subject|monthWord) || w.has(durationWord)) &&
		w.only(subject|monthWord|termWord|durationWord|askAmount|periodWord):
		return offerTermAdvice
	case w.has(offerWord|offeredWord) && w.has(amountWord|moneyWord|askAmount) &&
		w.only(subject|amountWord|moneyWord|askAmount):
		return offerAmountAdvice
	}
	return ""
}

func statementFieldWords(q string, w fieldWords, previous adviceTopic) adviceTopic {
	referenced := previous == statementReceiptAdvice || previous == statementReviewAdvice || previous == statementPeriodAdvice
	explicit := w.has(statementWord) || w.has(accountWord) && w.has(operationsWord)
	if !referenced && (!explicit || w.has(referenceWord|documentReference)) {
		return ""
	}
	w &^= referenceWord | documentReference
	// In a receipt question "до банка" names the recipient, not a deadline.
	destination := " " + q + " "
	if w.has(receiptWord) && (strings.Contains(destination, " до банка ") || strings.Contains(destination, " до вас ")) {
		w &^= untilWord
	}
	const subject = statementWord | accountWord | operationsWord
	switch {
	case (w.has(periodWord) || w.has(dateWord) && w.has(coveringWord)) && (w.has(needWord) || referenced) && w.only(subject|periodWord|dateWord|needWord|coveringWord):
		return statementPeriodAdvice
	case w.has(reviewWord) && w.only(subject|reviewWord|needWord|statusModifier):
		return statementReviewAdvice
	case (w.has(receiptWord) || w.has(attachmentWord) && w.has(caseWord) || strings.HasSuffix(q, "у вас")) && w.only(subject|receiptWord|attachmentWord|haveWord|statusModifier):
		return statementReceiptAdvice
	}
	return ""
}

func caseFieldFor(q string) adviceTopic { return referencedCaseField(q, "") }

func referencedCaseField(q string, previous adviceTopic) adviceTopic {
	if topic := offerFieldFor(q, true); topic != "" {
		return topic
	}
	w, ok := readFieldWords(q)
	if !ok {
		return ""
	}
	if topic := statementFieldWords(q, w, previous); topic != "" {
		return topic
	}
	switch previous {
	case offerAmountAdvice, offerTermAdvice, offerRateAdvice, offerExpiryAdvice, offerPaymentAdvice, offerTermsAdvice, earlyRepaymentFeeAdvice:
		// A coordinated clause can omit the offer entirely ("до какой даты
		// можно принять?") or refer back to it ("какая в нём ставка?").
		if w.has(referenceWord | acceptWord | validityWord | termWord | monthWord | amountWord | moneyWord | rateWord) {
			w = w&^referenceWord | offerWord
		}
	default:
		if w.has(referenceWord) {
			return ""
		}
	}
	return offerFieldWords(w)
}

func topicForFollowingClause(q string, previous adviceTopic) adviceTopic {
	if previous != "" && ambiguousOfferField(q) == "" {
		if topic := referencedCaseField(q, previous); topic != "" {
			return topic
		}
	}
	return topicForClause(q)
}
