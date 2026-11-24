package assistant

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	assistantpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/decide"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/summary"
)

const defaultRequestTimeout = 5 * time.Second

type RPC interface {
	SummarizeCase(context.Context, *assistantpb.SummarizeCaseRequest, ...grpc.CallOption) (*assistantpb.TextResponse, error)
	ExplainDecision(context.Context, *assistantpb.ExplainDecisionRequest, ...grpc.CallOption) (*assistantpb.TextResponse, error)
}

type Client struct {
	rpc        RPC
	connection *grpc.ClientConn
	timeout    time.Duration
}

func New(rpc RPC) *Client {
	return &Client{rpc: rpc, timeout: defaultRequestTimeout}
}

func Dial(target string, timeout time.Duration) (*Client, error) {
	if strings.TrimSpace(target) == "" {
		return nil, errors.New("assistant target is required")
	}
	if timeout <= 0 {
		return nil, errors.New("assistant timeout must be positive")
	}
	connection, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(telemetry.GRPCClient))
	if err != nil {
		return nil, fmt.Errorf("create assistant connection: %w", err)
	}
	return &Client{rpc: assistantpb.NewAssistantServiceClient(connection), connection: connection, timeout: timeout}, nil
}

func (c *Client) Close() error {
	if c == nil || c.connection == nil {
		return nil
	}
	return c.connection.Close()
}

func (c *Client) Summarize(ctx context.Context, facts summary.Facts) (string, string, error) {
	if c == nil || c.rpc == nil {
		return "", "", errors.New("assistant client is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	response, err := c.rpc.SummarizeCase(ctx, &assistantpb.SummarizeCaseRequest{
		ApplicationId: facts.ApplicationID, ProductName: facts.ProductName,
		Purpose: facts.Purpose, Grade: facts.Grade,
		ReasonCodes: facts.ReasonCodes, TriggeredRuleCodes: facts.TriggeredRuleCodes,
		Status: facts.Status, StatusDescription: facts.StatusDescription,
		PurposeDescription: facts.PurposeDescription,
		ReasonFacts:        protoFacts(facts.ReasonFacts),
		TriggeredRuleFacts: protoFacts(facts.RuleFacts),
	})
	if err != nil {
		return "", "", fmt.Errorf("summarize case RPC: %w", err)
	}
	if response == nil || strings.TrimSpace(response.GetText()) == "" {
		return "", "", errors.New("assistant returned empty summary")
	}
	source := "assistant"
	if response.GetModelVersion() == "" || response.GetModelVersion() == "template" {
		source = "template"
	}
	return response.GetText(), source, nil
}

func (c *Client) Explain(ctx context.Context, facts decide.Facts) (string, error) {
	if c == nil || c.rpc == nil {
		return "", errors.New("assistant client is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	request := &assistantpb.ExplainDecisionRequest{
		ApplicationId:       facts.ApplicationID,
		Outcome:             facts.Outcome,
		ProductName:         facts.ProductName,
		AnalystPublicReason: facts.PublicReason,
	}
	if facts.Offer != nil {
		term, rate := facts.Offer.TermMonths, facts.Offer.RateBPS
		if term < 0 || term > math.MaxInt32 || rate < 0 || rate > math.MaxInt32 {
			return "", errors.New("assistant offer terms are outside the supported range")
		}
		request.SelectedOffer = &assistantpb.DecisionOffer{
			ProductName:   facts.Offer.ProductName,
			AmountKopecks: facts.Offer.AmountKopecks,
			TermMonths:    int32(term),
			RateBps:       int32(rate),
		}
	}
	response, err := c.rpc.ExplainDecision(ctx, request)
	if err != nil {
		return "", fmt.Errorf("explain decision RPC: %w", err)
	}
	if response == nil || strings.TrimSpace(response.GetText()) == "" {
		return "", errors.New("assistant returned empty explanation")
	}
	return response.GetText(), nil
}

func protoFacts(facts []summary.DescribedCode) []*assistantpb.SummaryFact {
	result := make([]*assistantpb.SummaryFact, 0, len(facts))
	for _, fact := range facts {
		result = append(result, &assistantpb.SummaryFact{Code: fact.Code, Description: fact.Description})
	}
	return result
}
