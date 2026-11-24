package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func GRPCClient(ctx context.Context, method string, request, reply any, conn *grpc.ClientConn,
	invoke grpc.UnaryInvoker, options ...grpc.CallOption,
) error {
	ctx, span := otel.Tracer(scope).Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	started := time.Now()
	if parent, state := TraceHeaders(ctx); parent != "" {
		md, _ := metadata.FromOutgoingContext(ctx)
		if md == nil {
			md = make(metadata.MD, 2)
		}
		md.Set(traceparentHeader, parent)
		md.Delete(tracestateHeader)
		if state != "" {
			md.Set(tracestateHeader, state)
		}
		ctx = metadata.NewOutgoingContext(ctx, md)
	}
	err := invoke(ctx, method, request, reply, conn, options...)
	recordRPC(ctx, span, method, "grpc.client", started, err)
	return err
}

func GRPCServer(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		ctx = WithTraceHeaders(ctx, first(md.Get(traceparentHeader)), first(md.Get(tracestateHeader)))
	}
	ctx, span := otel.Tracer(scope).Start(ctx, info.FullMethod, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	started := time.Now()
	response, err := handler(ctx, request)
	recordRPC(ctx, span, info.FullMethod, "grpc.server", started, err)
	return response, err
}

func first(values []string) string {
	if len(values) == 1 {
		return values[0]
	}
	return ""
}

func recordRPC(ctx context.Context, span trace.Span, method, kind string, started time.Time, err error) {
	code := status.Code(err)
	span.SetAttributes(attribute.Int("rpc.grpc.status_code", int(code)), attribute.String("rpc.system", "grpc"))
	recordOperation(ctx, span, started, kind, method, err)
}
