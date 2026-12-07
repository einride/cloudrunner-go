package cloudotel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"cloud.google.com/go/pubsub/v2"
	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	gcppropagator "github.com/GoogleCloudPlatform/opentelemetry-operations-go/propagator" //nolint:staticcheck // SA1019: pending removal
	"go.einride.tech/cloudrunner/cloudpubsub"
	"go.einride.tech/cloudrunner/cloudstream"
	"go.einride.tech/cloudrunner/cloudzap" //nolint:staticcheck // SA1019: internal use of deprecated package pending removal
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap" //nolint:gomodguard // legacy zap dependency for trace middleware
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type TraceHook func(context.Context, trace.SpanContext) context.Context

// TraceMiddleware that ensures incoming traces are forwarded and included in logging.
type TraceMiddleware struct {
	// ProjectID of the project the service is running in.
	//
	// Deprecated: No longer used. As per https://docs.cloud.google.com/trace/docs/trace-log-integration
	// the preferred trace format is now just the trace ID, not projects/PROJECT_ID/traces/TRACE_ID.
	ProjectID string
	// TraceHook is an optional callback that gets called with the parsed trace context.
	//
	// Deprecated: The cloudslog.Handler automatically injects trace fields from the
	// OpenTelemetry span context, making custom trace hooks for log enrichment redundant.
	TraceHook TraceHook
	// EnablePubsubTracing, disabled by default, reads trace parent from Pub/Sub message attributes.
	EnablePubsubTracing bool
	// propagator is a opentelemetry trace propagator
	propagator propagation.TextMapPropagator
}

func NewTraceMiddleware() TraceMiddleware {
	propagator := propagation.NewCompositeTextMapPropagator(
		// TODO: Remove CloudTraceFormatPropagator. The x-cloud-trace-context header is
		// GCP-specific and legacy; GCP now sends the W3C traceparent header on all requests.
		// See https://cloud.google.com/trace/docs/trace-context
		//nolint:staticcheck // SA1019: pending removal
		gcppropagator.CloudTraceFormatPropagator{},
		propagation.TraceContext{},
		propagation.Baggage{},
	)
	return TraceMiddleware{
		TraceHook:  TraceIDHook,
		propagator: propagator,
	}
}

// GRPCServerUnaryInterceptor provides unary RPC middleware for gRPC servers.
//
// Deprecated: Use otelgrpc.NewServerHandler, which extracts the trace context and starts the server span, and
// cloudslog.Handler, which adds trace fields to log entries. This interceptor's own extraction never matches
// gRPC's lowercase metadata keys.
func (i *TraceMiddleware) GRPCServerUnaryInterceptor(
	ctx context.Context,
	req any,
	_ *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (resp any, err error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return handler(ctx, req)
	}
	carrier := propagation.HeaderCarrier(md)
	ctx = i.propagator.Extract(ctx, carrier)
	ctx = i.withLogTracing(ctx, trace.SpanContextFromContext(ctx))
	return handler(ctx, req)
}

// GRPCStreamServerInterceptor adds tracing metadata to streaming RPCs.
//
// Deprecated: Use otelgrpc.NewServerHandler, which extracts the trace context and starts the server span, and
// cloudslog.Handler, which adds trace fields to log entries. This interceptor's own extraction never matches
// gRPC's lowercase metadata keys.
func (i *TraceMiddleware) GRPCStreamServerInterceptor(
	srv any,
	ss grpc.ServerStream,
	_ *grpc.StreamServerInfo,
	handler grpc.StreamHandler,
) (err error) {
	md, ok := metadata.FromIncomingContext(ss.Context())
	if !ok {
		return handler(srv, ss)
	}
	ctx := ss.Context()
	carrier := propagation.HeaderCarrier(md)
	ctx = i.propagator.Extract(ctx, carrier)
	ctx = i.withLogTracing(ctx, trace.SpanContextFromContext(ctx))
	return handler(srv, cloudstream.NewContextualServerStream(ctx, ss))
}

// PubsubTraceExtractor is an HTTP middleware that extracts trace context from
// Pub/Sub push message attributes into the request context. For pull
// subscriptions, the google-cloud-go pubsub library handles this automatically
// in its iterator. For push subscriptions, the message arrives as an HTTP POST
// from GCP infrastructure, so we must extract the trace context ourselves.
//
// It uses pubsub.NewMessageCarrierFromPB to extract the googclient_traceparent
// attribute — the same carrier the pull subscriber uses internally.
//
// This middleware must run before otelhttp.NewHandler so that the span created
// by otelhttp becomes a child of the publisher's trace. The extracted trace
// context is injected as a W3C traceparent HTTP header so that otelhttp's
// propagator picks it up.
func (i *TraceMiddleware) PubsubTraceExtractor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if i.EnablePubsubTracing {
			ctx := propagatePubsubTracing(r.Context(), r)
			// Inject the pubsub trace as a W3C traceparent header so that
			// otelhttp's global propagator picks it up.
			propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(r.Header))
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

// HTTPServer provides middleware for HTTP servers.
// It reads the span context already extracted by otelhttp and wires it into
// structured logging. Must run after otelhttp.NewHandler in the middleware chain.
//
// Deprecated: It only feeds the deprecated TraceHook and the deprecated cloudzap context logger.
// cloudslog.Handler adds trace fields from the OpenTelemetry span context to log entries, so no
// middleware is needed.
func (i *TraceMiddleware) HTTPServer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := i.withLogTracing(r.Context(), trace.SpanContextFromContext(r.Context()))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (i *TraceMiddleware) withLogTracing(ctx context.Context, spanCtx trace.SpanContext) context.Context {
	if i.TraceHook != nil {
		ctx = i.TraceHook(ctx, spanCtx)
	}
	fields := make([]zap.Field, 0, 3)
	//nolint:staticcheck // SA1019: deprecated, pending removal
	fields = append(fields, cloudzap.Trace(spanCtx.TraceID().String()))
	if spanCtx.SpanID().String() != "" {
		//nolint:staticcheck // SA1019: deprecated, pending removal
		fields = append(fields, cloudzap.SpanID(spanCtx.SpanID().String()))
	}
	if spanCtx.IsSampled() {
		//nolint:staticcheck // SA1019: deprecated, pending removal
		fields = append(fields, cloudzap.TraceSampled(spanCtx.IsSampled()))
	}
	//nolint:staticcheck // SA1019: deprecated, pending removal
	return cloudzap.WithLoggerFields(ctx, fields...)
}

func propagatePubsubTracing(ctx context.Context, r *http.Request) context.Context {
	if r.Method != http.MethodPost {
		return ctx
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return ctx
	}
	// Replace the original request body, so it can be read again.
	r.Body = io.NopCloser(bytes.NewReader(body))
	pubsubPayload, err := tryUnmarshalAsPubsubPayload(body)
	if err != nil {
		return ctx
	}
	pubsubMessage := pubsubPayload.BuildPubSubMessage()
	ctx = injectTracingFromPubsubMsg(ctx, &pubsubMessage)
	return ctx
}

func tryUnmarshalAsPubsubPayload(body []byte) (cloudpubsub.Payload, error) {
	var payload cloudpubsub.Payload
	if err := json.Unmarshal(body, &payload); err != nil {
		return payload, err
	}
	if !payload.IsValid() {
		return payload, errors.New("not a pubsub payload")
	}
	return payload, nil
}

// injectTracingFromPubsubMsg extracts trace context from a Pub/Sub message
// using pubsub.NewMessageCarrierFromPB. The carrier maps the W3C traceparent
// key to the googclient_traceparent message attribute — the same mechanism the
// google-cloud-go pubsub library uses for pull subscriptions.
func injectTracingFromPubsubMsg(ctx context.Context, pubsubMessage *pubsubpb.PubsubMessage) context.Context {
	tc := propagation.TraceContext{}
	ctx = tc.Extract(ctx, pubsub.NewMessageCarrierFromPB(pubsubMessage))
	carrier := make(propagation.MapCarrier)
	tc.Inject(ctx, &carrier)
	return ctx
}
