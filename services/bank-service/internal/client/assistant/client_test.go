package assistant

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"

	assistantpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

type rpcStub struct {
	request            *assistantpb.SummarizeCaseRequest
	explanationRequest *assistantpb.ExplainDecisionRequest
	deadline           time.Time
	response           *assistantpb.TextResponse
	err                error
}

func (s *rpcStub) ExplainDecision(ctx context.Context, request *assistantpb.ExplainDecisionRequest, _ ...grpc.CallOption) (*assistantpb.TextResponse, error) {
	s.explanationRequest = request
	s.deadline, _ = ctx.Deadline()
	return s.response, s.err
}

func (s *rpcStub) SummarizeCase(ctx context.Context, request *assistantpb.SummarizeCaseRequest, _ ...grpc.CallOption) (*assistantpb.TextResponse, error) {
	s.request = request
	s.deadline, _ = ctx.Deadline()
	return s.response, s.err
}

func TestFocusAcceptsOnlyBoundedSelectionAndPreservesTimeout(t *testing.T) {
	rpc := &rpcStub{}
	client := New(rpc)
	client.timeout = 20 * time.Second
	candidates := []string{"Продукт", "Этап"}
	for _, tc := range []struct {
		reply *assistantpb.TextResponse
		want  uint32
	}{
		{nil, 0},
		{&assistantpb.TextResponse{Text: "Legacy text", ModelVersion: "qwen2.5:7b"}, 0},
		{&assistantpb.TextResponse{Selection: &assistantpb.TextResponse_FocusIndex{FocusIndex: 2}, ModelVersion: "qwen2.5:7b"}, 2},
		{&assistantpb.TextResponse{Selection: &assistantpb.TextResponse_FocusIndex{FocusIndex: 3}, ModelVersion: "qwen2.5:7b"}, 0},
		{&assistantpb.TextResponse{Selection: &assistantpb.TextResponse_FocusIndex{FocusIndex: 2}, ModelVersion: "template"}, 0},
	} {
		rpc.response = tc.reply
		before := time.Now()
		focus, err := client.Focus(t.Context(), candidates)
		if err != nil || focus != tc.want || rpc.request.GetApplicationId() != "" || len(rpc.request.GetFocusCandidates()) != 2 {
			t.Fatalf("focus=%d err=%v", focus, err)
		}
		if rpc.deadline.Before(before.Add(19*time.Second)) || rpc.deadline.After(before.Add(21*time.Second)) {
			t.Fatal("incorrect deadline")
		}
	}
	rpc.err = errors.New("unavailable")
	if _, err := client.Focus(t.Context(), candidates); err == nil {
		t.Fatal("expected RPC error")
	}
}

func TestDecisionSendsOnlyOutcomeAndAcceptsStyleOnlyForRejection(t *testing.T) {
	rpc := &rpcStub{response: &assistantpb.TextResponse{Text: "Unused legacy prose", ModelVersion: "qwen2.5:7b", Selection: &assistantpb.TextResponse_Style{Style: assistantpb.DecisionStyle_DECISION_STYLE_EMPATHETIC}}}
	for _, outcome := range []string{"APPROVE", "COUNTER", "REJECT"} {
		empathetic, err := New(rpc).Empathetic(t.Context(), outcome)
		if err != nil || empathetic != (outcome == "REJECT") || rpc.explanationRequest.Outcome != outcome ||
			rpc.explanationRequest.GetAnalystPublicReason() != "" || rpc.explanationRequest.SelectedOffer != nil ||
			rpc.explanationRequest.ApplicationId != "" || rpc.explanationRequest.ProductName != "" {
			t.Fatalf("unexpected request or style for %s", outcome)
		}
	}
	rpc.response = &assistantpb.TextResponse{Text: "Legacy text"}
	if empathetic, err := New(rpc).Empathetic(t.Context(), "REJECT"); err != nil || empathetic {
		t.Fatal("old RPC must select neutral tone")
	}
}
