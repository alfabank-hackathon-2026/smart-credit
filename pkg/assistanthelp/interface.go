package assistanthelp

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

const (
	statementCurrentOffer = "s:current-offer"
	evidencePurchaseNeed  = "e:purchase-need"
	commandDecide         = "DECIDE"
)

// CommandContext only describes existing application commands. It does not
// execute them or provide a new authorization policy.
func CommandContext(screen string, fields []*pb.ScreenField, allowed []string, pending bool) *pb.InterfaceContext {
	labels := map[string]string{"EDIT_DRAFT": "Сохранить черновик", "DELETE_DRAFT": "Удалить черновик", "UPLOAD_DOCUMENT": "Загрузить документ", "SUBMIT": "Отправить заявку", "PROVIDE_INFO": "Отправить данные", "ACCEPT_OFFER": "Принять предложение", "DECLINE_OFFER": "Отклонить предложение", "SIGN": "Подписать", "CANCEL": "Отозвать заявку", "VIEW": "Посмотреть заявку", "TAKE": "Взять в работу", commandDecide: "Подтвердить решение"}
	ids := []string{"VIEW", "TAKE", commandDecide}
	if screen == "APPLICATION_DETAILS" {
		ids = []string{"EDIT_DRAFT", "DELETE_DRAFT", "UPLOAD_DOCUMENT", "SUBMIT", "PROVIDE_INFO", "ACCEPT_OFFER", "DECLINE_OFFER", "SIGN", "CANCEL"}
	}
	enabled := map[string]bool{}
	for _, id := range allowed {
		enabled[id] = true
	}
	out := &pb.InterfaceContext{ScreenId: screen, Fields: fields}
	for _, id := range ids {
		command := &pb.CommandAvailability{Id: id, Label: labels[id], Enabled: enabled[id]}
		if !command.Enabled {
			command.DisabledReason = "Действие недоступно в текущем состоянии заявки или текущему пользователю."
			if pending {
				command.DisabledReason = "Дождитесь завершения текущей операции по заявке."
			}
		}
		out.Commands = append(out.Commands, command)
	}
	return out
}

func addInterfaceContext(c *pb.HelpContext, v View, now time.Time) {
	if v.Interface != nil {
		c.InterfaceContext = proto.Clone(v.Interface).(*pb.InterfaceContext)
	}
	for _, document := range v.Documents {
		if document != nil {
			c.Documents = append(c.Documents, proto.Clone(document).(*pb.DocumentContext))
		}
	}
	c.ActiveRequestIds = append([]string(nil), v.ActiveRequestIDs...)
	if v.Offer != nil && v.Offer.ExpiresAt != nil && v.Offer.ExpiresAt.AsTime().After(now) {
		c.CurrentOffer = proto.Clone(v.Offer).(*pb.OfferContext)
		if v.Offer.ExpiresAt.AsTime().Before(c.ValidUntil.AsTime()) {
			c.ValidUntil = proto.Clone(v.Offer.ExpiresAt).(*timestamppb.Timestamp)
		}
	}
}

func addInterfaceStatements(c *pb.HelpContext, v View, now time.Time) {
	add := func(id, label, text string, kind pb.TargetKind, topic pb.StatementTopic, evidence *pb.Evidence) {
		c.Targets = append(c.Targets, &pb.Target{Id: id, Kind: kind, Label: label})
		c.Evidence = append(c.Evidence, evidence)
		c.Statements = append(c.Statements, &pb.Statement{Id: "s:" + id, TargetId: id, Topic: topic, Priority: 55, EvidenceIds: []string{evidence.Id}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: text}, {Id: variantDetailed, Text: text}}})
	}
	if c.InterfaceContext != nil {
		available, unavailable := []string{}, []string{}
		for _, command := range c.InterfaceContext.Commands {
			if command.Enabled {
				available = append(available, command.Label)
			} else {
				unavailable = append(unavailable, command.Label+": "+command.DisabledReason)
			}
		}
		text := "Доступные действия на текущем экране: " + strings.Join(available, ", ") + "."
		if len(available) == 0 {
			text = "На текущем экране нет доступных действий по изменению заявки."
		}
		if len(unavailable) > 0 {
			text += " Недоступные действия: " + strings.Join(unavailable, "; ") + "."
		}
		text += " Помощник может только объяснить и открыть раздел; значимое действие подтверждает пользователь."
		add("screen-actions", "Действия на экране", text, pb.TargetKind_TARGET_KIND_PROFILE, pb.StatementTopic_STATEMENT_TOPIC_PROFILE, &pb.Evidence{Id: "e:screen-actions", Kind: pb.EvidenceKind_EVIDENCE_KIND_PROFILE, SourceRef: "snapshot:" + v.Revision, Label: "Права и состояние заявки", ObservedAt: timestamppb.New(now), State: pb.EvidenceState_EVIDENCE_STATE_PROVIDED})
	}
	for _, document := range c.Documents {
		text := fmt.Sprintf("Документ %s загружен %s. Статус: предоставлен; загрузка сама по себе не подтверждает банковскую проверку.", document.DocumentType, document.UploadedAt.AsTime().Format(time.DateOnly))
		if document.PeriodFrom != "" {
			text += fmt.Sprintf(" Период документа: %s–%s.", document.PeriodFrom, document.PeriodTo)
		}
		if document.RequirementId != "" {
			text += " Документ привязан к требованию банка."
		}
		if document.IsMock {
			text += " Документ демонстрационный."
		}
		id := "document:" + document.Id
		evidence := &pb.Evidence{Id: "e:" + id, Kind: pb.EvidenceKind_EVIDENCE_KIND_DOCUMENT, SourceRef: document.SourceRef, Label: "Загруженный документ", ObservedAt: document.UploadedAt, State: pb.EvidenceState_EVIDENCE_STATE_PROVIDED, IsMock: document.IsMock}
		if document.PeriodFrom != "" {
			evidence.PeriodFrom = &document.PeriodFrom
			evidence.PeriodTo = &document.PeriodTo
		}
		add(id, "Загруженный документ", text, pb.TargetKind_TARGET_KIND_REQUIREMENT, pb.StatementTopic_STATEMENT_TOPIC_REQUIREMENT, evidence)
	}
	if offer := c.CurrentOffer; offer != nil {
		text := fmt.Sprintf("Актуальное предложение банка «%s»: %s руб. на %d мес., ставка %s годовых; действительно до %s. Платёж не указан в этом источнике; используйте банковский график предложения.", offer.ProductName, money(offer.AmountKopecks), offer.TermMonths, percent(int64(offer.RateBps)), offer.ExpiresAt.AsTime().UTC().Format(time.RFC3339))
		if offer.FinancingMode == "NON_REVOLVING_LINE" {
			text += " Это невозобновляемая кредитная линия; сумма предложения — совокупный лимит, фактическая выдача зависит от выборки."
		}
		add("current-offer", "Актуальное предложение", text, pb.TargetKind_TARGET_KIND_DECISION, pb.StatementTopic_STATEMENT_TOPIC_DECISION, &pb.Evidence{Id: "e:current-offer", Kind: pb.EvidenceKind_EVIDENCE_KIND_DECISION, SourceRef: "offer:" + offer.Id, Label: "Актуальная оферта", ObservedAt: timestamppb.New(now), State: pb.EvidenceState_EVIDENCE_STATE_PROVIDED})
	}
}

func validateUntrustedContext(r *pb.HelpRequest) error {
	total := 0
	if len(r.UntrustedHistory) > 8 {
		return errors.New("HISTORY_TOO_LARGE")
	}
	for _, message := range r.UntrustedHistory {
		if message == nil || message.Role != "user" && message.Role != "assistant" || strings.TrimSpace(message.Text) == "" || utf8.RuneCountInString(message.Text) > 1000 {
			return errors.New("INVALID_HISTORY")
		}
		total += utf8.RuneCountInString(message.Text)
	}
	if total > 6000 {
		return errors.New("HISTORY_TOO_LARGE")
	}
	if screen := r.UntrustedScreen; screen != nil {
		expected := "APPLICATION_DETAILS"
		if r.Context.Audience == pb.Audience_AUDIENCE_ANALYST {
			expected = "ANALYST_CASE"
		}
		if screen.ScreenId != expected || screen.SourceRevision != r.Context.SourceRevision || len(screen.Fields) > 20 {
			return errors.New("INVALID_SCREEN_OBSERVATION")
		}
		known := map[string]bool{}
		for _, field := range r.Context.GetInterfaceContext().GetFields() {
			known[field.Id] = true
		}
		seen := map[string]bool{}
		for _, field := range screen.Fields {
			if field == nil || !known[field.FieldId] || seen[field.FieldId] || utf8.RuneCountInString(field.Value) > 300 || utf8.RuneCountInString(field.Error) > 300 {
				return errors.New("INVALID_FIELD_OBSERVATION")
			}
			seen[field.FieldId] = true
		}
	}
	return nil
}
