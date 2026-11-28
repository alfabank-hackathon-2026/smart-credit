package assistanthelp

import (
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func addPurchaseContext(c *pb.HelpContext, v View, now time.Time) {
	if v.Preferences == nil {
		return
	}
	n := v.Preferences.PurchaseNeed
	text := "Потребность закупки, собственные средства и возможность закупки по этапам не подтверждены. Уточните их перед выводом о достаточности финансирования."
	if n != nil && assessment.ValidatePurchaseNeed(n) == nil && n.Confirmed {
		mode := "всё требуется одновременно"
		if n.Mode == "STAGED" {
			mode = "закупка по этапам подтверждена"
		}
		text = fmt.Sprintf("Клиент подтвердил: вся закупка %s руб.; обязательно сейчас %s руб.; собственные средства %s руб.; %s.", money(n.TotalKopecks), money(*n.RequiredNowKopecks), money(*n.OwnFundsKopecks), mode)
		if o := c.CurrentOffer; o != nil && o.FinancingMode == financingSingle {
			if coverage, err := assessment.PurchaseCoverageFor(o.AmountKopecks, n); err == nil {
				text += fmt.Sprintf(" По актуальной оферте дефицит первого этапа %s руб.; всей закупки %s руб.", money(coverage.FirstGapKopecks), money(coverage.TotalGapKopecks))
			}
		}
	}
	if o := c.CurrentOffer; o != nil && o.FinancingMode != financingSingle {
		text += " Покрытие закупки по лимиту не рассчитано: сначала подтвердите сумму и дату фактической выдачи. Лимит не означает наличие всей суммы сейчас."
	}
	c.Targets = append(c.Targets, &pb.Target{Id: "purchase-need", Kind: pb.TargetKind_TARGET_KIND_FACTOR, Label: "Потребность бизнеса"})
	c.Evidence = append(c.Evidence, &pb.Evidence{Id: evidencePurchaseNeed, Kind: pb.EvidenceKind_EVIDENCE_KIND_PROFILE, SourceRef: "assessment-input:" + v.Revision, Label: "Подтверждение потребности", ObservedAt: timestamppb.New(now), State: pb.EvidenceState_EVIDENCE_STATE_DECLARED})
	c.Statements = append(c.Statements, &pb.Statement{Id: "s:purchase-need", TargetId: "purchase-need", Topic: pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY, Priority: 90, EvidenceIds: []string{evidencePurchaseNeed}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: text}, {Id: variantDetailed, Text: text}}})
	parents := append([]*pb.Statement(nil), c.Statements...)
	for _, parent := range parents {
		if parent.Topic != pb.StatementTopic_STATEMENT_TOPIC_OPTION && parent.Id != statementCurrentOffer {
			continue
		}
		topic := pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY
		if parent.Id == statementCurrentOffer {
			topic = pb.StatementTopic_STATEMENT_TOPIC_DECISION
		}
		scoped := text
		if n != nil && n.Confirmed && assessment.ValidatePurchaseNeed(n) == nil && v.Public != nil && parent.Topic == pb.StatementTopic_STATEMENT_TOPIC_OPTION {
			for _, candidate := range v.Public.Candidates {
				if candidate.ID != parent.TargetId {
					continue
				}
				if coverage, err := assessment.PurchaseCoverageFor(candidate.Schedule.AmountKopecks, n); err == nil {
					scoped = fmt.Sprintf("Клиент подтвердил закупку %s руб., обязательные расходы сейчас %s руб., собственные средства %s руб. Для варианта «%s» на %s руб. дефицит сейчас %s руб., всей закупки %s руб. ", money(n.TotalKopecks), money(*n.RequiredNowKopecks), money(*n.OwnFundsKopecks), candidate.ProductName, money(candidate.Schedule.AmountKopecks), money(coverage.FirstGapKopecks), money(coverage.TotalGapKopecks))
					if n.Mode == "STAGED" {
						scoped += "Закупка по этапам подтверждена."
					} else {
						scoped += "Всё требуется одновременно."
					}
				}
			}
		}
		id := "s:coverage:" + parent.TargetId
		parent.CompanionIds = append(parent.CompanionIds, id)
		c.Statements = append(c.Statements, &pb.Statement{Id: id, TargetId: parent.TargetId, Topic: topic, Priority: 90, EvidenceIds: []string{evidencePurchaseNeed}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: scoped}, {Id: variantDetailed, Text: scoped}}})
	}
}
