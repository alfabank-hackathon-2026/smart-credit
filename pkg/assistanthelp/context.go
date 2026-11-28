package assistanthelp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

const (
	statusDraft           = string(common.ClientStatusDRAFT)
	statusOffer           = string(common.BankStatusOFFER)
	statusOfferAvailable  = string(common.ClientStatusOFFERAVAILABLE)
	statusCounterOffer    = string(common.BankStatusCOUNTEROFFER)
	statusFormalizing     = string(common.ClientStatusFORMALIZING)
	financingSingle       = string(common.SINGLE)
	targetApplication     = "application"
	statementApplication  = "s:" + targetApplication
	targetRequirements    = "requirements"
	targetOffer           = "offer"
	actionOpenApplication = "open:" + targetApplication
	statusNeedsInfo       = "NEEDS_INFO"
	statusManualReview    = "MANUAL_REVIEW"
	sourceRules           = "rules"
	conclusionClear       = "CLEAR"
	decisionCode          = "DECISION"
	variantConcise        = "concise"
	variantDetailed       = "detailed"
	matchAmbiguous        = "AMBIGUOUS"
)

type FinancialSourceReview struct {
	AssessmentID string
	ValidUntil   time.Time
	Conflict     bool
}

type FinancialQuote struct {
	ID, Label                   string
	Final                       bool
	ValidUntil                  time.Time
	Rate, Amount, Term, Payment *int64
}

type View struct {
	Quotes               []FinancialQuote
	SourceReview         *FinancialSourceReview
	PickerTargets        []*pb.Target
	Version              int64
	SnapshotKey          string `json:"-"`
	OriginalFailureCodes []string
	Preferences          *assessment.Preferences
	ApplicationID        string
	Revision             string
	Status               string
	DraftBlocker         *DraftBlocker
	NextStep             string
	Reason               string
	Pending              bool
	Public               *assessment.PublicResult
	Risk                 *assessment.RiskResult
	Checks               *assessment.CheckResult
	Requirements         []Requirement
	RequirementsPlan     *commonpb.RequirementsPlan
	LegacyRequiredTypes  []string
	LastEventAt          *time.Time
	LastEventCode        string
	Interface            *pb.InterfaceContext
	Documents            []*pb.DocumentContext
	ActiveRequestIDs     []string
	Offer                *pb.OfferContext
}

type Requirement struct {
	ID, Label, Reason, NavigationTarget string
	Provided                            bool
	IsDocument                          bool
}

var statusLabels = map[string]string{
	statusDraft: "черновик", "SUBMITTED": "отправлена", "UNDER_REVIEW": "на рассмотрении", statusNeedsInfo: "нужны данные",
	statusOfferAvailable: "есть предложение банка", statusFormalizing: "оформление", "DISBURSED": "деньги выданы",
	"REJECTED": "отказ", "CLOSED": "закрыта", "VALIDATION": "проверка полноты", "ENRICHMENT": "проверка источников",
	"SCORING": "скоринг", decisionCode: "решение по правилам", statusManualReview: "ручной разбор", statusOffer: "оферта",
	statusCounterOffer: "контрпредложение", "OFFER_ACCEPTED": "оферта принята", "SIGNING": "подписание",
	"CANCELLED": "отменена", "EXPIRED": "срок предложения истёк",
}

func statusLabel(status string) string {
	if label, ok := statusLabels[status]; ok {
		return "«" + label + "»"
	}
	return "статус уточняется"
}

func Context(v View, audience pb.Audience, now time.Time) *pb.HelpContext {
	return buildContext(v, audience, now, viewID(v, audience))
}

func buildContext(v View, audience pb.Audience, now time.Time, id string) *pb.HelpContext {
	c := &pb.HelpContext{SchemaVersion: 1, ApplicationId: v.ApplicationID, SourceRevision: v.Revision, Audience: audience, CatalogVersion: CatalogVersion, PolicyVersion: assessment.PolicyVersion, GeneratedAt: timestamppb.New(now), ValidUntil: timestamppb.New(now.Add(90 * time.Second)), Freshness: pb.Freshness_FRESHNESS_CURRENT}
	addInterfaceContext(c, v, now)
	if v.Pending {
		c.Freshness = pb.Freshness_FRESHNESS_PENDING
	}
	add := func(id, label, value string, kind pb.TargetKind, topic pb.StatementTopic, evidence pb.EvidenceKind) {
		c.Targets = append(c.Targets, &pb.Target{Id: id, Kind: kind, Label: label})
		ref := "e:" + id
		c.Evidence = append(c.Evidence, &pb.Evidence{Id: ref, Kind: evidence, SourceRef: "snapshot:" + v.Revision, Label: label, ObservedAt: timestamppb.New(now), State: pb.EvidenceState_EVIDENCE_STATE_PROVIDED, IsMock: true})
		c.Statements = append(c.Statements, &pb.Statement{Id: "s:" + id, TargetId: id, Topic: topic, Priority: 50, EvidenceIds: []string{ref}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: value}, {Id: variantDetailed, Text: value}}})
	}
	next := workflowStep(v, audience, now)
	add(targetApplication, "Следующий шаг", next.text, pb.TargetKind_TARGET_KIND_PROFILE, pb.StatementTopic_STATEMENT_TOPIC_NEXT_STEP, pb.EvidenceKind_EVIDENCE_KIND_PROFILE)
	decision := fmt.Sprintf("Текущий статус заявки: %s.", statusLabel(v.Status))
	if v.Reason != "" {
		decision += " " + v.Reason
	}
	add("decision", "Статус заявки", decision, pb.TargetKind_TARGET_KIND_DECISION, pb.StatementTopic_STATEMENT_TOPIC_DECISION, pb.EvidenceKind_EVIDENCE_KIND_DECISION)
	visitRequirements(v, func(id, label, reason string) {
		add("requirement:"+id, label, label+". "+reason, pb.TargetKind_TARGET_KIND_REQUIREMENT, pb.StatementTopic_STATEMENT_TOPIC_REQUIREMENT, pb.EvidenceKind_EVIDENCE_KIND_REQUIREMENT)
	})
	addInterfaceStatements(c, now)
	if v.Public != nil {
		r := v.Public
		if !r.ValidUntil.IsZero() && r.ValidUntil.Before(c.ValidUntil.AsTime()) {
			c.ValidUntil = timestamppb.New(r.ValidUntil)
		}
		if !c.ValidUntil.AsTime().After(now) {
			c.Freshness = pb.Freshness_FRESHNESS_STALE
		}
		c.CalculationId = &r.ID
		if r.Financial != nil {
			f := r.Financial
			add("cashflow", "Денежный поток", fmt.Sprintf("Расчёт опирается на денежный поток за период %s–%s. Прогноз повторяет сезонность без роста и не считается подтверждёнными поступлениями.", f.PeriodFrom, f.PeriodTo), pb.TargetKind_TARGET_KIND_FACTOR, pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY, pb.EvidenceKind_EVIDENCE_KIND_FINANCIAL)
		}
		for _, o := range r.Candidates {
			text := fmt.Sprintf("Вариант «%s»: %s руб. на %d мес. под %s годовых. Платёж — %s руб. в месяц, всего — %s руб.; непокрытая часть потребности — %s руб. Это предварительный расчёт, условия подтверждает банк.", o.ProductName, money(o.Schedule.AmountKopecks), o.Schedule.TermMonths, percent(int64(o.Schedule.RateBPS)), money(o.Schedule.PaymentKopecks), money(o.Schedule.TotalPaymentKopecks), money(o.UncoveredNeedKopecks))
			add(o.ID, "Расчётный вариант", text, pb.TargetKind_TARGET_KIND_OPTION, pb.StatementTopic_STATEMENT_TOPIC_OPTION, pb.EvidenceKind_EVIDENCE_KIND_CALCULATION)
		}
		for _, o := range r.Candidates {
			if o.UncoveredNeedKopecks > 0 {
				text := fmt.Sprintf("Расчётный вариант покрывает не всю запрошенную сумму: непокрытая часть потребности составляет %s руб. Банк учитывает способность денежного потока выдерживать регулярный платёж; окончательные условия подтверждает сотрудник банка.", money(o.UncoveredNeedKopecks))
				add("amount_gap", "Почему сумма меньше", text, pb.TargetKind_TARGET_KIND_FACTOR, pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY, pb.EvidenceKind_EVIDENCE_KIND_CALCULATION)
				break
			}
		}
		for i, ch := range r.Changes[:min(10, len(r.Changes))] {
			add(fmt.Sprintf("change:%d", i), "Изменение оценки", changeText(ch), pb.TargetKind_TARGET_KIND_CHANGE, pb.StatementTopic_STATEMENT_TOPIC_CHANGE, pb.EvidenceKind_EVIDENCE_KIND_CHANGE)
		}
	}
	if audience == pb.Audience_AUDIENCE_ANALYST && v.Risk != nil {
		for _, f := range v.Risk.Factors {
			add(f.ID, "Фактор риска", factorText(f), pb.TargetKind_TARGET_KIND_FACTOR, pb.StatementTopic_STATEMENT_TOPIC_SCORE, pb.EvidenceKind_EVIDENCE_KIND_SCORE)
		}
	}
	if audience == pb.Audience_AUDIENCE_ANALYST && v.Checks != nil {
		for i, source := range v.Checks.Sources[:min(20, len(v.Checks.Sources))] {
			id := fmt.Sprintf("source:%d", i)
			add(id, "Проверка источника", sourceText(source), pb.TargetKind_TARGET_KIND_FACTOR, pb.StatementTopic_STATEMENT_TOPIC_POLICY, pb.EvidenceKind_EVIDENCE_KIND_CHECK)
			e := c.Evidence[len(c.Evidence)-1]
			e.IsMock = source.Provenance.IsMock
			if source.Provenance.SourceRef != "" {
				e.SourceRef = source.Provenance.SourceRef
			}
			if !source.Provenance.ObservedAt.IsZero() {
				e.ObservedAt = timestamppb.New(source.Provenance.ObservedAt)
			}
			if source.Status == "UNAVAILABLE" {
				e.State = pb.EvidenceState_EVIDENCE_STATE_UNAVAILABLE
			}
			if source.Status == matchAmbiguous || source.Match == matchAmbiguous {
				e.State = pb.EvidenceState_EVIDENCE_STATE_AMBIGUOUS
			}
			if source.Status == "STALE" {
				e.State = pb.EvidenceState_EVIDENCE_STATE_UNAVAILABLE
			}
		}
	}
	addFinancialSourceReview(c, v, now)
	addFinancialQuotes(c, v.Quotes, now)
	addAnalystContext(c, v, now)
	addPurchaseContext(c, v, now)
	addNavigationActions(c, v.Status)
	next.attachNavigation(c)
	limitation := "Данные и расчёты демонстрационные; условия и решение банка подтверждаются отдельно."
	if c.Freshness == pb.Freshness_FRESHNESS_STALE {
		limitation += " Срок актуальности оценки истёк; требуется новая проверка."
	} else if v.Pending {
		limitation += " Данные обновляются; дождитесь актуального статуса."
	}
	conciseLimitation := limitation
	if audience == pb.Audience_AUDIENCE_CLIENT {
		conciseLimitation = "Демонстрационный расчёт. Условия подтверждает банк."
		if c.Freshness == pb.Freshness_FRESHNESS_STALE {
			conciseLimitation += " Оценка устарела; обновите расчёт."
		} else if v.Pending {
			conciseLimitation += " Статус заявки обновляется."
		}
	}
	c.Statements = append(c.Statements, &pb.Statement{Id: "limitations", Topic: pb.StatementTopic_STATEMENT_TOPIC_DATA_QUALITY, Required: true, Priority: 100, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: conciseLimitation}, {Id: variantDetailed, Text: limitation}}})
	c.ContextId = id
	return c
}

func addFinancialSourceReview(c *pb.HelpContext, v View, now time.Time) {
	review := v.SourceReview
	if c.Audience != pb.Audience_AUDIENCE_ANALYST || review == nil {
		return
	}
	if review.ValidUntil.Before(c.ValidUntil.AsTime()) {
		c.ValidUntil = timestamppb.New(review.ValidUntil)
	}
	message := "В текущей оценке не зафиксировано расхождение между заявленными и полученными финансовыми данными. Конкретные суммы требуют сверки с источниками."
	if review.Conflict {
		message = "Заявленные и полученные финансовые данные различаются. В оценке отмечен конфликт источников без указания конкретных расходящихся сумм."
	}
	const target = "financial-source-conflict"
	const label = "Сверка финансовых данных"
	const ref = "e:" + target
	c.Targets = append(c.Targets, &pb.Target{Id: target, Kind: pb.TargetKind_TARGET_KIND_FACTOR, Label: label})
	c.Evidence = append(c.Evidence, &pb.Evidence{Id: ref, Kind: pb.EvidenceKind_EVIDENCE_KIND_CHECK, SourceRef: "assessment:" + review.AssessmentID, Label: label, ObservedAt: timestamppb.New(now), State: pb.EvidenceState_EVIDENCE_STATE_PROVIDED})
	s := &pb.Statement{Id: "s:" + target, TargetId: target, Topic: pb.StatementTopic_STATEMENT_TOPIC_DATA_QUALITY, Priority: 50, EvidenceIds: []string{ref}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: message}, {Id: variantDetailed, Text: message}}}
	if v.Interface != nil {
		s.CompanionIds = []string{statementApplication}
	}
	c.Statements = append(c.Statements, s)
}

func visitRequirements(v View, add func(id, label, reason string)) {
	seenRequirements := map[string]bool{}
	for _, q := range v.Requirements[:min(30, len(v.Requirements))] {
		seenRequirements[q.ID] = true
		add(q.ID, q.Label, q.Reason)
	}
	var plan *commonpb.RequirementsPlan
	if AdvisorEnabled() {
		plan = v.RequirementsPlan
	}
	for _, q := range plan.GetItems() {
		if len(seenRequirements) >= 30 {
			break
		}
		if q.GetId() == "" || q.GetLabel() == "" || seenRequirements[q.Id] || q.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT {
			continue
		}
		seenRequirements[q.Id] = true
		add(q.Id, q.Label, q.Reason)
	}
}

func viewID(v View, audience pb.Audience) string {
	if v.SnapshotKey != "" {
		raw, _ := json.Marshal([]string{v.ApplicationID, v.Revision, v.SnapshotKey, audience.String(), CatalogVersion, knowledgeDigest, questionPolicy.Version})
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:])
	}
	return viewFingerprint(v, audience)
}

func viewFingerprint(v View, audience pb.Audience) string {
	raw, _ := json.Marshal(struct {
		View               View
		Audience           pb.Audience
		Catalog, Knowledge string
	}{v, audience, CatalogVersion, knowledgeDigest})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func addNavigationActions(c *pb.HelpContext, status string) {
	for _, target := range c.Targets {
		if target.Id == targetApplication {
			continue
		}
		kind := pb.ActionKind_ACTION_KIND_UNSPECIFIED
		switch target.Kind {
		case pb.TargetKind_TARGET_KIND_REQUIREMENT:
			kind = pb.ActionKind_ACTION_KIND_OPEN_REQUIREMENT
		case pb.TargetKind_TARGET_KIND_FACTOR:
			kind = pb.ActionKind_ACTION_KIND_OPEN_FACTOR
		case pb.TargetKind_TARGET_KIND_OPTION:
			kind = pb.ActionKind_ACTION_KIND_OPEN_OPTIONS
		case pb.TargetKind_TARGET_KIND_CHANGE:
			kind = pb.ActionKind_ACTION_KIND_OPEN_TIMELINE
		case pb.TargetKind_TARGET_KIND_PROFILE:
			if c.Audience == pb.Audience_AUDIENCE_CLIENT && status != statusDraft && status != statusNeedsInfo {
				continue
			}
			kind = pb.ActionKind_ACTION_KIND_OPEN_PROFILE
		case pb.TargetKind_TARGET_KIND_DECISION:
			if status == statusOfferAvailable || status == "OFFERED" || status == statusFormalizing {
				kind = pb.ActionKind_ACTION_KIND_OPEN_OFFER
			} else {
				kind = pb.ActionKind_ACTION_KIND_OPEN_TIMELINE
			}
		}
		if kind != pb.ActionKind_ACTION_KIND_UNSPECIFIED {
			c.Actions = append(c.Actions, &pb.Action{Id: "open:" + target.Id, Kind: kind, TargetId: target.Id, Label: target.Label})
		}
	}
}
