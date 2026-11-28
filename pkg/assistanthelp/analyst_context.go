package assistanthelp

import (
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func addAnalystContext(c *pb.HelpContext, v View, now time.Time) {
	if c.Audience != pb.Audience_AUDIENCE_ANALYST {
		return
	}
	add := func(id, target, text string) {
		evidence := "e:" + id
		c.Evidence = append(c.Evidence, &pb.Evidence{Id: evidence, Kind: pb.EvidenceKind_EVIDENCE_KIND_CALCULATION, SourceRef: "assessment:" + c.GetCalculationId(), Label: "Банковский расчёт", ObservedAt: timestamppb.New(now), State: pb.EvidenceState_EVIDENCE_STATE_PROVIDED})
		c.Statements = append(c.Statements, &pb.Statement{Id: id, TargetId: target, Topic: pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY, Priority: 90, EvidenceIds: []string{evidence}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: text}, {Id: variantDetailed, Text: text}}})
	}
	if len(v.OriginalFailureCodes) > 0 {
		labels := map[string]string{"BASE_CASH_GAP": "денежного потока не хватает в базовом сценарии", "STRESS_CASH_GAP": "денежного потока не хватает в стресс-сценарии", "BASE_COVERAGE_BELOW_MINIMUM": "покрытие платежей денежным потоком ниже банковского минимума в базовом сценарии", "STRESS_COVERAGE_BELOW_MINIMUM": "покрытие платежей денежным потоком ниже банковского минимума в стресс-сценарии", "BASE_FORECAST_TOO_SHORT": "не хватает периодов прогноза для базового сценария", "STRESS_FORECAST_TOO_SHORT": "не хватает периодов прогноза для стресс-сценария", "PREFERRED_PAYMENT_EXCEEDED": "платёж выше подтверждённого ограничения клиента", "PREFERRED_TERM_EXCEEDED": "срок больше подтверждённого ограничения клиента", "BELOW_USEFUL_AMOUNT": "сумма ниже минимально полезной для клиента", "PRODUCT_RANGE": "условия вне допустимого диапазона продукта", "PRODUCT_UNAVAILABLE": "продукт недоступен для указанной цели", "RATE_NOT_ALLOWED": "ставка не соответствует банковскому расчёту"}
		reasons := []string{}
		for _, code := range v.OriginalFailureCodes {
			label, ok := labels[code]
			if !ok {
				label = "причина требует ручного разбора; описание в справочнике отсутствует"
			}
			reasons = append(reasons, label)
		}
		c.Targets = append(c.Targets, &pb.Target{Id: "original-failures", Kind: pb.TargetKind_TARGET_KIND_FACTOR, Label: "Почему исходные условия не проходят"})
		add("s:original-failures", "original-failures", "Исходные условия не проходят: "+strings.Join(reasons, "; ")+". Это причины исходного расчёта; альтернативы проверяются отдельно.")
	}
	if v.Public == nil {
		return
	}
	for _, option := range v.Public.Candidates {
		text := ""
		for _, scenario := range []struct {
			name     string
			rows     []assessment.CashMonth
			coverage int
		}{{"Базовый", option.Base, option.BaseCoverageBPS}, {"Стресс", option.Stress, option.StressCoverageBPS}} {
			if len(scenario.rows) == 0 {
				text += scenario.name + ": расчёт не передан; вывод о запасе прочности неизвестен. "
				continue
			}
			minimum := scenario.rows[0].ClosingCashKopecks
			for _, row := range scenario.rows {
				minimum = min(minimum, row.ClosingCashKopecks)
			}
			text += fmt.Sprintf("%s: минимальный остаток денег после платежей %s руб.; минимальное покрытие платежей денежным потоком %s. ", scenario.name, money(minimum), percent(int64(scenario.coverage)))
		}
		text += "Это расчётные сценарии, а не подтверждённые будущие поступления. Банковская допустимость не подтверждает достаточность суммы для задачи клиента."
		id := "s:stress:" + option.ID
		add(id, option.ID, text)
		for _, statement := range c.Statements {
			if statement.Topic == pb.StatementTopic_STATEMENT_TOPIC_OPTION && statement.TargetId == option.ID {
				statement.CompanionIds = append(statement.CompanionIds, id)
			}
		}
	}
}

func addFinancialQuotes(c *pb.HelpContext, quotes []FinancialQuote, now time.Time) {
	if c.Audience != pb.Audience_AUDIENCE_ANALYST {
		return
	}
	for _, q := range quotes {
		var terms []string
		if q.Rate != nil {
			terms = append(terms, fmt.Sprintf("ставка %s годовых", percent(*q.Rate)))
		}
		if q.Amount != nil {
			terms = append(terms, fmt.Sprintf("сумма %s руб.", money(*q.Amount)))
		}
		if q.Term != nil {
			terms = append(terms, fmt.Sprintf("срок %d мес.", *q.Term))
		}
		if q.Payment != nil {
			terms = append(terms, fmt.Sprintf("платёж %s руб.", money(*q.Payment)))
		}
		if len(terms) == 0 {
			continue
		}
		label, prefix, source := "Расчётный вариант", "Предварительный расчёт", "calculation:"
		if q.Final {
			label, prefix, source = "Актуальная оферта", "Предложение банка", "offer:"
		}
		if q.ValidUntil.Before(c.ValidUntil.AsTime()) {
			c.ValidUntil = timestamppb.New(q.ValidUntil)
		}
		target := "quote:" + q.ID
		eid := "e:" + target
		message := fmt.Sprintf("%s «%s»: %s.", prefix, q.Label, strings.Join(terms, ", "))
		c.Targets = append(c.Targets, &pb.Target{Id: target, Label: label, Kind: pb.TargetKind_TARGET_KIND_OPTION})
		c.Evidence = append(c.Evidence, &pb.Evidence{Id: eid, Kind: pb.EvidenceKind_EVIDENCE_KIND_CALCULATION, SourceRef: source + q.ID, Label: label, ObservedAt: timestamppb.New(now), State: pb.EvidenceState_EVIDENCE_STATE_PROVIDED})
		c.Statements = append(c.Statements, &pb.Statement{Id: "s:" + target, TargetId: target, Topic: pb.StatementTopic_STATEMENT_TOPIC_OPTION, Priority: 70, EvidenceIds: []string{eid}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: message}, {Id: variantDetailed, Text: message}}})
	}
}
