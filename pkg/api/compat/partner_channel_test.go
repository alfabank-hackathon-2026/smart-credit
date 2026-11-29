package compat

import (
	"encoding/json"
	"os"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func readPartnerExample(t *testing.T, name string, dst any) {
	t.Helper()
	data, err := os.ReadFile("../../../api/examples/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateIntakeCrossesBankBoundary(t *testing.T) {
	var example struct {
		Dossier      partner.Dossier         `json:"dossier"`
		Confirmation partner.ReviewDecision  `json:"borrower_confirmation"`
		Intake       json.RawMessage         `json:"intake_submitted"`
		Agent        partner.AgentCollection `json:"agent_view_on_request"`
		Bank         partner.BankCollection  `json:"bank_view_after_private_answers"`
		Omitted      partner.DossierDraft    `json:"draft_without_list"`
		Empty        partner.DossierDraft    `json:"draft_with_empty_list"`
	}
	readPartnerExample(t, "partner-intake.json", &example)
	var intake partnerpb.PartnerIntakeSubmitted
	if err := protojson.Unmarshal(example.Intake, &intake); err != nil {
		t.Fatal(err)
	}
	if example.Omitted.RequestFromClient != nil || example.Empty.RequestFromClient == nil || len(*example.Empty.RequestFromClient) != 0 {
		t.Fatal("expected examples for both omitted and explicitly empty lists")
	}
	direct := example.Dossier.Draft.RequestFromClient
	if direct == nil || len(*direct) != 2 || len(intake.RequestFromClient) != len(*direct) || len(example.Bank.RequestFromClient) != len(*direct) {
		t.Fatal("expected two direct requirements in the sealed dossier, intake event and bank view")
	}
	if len(intake.SuppliedDocuments) != 1 || len(example.Dossier.Documents) != 1 || intake.SuppliedDocuments[0].DocumentId != example.Dossier.Documents[0].Id.String() {
		t.Fatal("supplied document must travel alongside the list")
	}
	if len(example.Agent.Tasks) != 1 || example.Confirmation.AgentAllowedItems == nil || len(*example.Confirmation.AgentAllowedItems) != 1 || example.Agent.Tasks[0].Item.RequirementId != (*example.Confirmation.AgentAllowedItems)[0] {
		t.Fatal("agent must see only the delegated task")
	}
	for i, item := range *direct {
		if string(item.RequirementId) != intake.RequestFromClient[i].RequirementId || item.RequirementId != example.Bank.RequestFromClient[i].RequirementId || item.RequirementId == example.Agent.Tasks[0].Item.RequirementId {
			t.Fatalf("incorrect recipient for requirement %s", item.RequirementId)
		}
	}
}

func TestPartnerCommissionExampleReconciles(t *testing.T) {
	var example struct {
		LegacyPayout partner.Payout `json:"confirmed_payout"`
		V2           struct {
			Qualification json.RawMessage       `json:"acquisition_qualified"`
			Tariff        partner.Tariff        `json:"tariff"`
			Entries       []partner.WalletEntry `json:"entries"`
			Statement     partner.Statement     `json:"paid_statement"`
			Payout        partner.Payout        `json:"confirmed_payout"`
		} `json:"v2_alternative"`
	}
	readPartnerExample(t, "partner-credit-line.json", &example)
	v2 := example.V2
	var qualification partnerpb.AcquisitionQualified
	if err := protojson.Unmarshal(v2.Qualification, &qualification); err != nil {
		t.Fatal(err)
	}
	if !qualification.EligibleForNewCustomerBonus || v2.Tariff.RateBps != 110 || len(v2.Entries) != 3 {
		t.Fatal("expected an eligible new company, increased rate and three entries")
	}
	var total int64
	bonuses := 0
	for _, entry := range v2.Entries {
		if entry.PostingId == nil || entry.ApplicationId.String() != qualification.ApplicationId {
			t.Fatal("entry missing bank attribution")
		}
		switch entry.Kind {
		case partner.ACCRUAL:
			if entry.BasisAmount == nil || entry.Amount.AmountKopecks != entry.BasisAmount.AmountKopecks*int64(v2.Tariff.RateBps)/10000 {
				t.Fatal("incorrect commission on disbursement")
			}
		case partner.NEWCUSTOMERBONUS:
			bonuses++
			if entry.Amount.AmountKopecks != 200000 {
				t.Fatal("incorrect acquisition bonus")
			}
		default:
			t.Fatalf("unexpected example entry %s", entry.Kind)
		}
		total += entry.Amount.AmountKopecks
	}
	if bonuses != 1 || total != 750000 || total != v2.Statement.Total.AmountKopecks || total != v2.Payout.Amount.AmountKopecks || example.LegacyPayout.Amount.AmountKopecks != 500000 {
		t.Fatal("example ledger, statement and payout must reconcile for each tariff")
	}
}
