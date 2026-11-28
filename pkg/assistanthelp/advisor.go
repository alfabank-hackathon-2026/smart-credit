package assistanthelp

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

const cashFlowCode = "CASH_FLOW"

// Keep the identity of the authorized source snapshot, but only materialize
// the context needed by this request. Historical scores and document archives
// remain available through the established full-context route.
func selectedAdviceContext(v View, audience pb.Audience, now time.Time, topics []adviceTopic, selected []string) *pb.HelpContext {
	id := viewID(v, audience)
	if len(topics) == 0 {
		return buildContext(v, audience, now, id)
	}
	docs := v.Documents
	v.Documents = nil
	for _, doc := range docs {
		if slices.Contains(selected, "document:"+doc.GetId()) {
			v.Documents = append(v.Documents, doc)
		}
	}
	if v.Public != nil && !v.Public.ValidUntil.IsZero() && !v.Public.ValidUntil.After(now) {
		v.Checks = nil
	}
	v.Public, v.Risk, v.Preferences = nil, nil, nil
	v.OriginalFailureCodes = nil
	if !slices.Contains(topics, workflowAdvice) {
		v.Checks = nil
	}
	if !adviceNeedsOffer(topics) {
		v.Offer = nil
	}
	if !slices.Contains(topics, ruleAdvice) && !slices.Contains(topics, statementRuleAdvice) && !slices.Contains(topics, documentsAdvice) && !slices.Contains(topics, statementPeriodAdvice) {
		v.RequirementsPlan = nil
	}
	return buildContext(v, audience, now, id)
}

// Render selected facts with the same validated v1 answer plan as model answers,
// without giving a provider unrelated case data or borrowing a stale assessment.
type adviceBuilder struct {
	req      *pb.HelpRequest
	original *pb.HelpContext
	plan     *pb.AnswerPlan
	view     View
	now      time.Time
}

func adviceStatementTopic(t adviceTopic) pb.StatementTopic {
	switch t {
	case statusAdvice, delayAdvice, decisionDateAdvice, offerAmountAdvice, offerTermAdvice, offerRateAdvice, offerExpiryAdvice, earlyRepaymentFeeAdvice, offerPaymentAdvice:
		return pb.StatementTopic_STATEMENT_TOPIC_DECISION
	case workflowAdvice:
		return pb.StatementTopic_STATEMENT_TOPIC_NEXT_STEP
	case coverageAdvice:
		return pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY
	case unrecognizedAdvice, restrictedAdvice, fileAdvice, outsideAdvice, callbackAdvice, qualifiedAdvice, periodClarification, amountClarification, offerTermClarification, offerFeeClarification:
		return pb.StatementTopic_STATEMENT_TOPIC_DATA_QUALITY
	default:
		return pb.StatementTopic_STATEMENT_TOPIC_REQUIREMENT
	}
}

func (b *adviceBuilder) add(topic adviceTopic, text string, partial bool, evidence []*pb.Evidence, action *pb.Action) {
	c := b.req.Context
	id := "s:advice:" + string(topic)
	target := targetApplication
	if action != nil {
		target = action.TargetId
	}
	if (topic == ruleAdvice || topic == statementRuleAdvice) && len(b.req.TargetIds) > 0 {
		target = b.req.TargetIds[0]
	}
	evidenceIDs := make([]string, 0, len(evidence))
	for _, e := range evidence {
		if !slices.ContainsFunc(c.Evidence, func(existing *pb.Evidence) bool { return existing.Id == e.Id }) {
			c.Evidence = append(c.Evidence, e)
		}
		evidenceIDs = append(evidenceIDs, e.Id)
	}
	s := &pb.Statement{
		Id: id, TargetId: target, Topic: adviceStatementTopic(topic), EvidenceIds: evidenceIDs,
		Variants: []*pb.StatementVariant{{Id: variantConcise, Text: text}, {Id: variantDetailed, Text: text}},
	}
	if len(evidenceIDs) == 0 {
		s.Required = true
		s.TargetId = ""
	}
	c.Statements = append(c.Statements, s)
	if partial {
		b.plan.Status = pb.AnswerStatus_ANSWER_STATUS_PARTIAL
	}
	b.plan.Blocks[0].Selections = append(b.plan.Blocks[0].Selections, &pb.Selection{StatementId: id, VariantId: variantConcise})
	if action != nil && len(b.plan.ActionIds) < 3 && !slices.Contains(b.plan.ActionIds, action.Id) {
		for _, t := range b.original.Targets {
			if t.Id == action.TargetId && !slices.ContainsFunc(c.Targets, func(ex *pb.Target) bool { return ex.Id == t.Id }) {
				c.Targets = append(c.Targets, t)
			}
		}
		c.Actions = append(c.Actions, action)
		b.plan.ActionIds = append(b.plan.ActionIds, action.Id)
	}
}

func (b *adviceBuilder) fact(kind pb.EvidenceKind, label string) *pb.Evidence {
	return &pb.Evidence{Id: "e:advice:" + kind.String(), Kind: kind, SourceRef: "snapshot:" + b.view.Revision, Label: label, ObservedAt: timestamppb.New(b.now), State: pb.EvidenceState_EVIDENCE_STATE_PROVIDED}
}

func (b *adviceBuilder) action(id string) *pb.Action {
	for _, a := range b.original.Actions {
		if a.Id == id {
			return a
		}
	}
	return nil
}

// Only public workflow labels are rendered; free-form audit reasons and notes
// are never treated as the cause of a delay.
func eventLabel(code string, audience pb.Audience) string {
	if audience == pb.Audience_AUDIENCE_CLIENT {
		if _, ok := statusLabels[code]; ok {
			return "статус " + statusLabel(code)
		}
		return ""
	}
	switch code {
	case "APPLICATION_SUBMITTED", "CASE_RECEIVED":
		return "заявка получена"
	case "CASE_TAKEN", commandTake:
		return "дело взято в работу"
	case "INFO_PROVIDED":
		return "получен ответ клиента"
	case "INFO_REQUESTED", "REQUEST_INFO":
		return "отправлен запрос сведений"
	case "ASSESSMENT_RECHECK":
		return "запущен пересчёт оценки"
	case "ASSESSMENT_COMPLETED", "SCORING_COMPLETED":
		return "оценка завершена"
	case "ENRICHMENT_COMPLETED":
		return "завершена проверка источников"
	case "VALIDATION_COMPLETED":
		return "завершена проверка полноты"
	default:
		return ""
	}
}

func (b *adviceBuilder) addKnowledge(t adviceTopic) {
	if slices.ContainsFunc(b.req.Context.Statements, func(s *pb.Statement) bool { return s.Id == "s:advice:"+string(t) }) {
		return
	}
	card := knowledge.published(t, b.req.Context.Audience, b.now)
	if card == nil {
		b.add(t, "Пока не могу дать точный ответ на этот вопрос.", true, nil, nil)
		return
	}
	ref := "rule:" + card.ID + "@" + card.Version
	e := &pb.Evidence{Id: ref, SourceRef: ref, Label: card.Title, Kind: pb.EvidenceKind_EVIDENCE_KIND_POLICY, State: pb.EvidenceState_EVIDENCE_STATE_VERIFIED, ObservedAt: timestamppb.New(b.now)}
	b.add(t, card.Explanation, false, []*pb.Evidence{e}, nil)
}

func (b *adviceBuilder) build(topics []adviceTopic) {
	v := b.view
	caseEvidence := []*pb.Evidence{b.fact(pb.EvidenceKind_EVIDENCE_KIND_PROFILE, "Карточка заявки")}
	for _, t := range topics {
		if t == knowledgeLookup {
			b.add(t, "Эту часть вопроса стоит уточнить в банке.", true, nil, nil)
			continue
		}
		if strings.HasPrefix(string(t), "knowledge-") {
			b.addKnowledge(t)
			continue
		}
		switch t {
		case statusAdvice:
			text := "Текущий статус заявки — " + statusLabel(v.Status) + "."
			if v.Status == statusOfferAvailable && mentionsTerm(questionKey(b.req.Question), []string{"стадии", "этапе"}) {
				text = "По вашей заявке уже есть предложение банка."
			}
			b.add(t, text, false, caseEvidence, nil)
		case delayAdvice:
			text := "Заявка сейчас в статусе " + statusLabel(v.Status) + "."
			if v.LastEventAt != nil {
				text += " Последнее событие в истории — " + v.LastEventAt.UTC().Format("02.01.2006 15:04 UTC")
				if label := eventLabel(v.LastEventCode, b.req.Context.Audience); label != "" {
					text += " (" + label + ")"
				}
				text += "."
			}
			if v.Status == statusNeedsInfo {
				text += " Банк ожидает дополнительные сведения."
			} else if v.Pending && b.req.Context.Audience == pb.Audience_AUDIENCE_CLIENT {
				text += " Последнее действие ожидает подтверждения банка."
			}
			text += " По доступным данным точную причину задержки и срок следующего изменения подтвердить нельзя."
			b.add(t, text, true, caseEvidence, nil)
		case workflowAdvice:
			step := workflowStep(v, b.req.Context.Audience, b.now)
			b.add(t, step.text, false, caseEvidence, b.action(actionOpenApplication))
		case statementReceiptAdvice:
			text := "В списке вложений этой заявки банковской выписки пока нет."
			if slices.ContainsFunc(v.Documents, func(d *pb.DocumentContext) bool { return d.GetDocumentType() == "BANK_STATEMENT" }) {
				text = "Банковская выписка есть во вложениях заявки."
			}
			b.add(t, text, false, []*pb.Evidence{b.fact(pb.EvidenceKind_EVIDENCE_KIND_DOCUMENT, "Вложения заявки")}, nil)
		case statementReviewAdvice:
			b.add(t, "В заявке нет подтверждения, что банк проверил банковскую выписку.", false, []*pb.Evidence{b.fact(pb.EvidenceKind_EVIDENCE_KIND_DOCUMENT, "Вложения заявки")}, nil)
		case statementPeriodAdvice:
			b.statementPeriod()
		case decisionDateAdvice:
			b.add(t, "В доступных сведениях о заявке дата решения банка не указана.", false, caseEvidence, nil)
		case documentsAdvice:
			b.missingDocuments(t)
		case ruleAdvice, statementRuleAdvice:
			b.rule(t)
		case offerAmountAdvice, offerTermAdvice, offerRateAdvice, offerExpiryAdvice, earlyRepaymentFeeAdvice, offerPaymentAdvice:
			b.offerField(t)
		case coverageAdvice:
			b.coverage(t)
		case outsideAdvice, callbackAdvice:
			b.add(t, outsideReply(t), true, nil, nil)
		case qualifiedAdvice, periodClarification, amountClarification, offerTermClarification, offerFeeClarification:
			b.add(t, clarificationReply(t), true, nil, nil)
		case fileAdvice:
			b.add(t, "Для проверки содержимого откройте раздел документов и выберите файл для разбора. Результаты проверки файла здесь ещё не получены.", true, caseEvidence, nil)
		case restrictedAdvice:
			b.add(t, "Другую часть запроса помощник выполнить не может.", true, nil, nil)
		case unrecognizedAdvice:
			b.add(t, "Одна из частей вопроса требует уточнения. Задайте её отдельным сообщением и укажите нужный документ, расчёт или этап.", true, nil, nil)
		}
	}
}

func (b *adviceBuilder) statementPeriod() {
	var periods []string
	for _, item := range b.view.RequirementsPlan.GetItems() {
		if item.GetCode() == cashFlowCode && item.GetPeriod().GetFrom() != "" && item.GetPeriod().GetTo() != "" {
			period := item.Period.From + " — " + item.Period.To
			if !slices.Contains(periods, period) {
				periods = append(periods, period)
			}
		}
	}
	text := "Период банковской выписки в плане заявки не указан."
	if len(periods) > 0 {
		text = "По плану заявки выписка нужна за период " + strings.Join(periods, ", ") + "."
	}
	b.add(statementPeriodAdvice, text, len(periods) == 0, []*pb.Evidence{b.fact(pb.EvidenceKind_EVIDENCE_KIND_REQUIREMENT, "План требований заявки")}, nil)
}

func (b *adviceBuilder) missingDocuments(t adviceTopic) {
	v := b.view
	p := v.RequirementsPlan
	open := len(v.ActiveRequestIDs) > 0 || len(v.Requirements) > 0
	evidence := []*pb.Evidence{b.fact(pb.EvidenceKind_EVIDENCE_KIND_REQUIREMENT, "Требования заявки")}
	var missing []string
	var firstID string
	add := func(id, text string) {
		if len(missing) == 0 {
			firstID = id
		}
		missing = append(missing, text)
	}
	switch {
	case v.LegacyRequiredTypes != nil:
		for _, kind := range v.LegacyRequiredTypes {
			if !slices.ContainsFunc(v.Documents, func(d *pb.DocumentContext) bool { return d.GetDocumentType() == kind }) {
				add("", documentLabel(kind))
			}
		}
	case open:
		for _, q := range v.Requirements {
			if q.IsDocument && !q.Provided {
				add(q.ID, q.Label)
			}
		}
	default:
		for _, q := range p.GetItems() {
			if q.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT || q.Status != commonpb.RequirementStatus_REQUIREMENT_STATUS_MISSING || q.RequiredAt == commonpb.RequirementStage_REQUIREMENT_STAGE_ON_REQUEST {
				continue
			}
			stage := "для оценки"
			if q.RequiredAt == commonpb.RequirementStage_REQUIREMENT_STAGE_SUBMIT {
				stage = "для подачи"
			}
			add(q.Id, q.Label+" ("+stage+periodSuffix(q.Period)+")")
		}
	}
	switch {
	case p == nil && !open && v.LegacyRequiredTypes == nil:
		b.add(t, "В карточке пока нет плана документов или открытого запроса. Определить недостающие документы сейчас нельзя.", true, evidence, nil)
	case !open && len(missing) == 0 && p.GetRoute() == commonpb.RequirementsRoute_REQUIREMENTS_ROUTE_MANUAL_REVIEW:
		b.add(t, "План передан на ручную проверку. Дополнительные документы для оценки уточнит аналитик.", true, evidence, nil)
	case len(missing) == 0:
		text := "В плане подачи и оценки нет документов с отметкой «отсутствует»."
		if open {
			text = "В открытом запросе банка нет недостающих документов."
		}
		b.add(t, text+" Проверка содержания файлов проводится отдельно.", false, evidence, nil)
	default:
		text := "По плану заявки нужны документы"
		if open {
			text = "В открытом запросе банка остались документы"
		}
		text += ": " + strings.Join(missing[:min(5, len(missing))], ", ") + "."
		if len(missing) > 5 {
			text += fmt.Sprintf(" Ещё %d — в разделе требований.", len(missing)-5)
		}
		b.add(t, text, false, evidence, b.action("open:requirement:"+firstID))
	}
}

func documentLabel(kind string) string {
	switch kind {
	case "BANK_STATEMENT":
		return "Выписка по расчётному счёту"
	case "BUSINESS_PLAN":
		return "Бизнес-план"
	case "ACCOUNTING_REPORT":
		return "Бухгалтерская отчётность"
	case "MANAGEMENT_REPORT":
		return "Управленческий отчёт"
	case "TAX_DECLARATION_USN":
		return "Декларация УСН"
	case "TAX_DECLARATION_3NDFL":
		return "Декларация 3-НДФЛ"
	case "INCOME_LEDGER":
		return "Книга учёта доходов и расходов"
	case "PATENT":
		return "Патент"
	case "RECEIVABLES_PAYABLES":
		return "Дебиторская и кредиторская задолженность"
	case "GUARANTEE_AGREEMENT":
		return "Договор поручительства"
	case "COLLATERAL_DOCUMENT":
		return "Документы по залогу"
	default:
		return kind
	}
}

func periodSuffix(p *commonpb.DatePeriod) string {
	if p.GetFrom() == "" || p.GetTo() == "" {
		return ""
	}
	return ", " + p.From + " — " + p.To
}

func (b *adviceBuilder) rule(t adviceTopic) {
	p := b.view.RequirementsPlan
	var target string
	if ids := b.req.TargetIds; len(ids) == 1 {
		target = strings.TrimPrefix(ids[0], "requirement:")
		for _, doc := range b.view.Documents {
			if ids[0] == "document:"+doc.GetId() && doc.GetRequirementId() != "" {
				target = doc.RequirementId
				break
			}
		}
	}
	var candidates []*commonpb.Requirement
	for _, q := range p.GetItems() {
		if q.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT || target != "" && q.Id != target || t == statementRuleAdvice && q.Code != cashFlowCode {
			continue
		}
		candidates = append(candidates, q)
	}
	fact := b.fact(pb.EvidenceKind_EVIDENCE_KIND_REQUIREMENT, "План требований заявки")
	if len(candidates) == 0 {
		if target == "" && t == statementRuleAdvice && knowledge.searchTopic(questionKey(b.req.Question)) == adviceTopic("knowledge-cash_flow") {
			b.addKnowledge(adviceTopic("knowledge-cash_flow"))
			return
		}
		for _, item := range b.view.Requirements {
			if item.ID == target {
				b.add(t, "В запросе банка указан пункт «"+item.Label+"». "+item.Reason, true, []*pb.Evidence{fact}, b.action("open:requirement:"+item.ID))
				return
			}
		}
		b.add(t, "Не могу уточнить, зачем нужен этот документ.", true, []*pb.Evidence{fact}, nil)
		return
	}
	if len(candidates) > 1 {
		b.clarifyRules(t, p, candidates, fact)
		return
	}
	q := candidates[0]
	card := knowledge.applicable(p, q, b.req.Context.Audience)
	action := b.action("open:requirement:" + q.Id)
	if card == nil {
		b.add(t, "В плане указан пункт «"+q.Label+"». Не могу уточнить, почему банк запрашивает этот документ.", true, []*pb.Evidence{fact}, action)
		return
	}
	e := b.ruleEvidence(p, card)
	accepted := make([]string, 0, len(q.AcceptedDocumentTypes))
	for _, kind := range q.AcceptedDocumentTypes {
		accepted = append(accepted, documentLabel(strings.TrimPrefix(kind.String(), "DOCUMENT_TYPE_")))
	}
	coverage := "Привяжите к этому пункту один файл нужного типа с заявленными датами за весь период."
	if q.Code == cashFlowCode {
		coverage = "Привяжите к этому пункту одну или несколько банковских выписок. Их заявленные даты должны покрывать весь период без пропусков."
	}
	text := card.Explanation + " По плану: " + strings.Join(accepted, " или ") + ". Период — " + q.Period.From + " — " + q.Period.To + ". " + coverage + " Содержание проверяется отдельно."
	b.add(t, text, false, []*pb.Evidence{fact, e}, action)
}

func (b *adviceBuilder) ruleEvidence(plan *commonpb.RequirementsPlan, card *ruleCard) *pb.Evidence {
	ref := "rule:" + card.ID + "@" + card.Version
	return &pb.Evidence{
		Id: ref, Kind: pb.EvidenceKind_EVIDENCE_KIND_POLICY, SourceRef: ref,
		Label:      card.Title + " · " + card.ID + " v" + card.Version + " · " + plan.PolicyVersion + " на " + plan.ReferenceDate,
		ObservedAt: timestamppb.New(b.now), State: pb.EvidenceState_EVIDENCE_STATE_VERIFIED,
	}
}

func (b *adviceBuilder) clarifyRules(t adviceTopic, plan *commonpb.RequirementsPlan, items []*commonpb.Requirement, fact *pb.Evidence) {
	evidence := []*pb.Evidence{fact}
	var descriptions []string
	for _, item := range items {
		card := knowledge.applicable(plan, item, b.req.Context.Audience)
		if card == nil {
			continue
		}
		id := "requirement:" + item.Id
		i := slices.IndexFunc(b.original.Targets, func(target *pb.Target) bool {
			return target.Id == id && target.Kind == pb.TargetKind_TARGET_KIND_REQUIREMENT
		})
		if i < 0 {
			continue
		}
		if !slices.Contains(b.plan.ClarifyTargetIds, id) {
			if len(b.plan.ClarifyTargetIds) == 3 {
				break
			}
			b.plan.ClarifyTargetIds = append(b.plan.ClarifyTargetIds, id)
		}
		if !slices.ContainsFunc(b.req.Context.Targets, func(target *pb.Target) bool { return target.Id == id }) {
			b.req.Context.Targets = append(b.req.Context.Targets, b.original.Targets[i])
		}
		ref := b.ruleEvidence(plan, card)
		if !slices.ContainsFunc(evidence, func(e *pb.Evidence) bool { return e.Id == ref.Id }) {
			evidence = append(evidence, ref)
		}
		descriptions = append(descriptions, item.Label+periodSuffix(item.Period))
		if len(descriptions) == 3 {
			break
		}
	}
	if len(descriptions) == 0 {
		b.add(t, "Не могу уточнить, зачем банку нужны эти документы.", true, evidence, nil)
		return
	}
	text := "Выберите требование, чтобы открыть пояснение к его периоду. " + strings.Join(descriptions, ". ") + "."
	if len(items) > len(descriptions) {
		text += " Если вопрос о другом документе, напишите его название."
	}
	b.add(t, text, false, evidence, nil)
}

func outsideReply(topic adviceTopic) string {
	if topic == callbackAdvice {
		return "Заказать обратный звонок в этом чате нельзя. Могу показать, на каком этапе ваша заявка и что можно сделать дальше."
	}
	return "По этой теме я не могу подсказать. Могу объяснить, на каком этапе заявка, какие документы нужны или какую сумму предложил банк."
}

func (b *adviceBuilder) offerField(t adviceTopic) {
	offer := b.original.CurrentOffer
	switch b.view.Status {
	case statusOfferAvailable, statusOffer, statusCounterOffer, statusFormalizing, string(common.BankStatusOFFERACCEPTED), string(common.BankStatusSIGNING):
	default:
		offer = nil
	}
	if b.view.Pending || offer == nil || offer.Id == "" {
		text := "В текущей заявке пока нет подтверждённых условий действующего предложения банка."
		switch t {
		case offerAmountAdvice:
			text = "Сумма действующего предложения банка по этой заявке не подтверждена."
		case offerTermAdvice:
			text = "Срок кредита по действующему предложению банка не подтверждён."
		case offerRateAdvice:
			text = "Ставка по действующему предложению банка не подтверждена."
		case offerExpiryAdvice:
			text = "Дата, до которой можно принять предложение банка, не подтверждена."
		case earlyRepaymentFeeAdvice:
			text = "В текущей заявке комиссия за досрочное погашение не указана."
		}
		b.add(t, text, true, []*pb.Evidence{b.fact(pb.EvidenceKind_EVIDENCE_KIND_PROFILE, "Карточка заявки")}, nil)
		return
	}
	var text string
	partial := false
	switch t {
	case offerAmountAdvice:
		switch {
		case offer.AmountKopecks <= 0:
			text, partial = "В предложении не указана сумма финансирования.", true
		case offer.FinancingMode == "NON_REVOLVING_LINE":
			text = "Лимит кредитной линии по действующему предложению банка — " + money(offer.AmountKopecks) + " руб. Фактическая выдача зависит от выборки."
		default:
			text = "Сумма действующего предложения банка — " + money(offer.AmountKopecks) + " руб."
		}
	case offerTermAdvice:
		if offer.TermMonths > 0 {
			text = fmt.Sprintf("Срок кредита по предложению банка — %d мес.", offer.TermMonths)
		} else {
			text, partial = "В предложении не указан срок кредита.", true
		}
	case offerRateAdvice:
		if offer.RateBps >= 0 {
			text = "Ставка по предложению банка — " + percent(int64(offer.RateBps)) + " годовых."
		} else {
			text, partial = "В предложении не указана ставка.", true
		}
	case offerExpiryAdvice:
		text = "Предложение банка действует до " + offer.ExpiresAt.AsTime().UTC().Format("02.01.2006 15:04 UTC") + "."
	case earlyRepaymentFeeAdvice:
		text, partial = "В доступных условиях предложения комиссия за досрочное погашение не указана. Уточните её в договоре или у банка.", true
	case offerPaymentAdvice:
		text, partial = "В данных для этого ответа нет суммы ежемесячного платежа. Если к предложению приложен график, суммы и даты указаны в нём.", true
	}
	b.add(t, text, partial, []*pb.Evidence{b.offerEvidence(offer)}, nil)
}

func (b *adviceBuilder) offerEvidence(offer *pb.OfferContext) *pb.Evidence {
	e := b.fact(pb.EvidenceKind_EVIDENCE_KIND_DECISION, "Действующее предложение банка")
	e.SourceRef = "offer:" + offer.Id
	return e
}

func (b *adviceBuilder) coverage(t adviceTopic) {
	v := b.view
	offer := b.original.CurrentOffer
	evidence := make([]*pb.Evidence, 0, 2)
	evidence = append(evidence, b.fact(pb.EvidenceKind_EVIDENCE_KIND_FINANCIAL, "Условия закупки и предложения"))
	if v.Pending || offer == nil || (v.Status != statusOfferAvailable && v.Status != statusOffer && v.Status != statusCounterOffer) {
		b.add(t, "Покрытие закупки пока не рассчитано. В заявке нет подтверждённого действующего предложения на выдачу.", true, evidence, nil)
		return
	}
	evidence = append(evidence, b.offerEvidence(offer))
	if offer.FinancingMode != financingSingle {
		b.add(t, "Для расчёта покрытия по кредитной линии нужны сумма и дата фактической выдачи. Использовать весь лимит как деньги для закупки нельзя.", true, evidence, nil)
		return
	}
	if v.Preferences == nil || v.Preferences.PurchaseNeed == nil || !v.Preferences.PurchaseNeed.Confirmed {
		b.add(t, "Для расчёта покрытия подтвердите стоимость всей закупки, сумму первого этапа и собственные средства в карточке заявки.", true, evidence, nil)
		return
	}
	n := v.Preferences.PurchaseNeed
	result, err := assessment.PurchaseCoverageFor(offer.AmountKopecks, n)
	if err != nil {
		b.add(t, "Покрытие закупки пока не рассчитано. Проверьте суммы в предложении и подтверждённых условиях закупки.", true, evidence, nil)
		return
	}
	evidence[0].SourceRef = "assessment-input:" + v.Revision
	evidence[0].Label = "Подтверждённые клиентом параметры закупки"
	evidence[0].State = pb.EvidenceState_EVIDENCE_STATE_DECLARED
	text := fmt.Sprintf("Банк предложил %s руб., подтверждённые собственные средства — %s руб. Для первого этапа нужно %s руб., дефицит — %s руб. Для всей закупки нужно %s руб., дефицит — %s руб.", money(result.OfferAmountKopecks), money(*n.OwnFundsKopecks), money(*n.RequiredNowKopecks), money(result.FirstGapKopecks), money(n.TotalKopecks), money(result.TotalGapKopecks))
	b.add(t, text, false, evidence, nil)
}

func advisorAnswer(req *pb.HelpRequest, v View, topics []adviceTopic, now time.Time) (*pb.HelpResponse, error) {
	original := req.Context
	// Build a minimal context from permitted targets; Validate below also checks the
	// original request mode, selected IDs, question length and untrusted UI input.
	c := &pb.HelpContext{
		SchemaVersion: original.SchemaVersion, ContextId: original.ContextId, ApplicationId: original.ApplicationId, SourceRevision: original.SourceRevision,
		Audience: original.Audience, CatalogVersion: original.CatalogVersion, PolicyVersion: original.PolicyVersion, InterfaceContext: original.InterfaceContext,
		GeneratedAt: timestamppb.New(now), ValidUntil: timestamppb.New(now.Add(90 * time.Second)), Freshness: pb.Freshness_FRESHNESS_CURRENT,
	}
	if v.Pending {
		c.Freshness = pb.Freshness_FRESHNESS_PENDING
	}
	if adviceNeedsOffer(topics) && original.CurrentOffer != nil && original.CurrentOffer.ExpiresAt.AsTime().Before(c.ValidUntil.AsTime()) {
		c.ValidUntil = original.CurrentOffer.ExpiresAt
	}
	for _, t := range original.Targets {
		if t.Id == targetApplication || slices.Contains(req.TargetIds, t.Id) {
			c.Targets = append(c.Targets, t)
		}
	}
	if v.Public != nil && !v.Public.ValidUntil.IsZero() && !v.Public.ValidUntil.After(now) {
		v.Checks = nil
	}
	req.Context = c
	plan := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_ANSWERED, Blocks: []*pb.PlanBlock{{Kind: mainBlock(req)}}}
	b := adviceBuilder{req: req, view: v, original: original, now: now, plan: plan}
	b.build(topics)
	if len(plan.ClarifyTargetIds) > 0 {
		plan.Status = pb.AnswerStatus_ANSWER_STATUS_CLARIFY
	}
	return renderPlan(req, b.plan, pb.ResponseSource_RESPONSE_SOURCE_TEMPLATE, "", pb.FallbackReason_FALLBACK_REASON_NONE, now, false)
}
