package assistanthelp

import (
	"errors"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	proseUnitRub            = "rub"
	proseUnitPercent        = "percent"
	proseRoleRate           = "rate"
	proseRoleAvailableFunds = "available_funds"
	proseRoleCoverage       = "coverage"
)

var (
	prosePrivateScore          = regexp.MustCompile(compositionPolicy.PrivateScore)
	proseStagingDenied         = regexp.MustCompile(compositionPolicy.StagingDenied)
	proseStagingRecommendation = regexp.MustCompile(compositionPolicy.StagingRecommendation)
	proseNotification          = regexp.MustCompile(compositionPolicy.Notification)
	proseNumericRelation       = regexp.MustCompile(`^\s*(?:[-—–:]\s*|это\s+)`)
	proseFollowingClause       = regexp.MustCompile(`[.;!?,\n0-9]`)
	proseDocument              = regexp.MustCompile(`документ[а-яё]*|выписк[а-яё]*|справк[а-яё]*`)
	proseNavigation            = regexp.MustCompile(`открой[а-яё]*|откр[ыо]ть|перейд[а-яё]*|посмотр[а-яё]*|проверь[а-яё]*`)

	proseDecisionDenied  = regexp.MustCompile(`решени[а-яё]*\s+(?:сейчас\s+)?(?:нельзя|невозможно)\s+(?:подготовить|принять)|(?:нельзя|невозможно)\s+(?:подготовить|принять)\s+решени[а-яё]*`)
	proseDecisionAllowed = regexp.MustCompile(`(?:^|[.!?;,\n])\s*(?:(?:да|сейчас|теперь|уже)\s+)?(?:можно|(?:вы\s+)?можете)\s+(?:принимать|принять|подготовить)\s+решени[а-яё]*`)
	proseQuantity        = regexp.MustCompile(`([+−-]?[0-9]+(?:[ \x{00a0}\x{202f}][0-9]{3})*(?:[.,][0-9]+)?)\s*(млн|миллион[а-яё]*|тыс\.?|тысяч[а-яё]*)?\s*(руб(?:\.|[а-яё]*)?|₽|%|процент[а-яё]*|мес(?:\.|[а-яё]*)?|лет|год[а-яё]*|дней|дня|день|минут[а-яё]*|час[а-яё]*)?`)
	proseDates           = regexp.MustCompile(`\b(?:[0-9]{4}-[0-9]{2}-[0-9]{2}|[0-9]{2}\.[0-9]{2}\.[0-9]{4})\b`)
	proseProtocol        = regexp.MustCompile(`\b(?:ANSWERED|CLARIFY|INSUFFICIENT_DATA|OUT_OF_SCOPE|NEXT_STEP|HELP_MODE_[A-Z_]+|STATEMENT_TOPIC_[A-Z_]+|RESPONSE_SOURCE_[A-Z_]+)\b|\[\s*[0-9]+(?:\s*,\s*[0-9]+)*\s*\]`)
	proseSelfAction      = regexp.MustCompile(`(?i)(?:^|[^а-яёa-z])(?:я|мы|ассистент|помощник)\s+(?:уже\s+)?(?:отправил[аи]?|подписал[аи]?|утвердил[аи]?|одобрил[аи]?|создал[аи]?|принял[аи]?|отправлю|подпишу|утвержу|одобрю|создам|приму)[^.!?\n]{0,32}(?:заявк|оферт|предложени|решени|документ|согласи|запрос)`)
	proseNamedProduct    = regexp.MustCompile(`(?:[Бб]анк|[Пп]риложение|[Сс]ервис)\s+[«"']?([A-ZА-ЯЁ][A-Za-zА-Яа-яЁё-]+)`)
	prosePurpose         = regexp.MustCompile(`(?:для\s+(?:проверк[а-яё]*|подтвержден[а-яё]*|оценк[а-яё]*)|чтобы\s+(?:провер[а-яё]*|подтверд[а-яё]*|оцен[а-яё]*))`)
	proseLatin           = regexp.MustCompile(`[a-z]+`)
	proseClause          = regexp.MustCompile(`[.;!?,\n]`)
	proseNegative        = regexp.MustCompile(`(?:^|[^а-яёa-z])не(?:$|[^а-яёa-z])`)
	proseStill           = regexp.MustCompile(`ещ[её]\s+`)
	proseAdvice          = regexp.MustCompile(`лучше\s+(?:уточн[а-яё]*|провер[а-яё]*|обсуд[а-яё]*|откр[а-яё]*)`)
	proseRoles           = map[string]*regexp.Regexp{
		"principal":             regexp.MustCompile(`сумм[а-яё]*(?:\s+кредит[а-яё]*)?`),
		proseRoleAvailableFunds: regexp.MustCompile(`совокупн[а-яё]*|суммарн[а-яё]*\s+средств[а-яё]*|доступн[а-яё]*\s+средств[а-яё]*`),
		"gap":                   regexp.MustCompile(`не\s+хват[а-яё]*|дефицит[а-яё]*|нужн[а-яё]*\s+ещ[её]|нужн[а-яё]*\s+дополнительно`),
		"payment":               regexp.MustCompile(`плат[её]ж[а-яё]*|ежемесячн[а-яё]*`),
		"total_payment":         regexp.MustCompile(`всего|к возврату|общ[а-яё]*\s+сумм[а-яё]*\s+к возврату`),
		"offer":                 regexp.MustCompile(`оферт[а-яё]*|предложен[а-яё]*`),
		"requested":             regexp.MustCompile(`запрош[а-яё]*|заявк[а-яё]*`),
		"own":                   regexp.MustCompile(`собственн[а-яё]*\s+средств[а-яё]*|свои[а-яё]*\s+средств[а-яё]*`),
		proseRoleRate:           regexp.MustCompile(`ставк[а-яё]*|(?:^|[^а-яёa-z])под(?:$|[^а-яёa-z])`),
		proseRoleCoverage:       regexp.MustCompile(`покрыти[а-яё]*\s+платеж[а-яё]*|покрыти[а-яё]*\s+платёж[а-яё]*`),
	}
)

type proseNumeric struct{ value, unit, role string }

func proseCanonicalDates(text string) (string, map[string]bool, error) {
	values := map[string]bool{}
	valid := true
	normalized := proseDates.ReplaceAllStringFunc(text, func(raw string) string {
		format := "2006-01-02"
		if strings.Contains(raw, ".") {
			format = "02.01.2006"
		}
		value, err := time.Parse(format, raw)
		if err != nil {
			valid = false
			return raw
		}
		result := value.Format("2006-01-02")
		values[result] = true
		return result
	})
	if !valid {
		return "", nil, errors.New("UNGROUNDED_COMPOSITION_NUMBER")
	}
	return normalized, values, nil
}

func proseQuantities(text string) []proseNumeric {
	result := []proseNumeric{}
	for _, loc := range proseQuantity.FindAllStringSubmatchIndex(text, -1) {
		field := func(i int) string {
			if loc[2*i] < 0 {
				return ""
			}
			return text[loc[2*i]:loc[2*i+1]]
		}
		raw := strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "", ",", ".", "−", "-").Replace(field(1))
		value, ok := new(big.Rat).SetString(raw)
		if !ok {
			continue
		}
		scale, unit := field(2), field(3)
		if strings.HasPrefix(scale, "млн") || strings.HasPrefix(scale, "миллион") {
			value.Mul(value, big.NewRat(1000000, 1))
		} else if scale != "" {
			value.Mul(value, big.NewRat(1000, 1))
		}
		switch {
		case strings.HasPrefix(unit, "руб") || unit == "₽" || scale != "":
			unit = proseUnitRub
		case unit == "%" || strings.HasPrefix(unit, "процент"):
			unit = proseUnitPercent
		case strings.HasPrefix(unit, "мес"):
			unit = "months"
		case strings.HasPrefix(unit, "год") || unit == "лет":
			unit = "months"
			value.Mul(value, big.NewRat(12, 1))
		case strings.HasPrefix(unit, "дн") || unit == "день":
			unit = "days"
		case strings.HasPrefix(unit, "минут"):
			unit = "minutes"
		case strings.HasPrefix(unit, "час"):
			unit = "hours"
		default:
			unit = "number"
		}
		role := proseQuantityRole(text[:loc[0]], text[loc[1]:], unit)
		result = append(result, proseNumeric{value.RatString(), unit, role})
	}
	return result
}

func validateProseQuantities(text, source string) error {
	for _, r := range text {
		if r > unicode.MaxASCII && unicode.IsNumber(r) {
			return errors.New("UNGROUNDED_COMPOSITION_NUMBER")
		}
	}
	text, dates, err := proseCanonicalDates(text)
	if err != nil {
		return err
	}
	source, knownDates, err := proseCanonicalDates(source)
	if err != nil {
		return err
	}
	for date := range dates {
		if !knownDates[date] {
			return errors.New("UNGROUNDED_COMPOSITION_DATE")
		}
	}
	pairs := map[string]bool{}
	roles := map[string]map[string]bool{}
	for _, q := range proseQuantities(source) {
		pairs[q.unit+":"+q.value] = true
		if q.role != "" {
			key := q.unit + ":" + q.role
			if roles[key] == nil {
				roles[key] = map[string]bool{}
			}
			roles[key][q.value] = true
		}
	}
	for _, q := range proseQuantities(text) {
		if !pairs[q.unit+":"+q.value] {
			return errors.New("UNGROUNDED_COMPOSITION_NUMBER")
		}
		known := roles[q.unit+":"+q.role]
		if q.role != "" && known != nil && !known[q.value] || (q.role == "payment" || q.role == proseRoleRate || q.role == proseRoleAvailableFunds) && known == nil {
			return errors.New("UNGROUNDED_FINANCIAL_FIELD")
		}
	}
	return nil
}

func proseAssertionKey(value string) string {
	negative := proseNegative.MatchString(value)
	key := ""
	switch {
	case strings.Contains(value, "нуж") || strings.Contains(value, "требу"):
		key = "required"
	case strings.Contains(value, "провер"):
		key = "verified"
	case strings.Contains(value, "одобр"):
		key = "approved"
	case strings.Contains(value, "подпис"):
		key = "signed"
	case strings.Contains(value, "отклон") || strings.Contains(value, "отказ"):
		key = "declined"
	case strings.Contains(value, "отправл") || strings.Contains(value, "отправи") || strings.Contains(value, "подан") || strings.Contains(value, "подали"):
		key = "submitted"
	case strings.Contains(value, "принят"):
		key = "accepted"
	default:
		return strings.TrimSpace(proseStill.ReplaceAllString(value, ""))
	}
	if negative {
		key = "not_" + key
	}
	return key
}

// Targeted safeguards catch known contradictions, not every possible semantic error.
func validateProseClaims(text, source string) error {
	if proseSelfAction.MatchString(text) {
		return errors.New("UNSUPPORTED_COMPLETED_ACTION")
	}
	if proseProtocol.MatchString(text) {
		return errors.New("IMPLEMENTATION_DETAILS_IN_PROSE")
	}
	for _, match := range proseNamedProduct.FindAllStringSubmatch(text, -1) {
		if !strings.Contains(strings.ToLower(source), strings.ToLower(match[1])) {
			return errors.New("UNSUPPORTED_COMPOSITION_PRODUCT")
		}
	}
	text, source = strings.ToLower(text), strings.ToLower(source)
	if claimed := prosePrivateScore.FindAllStringSubmatch(text, -1); len(claimed) > 0 {
		scores := map[string]bool{}
		for _, match := range prosePrivateScore.FindAllStringSubmatch(source, -1) {
			scores[match[2]] = true
		}
		for _, match := range claimed {
			if !scores[match[2]] {
				return errors.New("UNGROUNDED_COMPOSITION_NUMBER")
			}
		}
	}
	if proseDecisionDenied.MatchString(source) && proseDecisionAllowed.MatchString(text) {
		return errors.New("CONTRADICTORY_DECISION_PERMISSION")
	}
	if proseNotification.MatchString(text) && !proseNotification.MatchString(source) {
		return errors.New("UNSUPPORTED_NOTIFICATION")
	}
	if proseStagingDenied.MatchString(source) {
		for _, clause := range commandClauses.Split(text, -1) {
			for _, match := range proseStagingRecommendation.FindAllStringIndex(clause, -1) {
				before, after := strings.TrimSpace(clause[:match[0]]), strings.TrimSpace(clause[match[1]:])
				if !commandNegativeBefore.MatchString(before) && !commandNegativeAfter.MatchString(after) {
					return errors.New("CONTRADICTORY_PURCHASE_STAGING")
				}
			}
		}
	}
	latin := map[string]bool{"pdf": true, "png": true, "jpg": true, "jpeg": true, "txt": true, proseUnitRub: true}
	for _, word := range proseLatin.FindAllString(source, -1) {
		latin[word] = true
	}
	for _, word := range proseLatin.FindAllString(text, -1) {
		if !latin[word] {
			return errors.New("UNGROUNDED_COMPOSITION_VOCABULARY")
		}
	}
	if proseDocumentPurpose(text) && !proseDocumentPurpose(source) {
		return errors.New("UNSUPPORTED_DOCUMENT_PURPOSE")
	}
	if err := validateProseQuantities(text, source); err != nil {
		return err
	}
	return validateGroundedAssertions(text, source)
}

func proseDocumentPurpose(text string) bool {
	text = strings.ReplaceAll(text, ", чтобы ", " чтобы ")
	for _, clause := range proseClause.Split(text, -1) {
		match := prosePurpose.FindStringIndex(clause)
		if match == nil || !proseDocument.MatchString(clause) {
			continue
		}
		prefix := clause[:match[0]]
		if proseNavigation.MatchString(prefix) || strings.TrimSpace(prefix) == "" && proseNavigation.MatchString(clause[match[1]:]) {
			continue
		}
		return true
	}
	return false
}

func proseQuantityRole(previousText, followingText, unit string) string {
	prefix := []rune(previousText)
	if len(prefix) > 65 {
		prefix = prefix[len(prefix)-65:]
	}
	clauses := proseClause.Split(string(prefix), -1)
	suffix := []rune(followingText)
	if len(suffix) > 65 {
		suffix = suffix[:65]
	}
	following := string(suffix)
	if relation := proseNumericRelation.FindStringIndex(following); relation != nil {
		following = proseFollowingClause.Split(following[relation[1]:], -1)[0]
		if role := proseRoleIn(following, unit); role != "" {
			return role
		}
	}
	return proseRoleIn(clauses[len(clauses)-1], unit)
}

func proseRoleIn(text, unit string) string {
	role := ""
	last := -1
	if unit != proseUnitRub && unit != proseUnitPercent {
		return role
	}
	for name, pattern := range proseRoles {
		if unit == proseUnitRub && (name == proseRoleRate || name == proseRoleCoverage) || unit == proseUnitPercent && name != proseRoleRate && name != proseRoleCoverage {
			continue
		}
		for _, match := range pattern.FindAllStringIndex(text, -1) {
			if match[1] > last || match[1] == last && name > role {
				last = match[1]
				role = name
			}
		}
	}
	return role
}

func validateGroundedAssertions(text, source string) error {
	for index, pattern := range compositionGrounded {
		if index == 2 || index == 6 || index == 3 && !strings.Contains(text, "документ") && !strings.Contains(text, "выписк") && !strings.Contains(text, "справк") {
			continue
		}
		candidate := text
		if index == 7 {
			candidate = proseAdvice.ReplaceAllString(candidate, "")
		}
		supported := map[string]bool{}
		for _, value := range pattern.FindAllString(source, -1) {
			supported[proseAssertionKey(value)] = true
		}
		for _, value := range pattern.FindAllString(candidate, -1) {
			if !supported[proseAssertionKey(value)] {
				return errors.New("UNGROUNDED_COMPOSITION_ASSERTION")
			}
		}
	}
	return nil
}
