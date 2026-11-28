package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantrpc"
	assistantpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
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
	connection, err := assistantrpc.Dial(target)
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

func (c *Client) Focus(ctx context.Context, candidates []string) (uint32, error) {
	if c == nil || c.rpc == nil {
		return 0, errors.New("assistant client is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	reply, err := c.rpc.SummarizeCase(ctx, &assistantpb.SummarizeCaseRequest{FocusCandidates: candidates})
	if err != nil {
		return 0, fmt.Errorf("summarize case RPC: %w", err)
	}
	index := reply.GetFocusIndex()
	if reply.GetModelVersion() != "qwen2.5:7b" || uint64(index) > uint64(len(candidates)) {
		return 0, nil
	}
	return index, nil
}

func (c *Client) Empathetic(ctx context.Context, outcome string) (bool, error) {
	if c == nil || c.rpc == nil {
		return false, errors.New("assistant client is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	reply, err := c.rpc.ExplainDecision(ctx, &assistantpb.ExplainDecisionRequest{Outcome: outcome})
	if err != nil {
		return false, fmt.Errorf("explain decision RPC: %w", err)
	}
	return outcome == "REJECT" && reply.GetModelVersion() == "qwen2.5:7b" &&
		reply.GetStyle() == assistantpb.DecisionStyle_DECISION_STYLE_EMPATHETIC, nil
}
