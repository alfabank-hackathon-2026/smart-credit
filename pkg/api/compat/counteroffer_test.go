package compat

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"gopkg.in/yaml.v3"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func TestCounterofferExamplePreservesVersionHistoryAndFinalTerms(t *testing.T) {
	var e struct {
		Pending   partner.CounterofferReview        `json:"pending_review"`
		Returned  partner.CounterofferReview        `json:"returned_review"`
		Updated   partner.CounterofferReview        `json:"updated_review"`
		Final     partner.CounterofferReview        `json:"final_review"`
		Offer     common.Offer                      `json:"final_offer"`
		Approve   partner.CounterofferDecisionInput `json:"approve_request"`
		Return    partner.CounterofferDecisionInput `json:"return_request"`
		Command   json.RawMessage                   `json:"authorized_event"`
		Waiting   json.RawMessage                   `json:"waiting_public_state"`
		Published json.RawMessage                   `json:"final_public_state"`
		Blocked   []partner.CounterofferRoute       `json:"blocked_routes"`
	}
	readPartnerExample(t, "partner-counteroffer-review.json", &e)
	if e.Pending.Current.ProposalVersion != 1 || e.Returned.Version <= e.Pending.Version || e.Updated.Current.ProposalVersion != 2 || e.Final.Version <= e.Updated.Version {
		t.Fatal("proposal and review versions must advance independently")
	}
	if len(e.Final.Revisions) != 2 || len(e.Final.Decisions) != 2 || e.Final.Revisions[0].Status != "SUPERSEDED" || e.Final.Current.Status != "APPROVED" {
		t.Fatal("return, supersession and approval history must survive")
	}
	if e.Return.Comment == nil || strings.TrimSpace(*e.Return.Comment) == "" || e.Return.Action != "REQUEST_CHANGES" || e.Approve.Action != "APPROVE" || e.Approve.ProposalVersion != 2 {
		t.Fatal("decision examples must target explicit revisions, with return comment")
	}
	if e.Offer.Kind != "OFFER" || e.Offer.SourceCounteroffer == nil || e.Offer.SourceCounteroffer.NegotiationId != e.Final.Current.NegotiationId || e.Offer.SourceCounteroffer.ProposalVersion != 2 || e.Offer.SourceCounteroffer.DecisionId != e.Final.Decisions[1].DecisionId || e.Final.Current.FinalOfferId == nil || *e.Final.Current.FinalOfferId != e.Offer.Id {
		t.Fatal("final ordinary offer must be linked to the applied agent decision")
	}
	terms := e.Final.Current.ProposedTerms
	if e.Offer.Amount != terms.Amount || e.Offer.TermMonths != terms.TermMonths || e.Offer.RateBps != terms.RateBps || e.Offer.ProductId != terms.ProductId || e.Offer.ProductVersion != terms.ProductVersion || !reflect.DeepEqual(e.Offer.CreditTerms, &terms.CreditTerms) || !e.Offer.ExpiresAt.Equal(e.Final.Current.ExpiresAt) {
		t.Fatal("final offer must preserve all bank terms and original expiry without agency charges")
	}
	var command partnerpb.PartnerEvent
	if err := protojson.Unmarshal(e.Command, &command); err != nil {
		t.Fatal(err)
	}
	c := command.GetCounterofferDecisionAuthorized()
	if c == nil || c.ExpectedReviewVersion != e.Updated.Version || c.Decision.ProposalVersion != 2 || c.Decision.Result != partnerpb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_PENDING || c.Decision.GetFinalOfferId() != "" || c.ApplicationId != command.AggregateId {
		t.Fatal("authorised command is pending, not final offer issuance or borrower acceptance")
	}
	var waiting, published eventspb.ApplicationPublicStatePublished
	if err := protojson.Unmarshal(e.Waiting, &waiting); err != nil {
		t.Fatal(err)
	}
	if err := protojson.Unmarshal(e.Published, &published); err != nil {
		t.Fatal(err)
	}
	if waiting.Status != eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION || waiting.ActiveOffer != nil || waiting.StageLabel != "Условия согласовываются" {
		t.Fatal("waiting state must not expose intermediate acceptance")
	}
	if published.ActiveOffer == nil || published.ActiveOffer.Kind != commonpb.OfferKind_OFFER_KIND_OFFER || published.ActiveOffer.SourceCounteroffer == nil {
		t.Fatal("final public state must carry a linked ordinary offer")
	}
	for _, r := range e.Blocked {
		if r.Recipient != "BLOCKED" || r.BlockReason == nil || r.AssignedAgentId != nil {
			t.Fatal("blocked routing must not fall back to borrower or retain assignee")
		}
	}
}

func TestCounterofferSafeTypesCannotExposePrivateFields(t *testing.T) {
	forbidden := map[string]bool{"document_ids": true, "documents": true, "assessment": true, "assessment_json": true, "score": true, "scoring": true, "internal_comment": true, "payment_discipline": true, "provider_inn": true, "provider_name": true, "commission": true, "bonus": true, "credit_request": true}
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if forbidden[name] {
				t.Errorf("unsafe HTTP field %s.%s", typ, name)
			}
			walk(f.Type)
		}
	}
	walk(reflect.TypeFor[partner.CounterofferReview]())
	pbSeen := map[protoreflect.FullName]bool{}
	var walkPB func(protoreflect.MessageDescriptor)
	walkPB = func(d protoreflect.MessageDescriptor) {
		if pbSeen[d.FullName()] {
			return
		}
		pbSeen[d.FullName()] = true
		for i := 0; i < d.Fields().Len(); i++ {
			f := d.Fields().Get(i)
			if forbidden[string(f.Name())] {
				t.Errorf("unsafe protobuf field %s", f.FullName())
			}
			if f.Message() != nil {
				walkPB(f.Message())
			}
		}
	}
	walkPB((&partnerpb.CounterofferReview{}).ProtoReflect().Descriptor())
}

func TestCounterofferHTTPEnumsMatchProtobufAndKeepLegacyNumbers(t *testing.T) {
	raw, err := os.ReadFile("../../../api/partner-common.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Enum []string `yaml:"enum"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err = yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, prefix string
		enum         protoreflect.EnumDescriptor
	}{
		{"CounterofferStatus", "COUNTEROFFER_STATUS_", partnerpb.CounterofferStatus(0).Descriptor()},
		{"CounterofferAction", "COUNTEROFFER_ACTION_", partnerpb.CounterofferAction(0).Descriptor()},
		{"CounterofferDecisionResult", "COUNTEROFFER_DECISION_RESULT_", partnerpb.CounterofferDecisionResult(0).Descriptor()},
		{"CounterofferBlockReason", "COUNTEROFFER_BLOCK_REASON_", partnerpb.CounterofferBlockReason(0).Descriptor()},
	} {
		var values []string
		for i := 1; i < tc.enum.Values().Len(); i++ {
			values = append(values, strings.TrimPrefix(string(tc.enum.Values().Get(i).Name()), tc.prefix))
		}
		if !reflect.DeepEqual(doc.Components.Schemas[tc.name].Enum, values) {
			t.Errorf("HTTP/protobuf enum mismatch for %s", tc.name)
		}
	}
	if eventspb.ClientStatus_CLIENT_STATUS_CLOSED != 8 || eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION != 9 || commonpb.OfferKind_OFFER_KIND_COUNTER_OFFER != 2 {
		t.Fatal("legacy enum values must not change")
	}
	fields := (&partnerpb.PartnerEvent{}).ProtoReflect().Descriptor().Fields()
	for name, number := range map[protoreflect.Name]protoreflect.FieldNumber{"collection_routed": 22, "counteroffer_state_published": 23, "counteroffer_routed": 24, "counteroffer_decision_authorized": 25, "counteroffer_availability_changed": 26} {
		if fields.ByName(name) == nil || fields.ByName(name).Number() != number {
			t.Fatalf("unexpected payload tag for %s", name)
		}
	}
	offerFields := (&commonpb.Offer{}).ProtoReflect().Descriptor().Fields()
	if offerFields.ByName("credit_terms").Number() != 11 || offerFields.ByName("source_counteroffer").Number() != 12 {
		t.Fatal("offer protobuf fields were renumbered")
	}
}

func TestCounterofferPublicCommandHasNoAuthorityOrFinancialInput(t *testing.T) {
	typ := reflect.TypeFor[partner.CounterofferDecisionInput]()
	allowed := map[string]bool{"negotiation_id": true, "proposal_version": true, "action": true, "comment": true}
	for i := 0; i < typ.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if !allowed[name] {
			t.Fatalf("unexpected public decision field %s", name)
		}
	}
	// The closed HTTP schema also rejects unknown fields before any service runs.
	raw, err := os.ReadFile("../../../api/partner-common.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Additional bool           `yaml:"additionalProperties"`
				Properties map[string]any `yaml:"properties"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err = yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	schema := doc.Components.Schemas["CounterofferDecisionInput"]
	if schema.Additional || len(schema.Properties) != len(allowed) {
		t.Fatal("public command must be a closed four-field object")
	}
	for name := range schema.Properties {
		if !allowed[name] {
			t.Fatalf("unexpected public schema field %s", name)
		}
	}
	// Existing offers remain decodable without new provenance.
	var legacy commonpb.Offer
	if err = protojson.Unmarshal([]byte(`{"offer_id":"legacy","kind":"OFFER_KIND_COUNTER_OFFER"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.SourceCounteroffer != nil {
		t.Fatal("legacy direct offer unexpectedly acquired agency provenance")
	}
	// Generated JSON still omits optional new fields for existing HTTP offers.
	body, err := json.Marshal(common.Offer{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(body, []byte("source_counteroffer")) {
		t.Fatal("optional provenance changed legacy JSON")
	}
}

func TestCounterofferStreamExamplesAreScopedAndBlockedRouteOmitsTerms(t *testing.T) {
	var examples map[string]json.RawMessage
	readPartnerExample(t, "partner-counteroffer-review.json", &examples)
	for _, name := range []string{"bank_event", "routed_event", "blocked_routed_event", "availability_event", "authorized_event"} {
		t.Run(name, func(t *testing.T) {
			var e partnerpb.PartnerEvent
			if err := protojson.Unmarshal(examples[name], &e); err != nil {
				t.Fatal(err)
			}
			if e.EventId == "" || e.AggregateVersion < 1 || e.OccurredAt == nil || e.CorrelationId == "" {
				t.Fatal("missing durable event identity")
			}
			if s := e.GetCounterofferStatePublished(); s != nil {
				if s.Review.Current.ApplicationId != e.AggregateId || s.Review.Current.GetFinalOfferId() == "" {
					t.Fatal("bank snapshot must link application and final offer")
				}
			}
			if r := e.GetCounterofferRouted(); r != nil {
				if r.ApplicationId != e.AggregateId || r.CaseId == r.ApplicationId || r.PartnerId == "" {
					t.Fatal("routing must preserve agency attribution")
				}
				if r.Route.Recipient == partnerpb.CounterofferRoute_BLOCKED && (r.Review != nil || r.Route.BlockReason == partnerpb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_UNSPECIFIED) {
					t.Fatal("blocked route must carry reason but no proposal terms")
				}
				if r.Route.Recipient == partnerpb.CounterofferRoute_ASSIGNED_AGENT && (r.Review == nil || r.Route.GetAssignedAgentId() == "") {
					t.Fatal("active route requires the safe snapshot and current employee")
				}
			}
			if a := e.GetCounterofferAvailabilityChanged(); a != nil {
				if a.ApplicationId != e.AggregateId || !a.Available || a.GetAssignedAgentId() == "" {
					t.Fatal("availability must identify current assigned employee")
				}
			}
		})
	}
}
