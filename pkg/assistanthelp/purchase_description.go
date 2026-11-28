package assistanthelp

import (
	"context"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

const (
	purchaseInstallment = "INSTALLMENT"
	purchaseOther       = "OTHER"
	purchaseTotal       = "TOTAL"
	purchaseLater       = "LATER"
	purchaseNow         = "NOW"
	purchaseItem        = "ITEM"
	purchaseUnknown     = "UNKNOWN"
)

type purchaseRef struct {
	kopecks int64
	role    string
	item    string
}

type purchaseFacts struct {
	refs                                          []purchaseRef
	additive, allNow, stagesUncertain, incomplete bool
}

var (
	rubles           = regexp.MustCompile(`(?i)([-+−]?)([0-9]{1,3}(?: [0-9]{3})+(?:[.,][0-9]+)?|[0-9]+(?:[.,][0-9]+)?)\s*(?:(млрд\.?|миллиард[а-яё]*|млн\.?|миллион[а-яё]*|тыс\.?|тысяч[а-яё]*)(?:\s*(?:₽|rub|руб(?:лей|ля|ль|лями|лях|лю)?))?|₽|rub|руб(?:лей|ля|ль|лями|лях|лю)?)`)
	sourceMarker     = regexp.MustCompile("\x01([0-9]+)\x02")
	clauses          = regexp.MustCompile(`[.!?;\n]+|,\s+|\s+(?:а|но)\s+|\s+из них\s+`)
	remainingNumbers = regexp.MustCompile(`[0-9]`)
	stageNumber      = regexp.MustCompile(`(?:1|2)(?:-?(?:й|ый|ой|м))?\s+этап`)
	addition         = regexp.MustCompile(`\s+и\s+`)
	foreign          = purchaseWords(`usd|eur|gbp|cny|kzt|byn|uah|aed|chf|inr|доллар[а-яё]*|евро|юан[а-яё]*|тенге|грив[а-яё]*|дирхам[а-яё]*|рупи[а-яё]*`)
	uncertain        = purchaseWords(`или|примерно|около|ориентировочно|вместо|не (?:менее|более)|в диапазоне|в том числе|включая|входит|без ндс|с ндс`)
	rangePrefix      = regexp.MustCompile(`(?:^|\s)(?:не|от|до|порядка)\s*$|[0-9]\s*[-–—−]\s*$`)
	budgetRole       = purchaseWords(`всего|итого|суммарно|общ[а-яё]* (?:сумм|бюджет|стоимост)[а-яё]*|вс[яю] закупк[а-яё]*|все расходы|бюджет закупк[а-яё]*|полн[а-яё]* стоимост[а-яё]*`)
	costRole         = purchaseWords(`закуп[а-яё]*|смет[а-яё]*|оборудован[а-яё]*|станок|станк[а-яё]*|сто(?:ит|ят)|стоимост[а-яё]*|цен[ауы]|приобр[а-яё]*|куп[а-яё]*|расход[а-яё]*|обойд[а-яё]*|товар[а-яё]*`)
	purchaseSubject  = purchaseWords(`закуп[а-яё]*|смет[а-яё]*|оборудован[а-яё]*|станок|станк[а-яё]*|купить|купим|приобр[а-яё]*|расход[а-яё]*|товар[а-яё]*|упаковочн[а-яё]* лини[а-яё]*|упаковк[а-яё]*|монтаж[а-яё]*|доставк[а-яё]*`)
	// Standalone amounts inherit purchase scope only from an explicit scope
	// elsewhere and an entire clause consisting of a scope label.
	standaloneLabel = regexp.MustCompile(`^(?:из них )?(?:всего|итого|суммарно|(?:сейчас|сразу)(?: нужно)?|(?:нужно|необходимо) (?:сейчас|сразу)|(?:перв[а-яё]*|втор[а-яё]*|[12](?:-(?:й|ой|ый|м))?) этап[а-яё]*|позже|потом)[: —-]*$`)
	otherRole       = purchaseWords(`банк[а-яё]*|кредит[а-яё]*|оферт[а-яё]*|плат[её]ж[а-яё]*|сво[ийхе][а-яё]* средств[а-яё]*|собственн[а-яё]* средств[а-яё]*|остат[а-яё]* на сч[её]т[а-яё]*|долг[а-яё]*|лимит[а-яё]*|доход[а-яё]*|выручк[а-яё]*|прибыл[а-яё]*|оборот[а-яё]*|зарплат[а-яё]*|баланс[а-яё]*|залог[а-яё]*|субсиди[а-яё]*|продаж[а-яё]*|накоплен[а-яё]*|на сч[её]те`)
	installmentRole = purchaseWords(`аванс[а-яё]*|предоплат[а-яё]*|задат[а-яё]*|рассроч[а-яё]*|взнос[а-яё]*`)
	nowRole         = purchaseWords(`сейчас|сразу|срочно|(?:перв[а-яё]*|1(?:-?(?:й|ый|м))?) этап[а-яё]*|в начале`)
	laterRole       = purchaseWords(`позже|потом|(?:втор[а-яё]*|2(?:-?(?:й|ой|м))?) этап[а-яё]*|отлож[а-яё]*|не (?:(?:нуж[а-яё]*|требу[а-яё]*|обязательно) )?(?:сейчас|сразу)|подождать|после запуска`)
	allAtOnce       = purchaseWords(`вс[яю] закупк[а-яё]* (?:нужн[ао] )?сразу|вс[её] сразу|закупк[а-яё]* неделим[а-яё]*`)
	notAllAtOnce    = purchaseWords(`не (?:(?:нуж[а-яё]*|обязательно) )?(?:вс[её]|вся закупка) сразу`)
	unknownStages   = purchaseWords(`пока не реш[а-яё]*|ещ[её] не зна[а-яё]*|неизвестно|(?:можно|нуж[а-яё]*|обязательн[а-яё]*) ли`)
	missingCost     = regexp.MustCompile(`(?:цен[а-яё]*|стоимост[а-яё]*) (?:ещ[её] )?(?:уточня[а-яё]*|неизвестн[а-яё]*|не зна[а-яё]*)|(?:доставк[а-яё]*|монтаж[а-яё]*|упаковк[а-яё]*)[^.;,]{0,20}(?:отдельно|нужн[а-яё]*|понадоб[а-яё]*)|(?:потом|позже|ещ[её]|дополнительно) (?:потребу[а-яё]+|понадоб[а-яё]+|куп[а-яё]+)`)
	// The model may confirm only a named purchase item. Text carrying payment,
	// stage or ownership qualifications never becomes a classifier candidate.
	itemNoun = regexp.MustCompile(`^\s*(короб|короба|коробы|коробки|ящики|тара|упаковка|упаковку|детали|комплектующие|сырье|сырьё|материал|материалы|доставка|доставку|монтаж|монтажные работы)(?:\s+за)?\s*[:—-]?\s*$`)
)

// RE2 word boundaries are ASCII-only; purchase labels require Cyrillic boundaries.
func purchaseWords(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^\pL\pN_])(?:` + pattern + `)(?:$|[^\pL\pN_])`)
}

func rubKopecks(number, scale string) int64 {
	number = strings.ReplaceAll(strings.ReplaceAll(number, " ", ""), ",", ".")
	n, ok := new(big.Rat).SetString(number)
	if !ok {
		return 0
	}
	multiplier := int64(100)
	switch {
	case strings.HasPrefix(scale, "тыс"):
		multiplier *= 1000
	case strings.HasPrefix(scale, "млн"), strings.HasPrefix(scale, "миллион"):
		multiplier *= 1_000_000
	case strings.HasPrefix(scale, "млрд"), strings.HasPrefix(scale, "миллиард"):
		multiplier *= 1_000_000_000
	}
	n.Mul(n, big.NewRat(multiplier, 1))
	if !n.IsInt() || !n.Num().IsInt64() {
		return 0
	}
	amount := n.Num().Int64()
	if amount <= 0 || amount > creditcalc.MaxMoney {
		return 0
	}
	return amount
}

func boundMoney(text string) (string, []int64) {
	var masked strings.Builder
	var amounts []int64
	end := 0
	for _, m := range rubles.FindAllStringSubmatchIndex(text, -1) {
		prefix := text[end:m[0]]
		before, _ := utf8.DecodeLastRuneInString(prefix)
		after, _ := utf8.DecodeRuneInString(text[m[1]:])
		sign := text[m[2]:m[3]]
		if sign == "-" || sign == "−" || unicode.IsLetter(before) || unicode.IsDigit(before) || before == '.' || before == ',' || unicode.IsLetter(after) || unicode.IsDigit(after) || rangePrefix.MatchString(prefix) {
			return "", nil
		}
		scale := ""
		if m[6] >= 0 {
			scale = text[m[6]:m[7]]
		}
		amount := rubKopecks(text[m[4]:m[5]], scale)
		if amount == 0 {
			return "", nil
		}
		masked.WriteString(prefix)
		masked.WriteString("\x01" + strconv.Itoa(len(amounts)) + "\x02")
		amounts = append(amounts, amount)
		end = m[1]
	}
	masked.WriteString(text[end:])
	return masked.String(), amounts
}

func parsePurchase(text string) purchaseFacts {
	if utf8.RuneCountInString(text) > 600 || strings.ContainsAny(text, "\x01\x02$€¥£₴~±") {
		return purchaseFacts{}
	}
	text = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(text, "\u00a0", " "), "\u202f", " "))
	if foreign.MatchString(text) || !purchaseSubject.MatchString(text) {
		return purchaseFacts{}
	}
	masked, amounts := boundMoney(text)
	if len(amounts) == 0 {
		return purchaseFacts{}
	}
	unpriced := sourceMarker.ReplaceAllString(masked, "")
	if remainingNumbers.MatchString(stageNumber.ReplaceAllString(unpriced, "")) {
		return purchaseFacts{}
	}
	facts := purchaseFacts{
		allNow:          allAtOnce.MatchString(unpriced) && !notAllAtOnce.MatchString(unpriced),
		stagesUncertain: unknownStages.MatchString(unpriced) || (allAtOnce.MatchString(unpriced) && strings.Contains(unpriced, "?")),
	}
	pricedClauses := 0
	for _, clause := range clauses.Split(masked, -1) {
		matches := sourceMarker.FindAllString(clause, -1)
		if len(matches) == 0 {
			facts.incomplete = facts.incomplete || missingCost.MatchString(clause)
			continue
		}
		pricedClauses++
		parts := []string{clause}
		if len(matches) > 1 {
			parts = addition.Split(clause, -1)
			if len(parts) != len(matches) {
				return purchaseFacts{}
			}
			facts.additive = true
		}
		for _, part := range parts {
			ref := sourceMarker.FindStringSubmatch(part)
			if ref == nil || uncertain.MatchString(part) {
				return purchaseFacts{}
			}
			position, _ := strconv.Atoi(ref[1])
			if position != len(facts.refs) {
				return purchaseFacts{}
			}
			label := strings.Join(strings.Fields(strings.ReplaceAll(part, ref[0], " ")), " ")
			entry := classifyPurchaseRef(label, amounts[position])
			facts.refs = append(facts.refs, entry)
		}
	}
	facts.additive = facts.additive && pricedClauses == 1
	return facts
}

func classifyPurchaseRef(label string, kopecks int64) purchaseRef {
	entry := purchaseRef{kopecks: kopecks}
	scoped := purchaseSubject.MatchString(label) || standaloneLabel.MatchString(label)
	switch {
	case installmentRole.MatchString(label):
		entry.role = purchaseInstallment
	case otherRole.MatchString(label):
		entry.role = purchaseOther
	case scoped && budgetRole.MatchString(label):
		entry.role = purchaseTotal
	case scoped && laterRole.MatchString(label):
		entry.role = purchaseLater
	case scoped && nowRole.MatchString(label):
		entry.role = purchaseNow
	case scoped && costRole.MatchString(label):
		entry.role = purchaseItem
	default:
		entry.role = purchaseUnknown
		if m := itemNoun.FindStringSubmatch(label); m != nil {
			entry.item = m[1]
		}
	}
	return entry
}

func (f purchaseFacts) budget() PurchaseSuggestion {
	var total, sum, now int64
	var parts int
	roles := make(map[string]bool)
	for _, ref := range f.refs {
		roles[ref.role] = true
		switch ref.role {
		case purchaseTotal:
			if total != 0 && total != ref.kopecks {
				return PurchaseSuggestion{}
			}
			total = ref.kopecks
		case purchaseItem, purchaseNow, purchaseLater:
			if sum > creditcalc.MaxMoney-ref.kopecks {
				return PurchaseSuggestion{}
			}
			sum += ref.kopecks
			parts++
			if ref.role == purchaseNow {
				now += ref.kopecks
			}
		}
	}
	if total > 0 && sum > total {
		return PurchaseSuggestion{}
	}
	if total == 0 && !roles[purchaseUnknown] && !f.incomplete && ((parts == 1 && roles[purchaseItem]) || (parts > 1 && (f.additive || (now > 0 && roles[purchaseLater])))) {
		total = sum
	}
	var out PurchaseSuggestion
	if total > 0 {
		out.Total = &total
	}
	if !f.stagesUncertain && !roles[purchaseInstallment] && !f.incomplete {
		if f.allNow && !roles[purchaseLater] {
			out.RequiredNow = out.Total
		} else if !roles[purchaseUnknown] && !roles[purchaseItem] && now > 0 {
			out.RequiredNow = &now
		}
	}
	return out
}

func (f purchaseFacts) suggest(ctx context.Context, target string) (PurchaseSuggestion, string) {
	base := f.budget()
	var positions []int
	var items []string
	for i, ref := range f.refs {
		if ref.role != purchaseUnknown {
			continue
		}
		if ref.item == "" || len(items) == 6 {
			return base, sourceRules
		}
		positions = append(positions, i)
		items = append(items, ref.item)
	}
	if len(items) == 0 || target == "" {
		return base, sourceRules
	}
	reply := callGuide(ctx, target, &pb.GuideRequest{Task: &pb.GuideRequest_PurchaseFragments{PurchaseFragments: &pb.PurchaseFragments{Items: items}}})
	labels := reply.GetPurchaseLabels().GetRoles()
	if reply.GetModelVersion() != "qwen2.5:7b" || len(labels) != len(items) {
		return base, sourceRules
	}
	f.refs = slices.Clone(f.refs)
	for i, role := range labels {
		switch role {
		case pb.PurchaseItemRole_PURCHASE_ITEM_ROLE_ITEM:
			f.refs[positions[i]].role = purchaseItem
		case pb.PurchaseItemRole_PURCHASE_ITEM_ROLE_UNKNOWN:
		default:
			return base, sourceRules
		}
	}
	proposed := f.budget()
	for _, field := range [][2]*int64{{base.Total, proposed.Total}, {base.RequiredNow, proposed.RequiredNow}} {
		if field[0] != nil && (field[1] == nil || *field[0] != *field[1]) {
			return base, sourceRules
		}
	}
	if (base.Total == nil && proposed.Total != nil) || (base.RequiredNow == nil && proposed.RequiredNow != nil) {
		return proposed, "model"
	}
	return base, sourceRules
}
