package counteroffer

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func TestAuthorizedCommentMatchesPublicContract(t *testing.T) {
	current := &pb.CounterofferRevision{ApplicationId: uuid.NewString(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(), NegotiationId: uuid.NewString(), ProposalVersion: 1}
	review := &pb.CounterofferReview{Current: current, Version: 1}
	command := &pb.CounterofferDecisionAuthorized{ApplicationId: current.ApplicationId, CaseId: current.CaseId, PartnerId: current.PartnerId, AssignmentId: uuid.NewString(), GrantId: uuid.NewString(), GrantVersion: 1, AccessRevision: 1, ExpectedReviewVersion: 1, Decision: &pb.CounterofferDecision{DecisionId: uuid.NewString(), AgentId: uuid.NewString(), NegotiationId: current.NegotiationId, ProposalVersion: 1, DecidedAt: timestamppb.Now(), Result: pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_PENDING, Action: pb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE}}
	for _, tc := range []struct {
		name, comment          string
		present, changes, want bool
	}{
		{name: "absent approval comment", want: true},
		{name: "1000 unicode characters", comment: strings.Repeat("я", 1000), present: true, changes: true, want: true},
		{name: "1001 unicode characters", comment: strings.Repeat("я", 1001), present: true},
		{name: "empty optional comment", present: true},
		{name: "blank return", comment: "   ", present: true, changes: true},
		{name: "return without comment", changes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := proto.Clone(command).(*pb.CounterofferDecisionAuthorized)
			if tc.present {
				c.Decision.Comment = &tc.comment
			}
			if tc.changes {
				c.Decision.Action = pb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES
			}
			if got := validCommand(review, c); got != tc.want {
				t.Fatalf("valid=%t want=%t", got, tc.want)
			}
		})
	}
}
