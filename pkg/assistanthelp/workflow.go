package assistanthelp

import (
	"slices"
	"strings"
	"time"
	"unicode"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

// DraftBlocker is the first unresolved condition for submitting the saved draft.
type DraftBlocker struct {
	Target, Label, Text string
}

type workflowHint struct {
	text, target, label string
	kind                pb.ActionKind
}

func workflowStep(v View, audience pb.Audience, now time.Time) workflowHint {
	if v.Pending && audience == pb.Audience_AUDIENCE_CLIENT {
		if v.Status == statusDraft {
			return workflowHint{"Дождитесь подтверждения последнего действия по черновику.", targetApplication, "Состояние черновика", pb.ActionKind_ACTION_KIND_OPEN_PROFILE}
		}
		return workflowHistory("Банк обрабатывает последнее действие по заявке. Дождитесь обновления статуса в истории.")
	}
	switch v.Status {
	case statusDraft:
		return draftWorkflowStep(v, audience)
	case statusNeedsInfo:
		return informationWorkflowStep(v, audience)
	case statusManualReview:
		return reviewWorkflowStep(v, audience)
	case statusOfferAvailable, statusOffer, statusCounterOffer:
		if v.Offer == nil || v.Offer.GetExpiresAt() == nil || !v.Offer.ExpiresAt.AsTime().After(now) {
			return workflowHistory("В карточке нет действующего предложения. Проверьте последний статус в истории заявки.")
		}
		if audience == pb.Audience_AUDIENCE_ANALYST {
			return workflowHint{"Предложение направлено клиенту. Дождитесь его ответа по опубликованным условиям.", targetOffer, "Предложение банка", pb.ActionKind_ACTION_KIND_OPEN_OFFER}
		}
		if !v.commandEnabled("ACCEPT_OFFER") {
			return workflowHistory("Предложение опубликовано. Ход рассмотрения доступен в истории заявки.")
		}
		return workflowHint{"Откройте действующее предложение банка и сверьте сумму, срок и ставку со своими условиями перед ответом.", targetOffer, "Условия предложения", pb.ActionKind_ACTION_KIND_OPEN_OFFER}
	case statusFormalizing, "SIGNING", "OFFER_ACCEPTED":
		if audience == pb.Audience_AUDIENCE_CLIENT && v.commandEnabled("SIGN") && v.Offer != nil {
			return workflowHint{"Ознакомьтесь с документами по договору и перейдите к подписанию, когда проверите условия.", "signature", "Подписание договора", pb.ActionKind_ACTION_KIND_OPEN_PROFILE}
		}
		return workflowHistory("Предложение принято, идёт оформление договора. Следите за статусом оформления в истории.")
	case "DISBURSED":
		return workflowHistory("Выдача состоялась. Дата и сведения о выдаче доступны в истории заявки.")
	case "REJECTED":
		if v.Reason == "" {
			return workflowHistory("Банк отказал по заявке. За пояснением причины обратитесь в банк.")
		}
		return workflowHistory("Банк опубликовал решение об отказе. Ознакомьтесь с пояснением в карточке заявки.")
	case "CLOSED", "CANCELLED", "EXPIRED":
		return workflowHistory("Работа по этой заявке завершена. Основание и последние события доступны в истории.")
	case "SUBMITTED", "UNDER_REVIEW", "VALIDATION", "ENRICHMENT", "SCORING", decisionCode:
		return workflowHistory("Заявка на рассмотрении. Дождитесь результата текущего этапа. Ход проверки отражается в истории.")
	default:
		if v.NextStep != "" {
			return workflowHistory(v.NextStep)
		}
		return workflowHistory("Откройте последнее событие в истории заявки, чтобы уточнить текущий этап.")
	}
}

func workflowHistory(text string) workflowHint {
	return workflowHint{text, "timeline", "История заявки", pb.ActionKind_ACTION_KIND_OPEN_TIMELINE}
}

func (v View) commandEnabled(id string) bool {
	return slices.ContainsFunc(v.Interface.GetCommands(), func(c *pb.CommandAvailability) bool { return c.GetId() == id && c.GetEnabled() })
}

func draftWorkflowStep(v View, audience pb.Audience) workflowHint {
	if audience != pb.Audience_AUDIENCE_CLIENT || v.Interface == nil {
		return workflowHint{"Проверьте сохранённые условия кредита в черновике.", targetApplication, "Следующий шаг", pb.ActionKind_ACTION_KIND_OPEN_PROFILE}
	}
	if b := v.DraftBlocker; b != nil {
		kind := pb.ActionKind_ACTION_KIND_OPEN_PROFILE
		switch {
		case strings.HasPrefix(b.Target, "document-type:") || strings.HasPrefix(b.Target, "requirement:"):
			if !v.commandEnabled("UPLOAD_DOCUMENT") {
				return workflowHint{"Перед отправкой нужен документ. Передайте черновик сотруднику с правом загрузки файлов.", "", "", 0}
			}
			kind = pb.ActionKind_ACTION_KIND_OPEN_REQUIREMENT
		case !v.commandEnabled("EDIT_DRAFT"):
			return workflowHint{"Для продолжения передайте черновик сотруднику с правом редактирования заявки.", "", "", 0}
		case b.Target == targetRequirements:
			kind = pb.ActionKind_ACTION_KIND_OPEN_REQUIREMENT
		}
		return workflowHint{b.Text, b.Target, b.Label, kind}
	}
	if v.commandEnabled("SUBMIT") {
		return workflowHint{"Проверьте сохранённые условия и подтвердите отправку заявки на рассмотрение.", "submit", "Отправка заявки", pb.ActionKind_ACTION_KIND_OPEN_PROFILE}
	}
	return workflowHint{"Для отправки заявки обратитесь к сотруднику вашей организации с правом подачи.", "", "", 0}
}

func informationWorkflowStep(v View, audience pb.Audience) workflowHint {
	if audience == pb.Audience_AUDIENCE_ANALYST {
		if len(v.ActiveRequestIDs) > 0 {
			return workflowHint{"Запрос уже направлен клиенту. Дождитесь ответа по открытому запросу.", targetRequirements, "Запрос клиенту", pb.ActionKind_ACTION_KIND_OPEN_REQUIREMENT}
		}
		return workflowHistory("Дело ожидает дополнительных сведений. Проверьте в истории, какой запрос был направлен клиенту.")
	}
	if !v.commandEnabled("PROVIDE_INFO") || len(v.ActiveRequestIDs) == 0 {
		return workflowHistory("Банк уточняет сведения по заявке. Проверьте последний статус запроса в истории.")
	}
	for _, q := range v.Requirements {
		if !q.Provided && q.Label != "" {
			target := q.NavigationTarget
			if target == "" {
				target = "requirement:" + q.ID
			}
			return workflowHint{"Откройте пункт запроса «" + q.Label + "», проверьте указанные сведения и подготовьте ответ банку.", target, q.Label, pb.ActionKind_ACTION_KIND_OPEN_REQUIREMENT}
		}
	}
	return workflowHint{"Откройте запрос банка, проверьте подготовленный ответ и подтвердите его отправку.", targetRequirements, "Ответ на запрос банка", pb.ActionKind_ACTION_KIND_OPEN_REQUIREMENT}
}

func reviewWorkflowStep(v View, audience pb.Audience) workflowHint {
	if audience != pb.Audience_AUDIENCE_ANALYST {
		return workflowHistory("Заявку рассматривает сотрудник банка. Дождитесь решения или запроса дополнительных сведений.")
	}
	if v.commandEnabled(commandTake) {
		return workflowHint{"Возьмите дело в работу. После назначения вы сможете проверить оценку и подготовить решение.", "take", "Взять дело в работу", pb.ActionKind_ACTION_KIND_OPEN_PROFILE}
	}
	if v.Interface != nil && !v.commandEnabled(commandDecide) {
		return workflowHistory("Дело находится на ручном рассмотрении. Решение готовит назначенный аналитик. Ход рассмотрения доступен в истории.")
	}
	if v.SourceReview != nil && v.SourceReview.Conflict {
		return workflowHint{"Откройте результаты оценки и сверьте заявленные финансовые данные с источниками перед подготовкой решения.", targetAssessment, "Результаты оценки", pb.ActionKind_ACTION_KIND_OPEN_FACTOR}
	}
	if v.Checks != nil && v.Checks.Conclusion != "" && v.Checks.Conclusion != conclusionClear {
		return workflowHint{"Откройте результаты проверок и разберите отмеченные расхождения перед подготовкой решения.", "assessment", "Результаты проверок", pb.ActionKind_ACTION_KIND_OPEN_FACTOR}
	}
	if v.Interface == nil {
		return workflowHint{"Проверьте оценку и варианты условий по делу.", targetApplication, "Следующий шаг", pb.ActionKind_ACTION_KIND_OPEN_FACTOR}
	}
	return workflowHint{"Проверьте оценку и исходные данные по делу. Затем подготовьте черновик решения для подтверждения.", "assessment", "Оценка по делу", pb.ActionKind_ACTION_KIND_OPEN_FACTOR}
}

// Keep the workflow action stable for existing callers and point it at the actual field or section.
func (w workflowHint) attachNavigation(c *pb.HelpContext) {
	if w.target == "" {
		return
	}
	if !slices.ContainsFunc(c.Targets, func(t *pb.Target) bool { return t.Id == w.target }) {
		// Navigation-only destinations do not participate in the requirement or assessment pickers.
		c.Targets = append(c.Targets, &pb.Target{Id: w.target, Label: w.label, Kind: pb.TargetKind_TARGET_KIND_PROFILE})
	}
	c.Actions = append(c.Actions, &pb.Action{Id: actionOpenApplication, TargetId: w.target, Label: w.label, Kind: w.kind})
}

// The transport validates all facts in a request, including size and evidence links.
// Keep the snapshot's identifiers for the final recheck but validate only the selected route.
func keepWorkflowContext(c *pb.HelpContext) {
	if c.InterfaceContext == nil {
		return
	}
	c.Actions = slices.DeleteFunc(c.Actions, func(a *pb.Action) bool { return a.Id != actionOpenApplication })
	target := ""
	if len(c.Actions) > 0 {
		target = c.Actions[0].TargetId
	}
	c.Targets = slices.DeleteFunc(c.Targets, func(t *pb.Target) bool { return t.Id != targetApplication && t.Id != target })
	c.Statements = slices.DeleteFunc(c.Statements, func(s *pb.Statement) bool { return s.Id != statementApplication })
	c.Evidence = slices.DeleteFunc(c.Evidence, func(e *pb.Evidence) bool { return e.Id != "e:application" })
	c.Documents, c.ActiveRequestIds, c.CurrentOffer, c.CalculationId = nil, nil, nil, nil
}

func isWorkflowSelection(mode, question string, targetIDs []string) bool {
	return len(targetIDs) == 0 && (mode == topicNextStep || mode == modeQuestion && isWorkflowQuestion(question))
}

func isWorkflowQuestion(question string) bool {
	words := strings.FieldsFunc(strings.ToLower(question), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	q := strings.Join(words, " ")
	q = strings.TrimPrefix(strings.TrimPrefix(q, "подскажите "), "подскажи ")
	q = strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(q, " пожалуйста"), "пожалуйста "))
	switch q {
	case "что от меня сейчас требуется", "что сейчас от меня требуется", "что от меня требуется", "что мне теперь делать", "куда двигаться дальше", "какой шаг мне сделать дальше", "какой следующий шаг по моей заявке", "что дальше", "и что дальше", "что теперь делать", "что осталось заполнить", "что осталось сделать", "что еще нужно заполнить", "что ещё нужно заполнить", "что заполнить", "что нам делать дальше", "что мне сделать дальше", "какие мои следующие действия", "какие следующие шаги", "что делать дальше", "что мне делать дальше", "как продолжить", "как продолжить заявку", "какой следующий шаг", "какой мой следующий шаг", "что делать", "что мне делать", "с чего начать", "следующий шаг":
		return true
	}
	return false
}
