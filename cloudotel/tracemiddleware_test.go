package cloudotel

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"testing"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
	"gotest.tools/v3/assert"
)

func TestPropagatePubSubTracing(t *testing.T) {
	t.Run("valid pubsub payload", func(t *testing.T) {
		// arrange
		ctx := context.Background()
		payload := `{
			"subscription": "projects/test-project/subscriptions/test-sub",
			"message": {
				"attributes": {
					"googclient_traceparent": "00-161d8104e1e09a3e3a4d80129acbfe30-75a8fe4fee0c65b8-00"
				},
				"data": "data",
				"messageId": "12345",
				"publishTime": "2025-03-24T12:34:56Z"
			},
			"deliveryAttempt": "5"
		}`
		req := &http.Request{
			Method: http.MethodPost,
			Body:   newReadCloser(payload),
		}

		// act
		ctx = propagatePubsubTracing(ctx, req)

		// assert
		actualTraceContext := extractTraceContext(ctx)
		expectedTraceContext := `{"traceparent":"00-161d8104e1e09a3e3a4d80129acbfe30-75a8fe4fee0c65b8-00"}`
		assert.Equal(t, expectedTraceContext, actualTraceContext)

		actualPayload, err := io.ReadAll(req.Body)
		assert.NilError(t, err)
		assert.DeepEqual(t, string(actualPayload), payload)
	})

	t.Run("non pubsub payload", func(t *testing.T) {
		// arrange
		ctx := context.Background()
		payload := `{"user": "test-user", "action": "login"}`
		req := &http.Request{
			Method: http.MethodPost,
			Body:   newReadCloser(payload),
		}

		// act
		ctx = propagatePubsubTracing(ctx, req)

		// assert
		actualTraceContext := extractTraceContext(ctx)
		assert.Equal(t, "{}", actualTraceContext)

		actualPayload, err := io.ReadAll(req.Body)
		assert.NilError(t, err)
		assert.DeepEqual(t, string(actualPayload), payload)
	})

	t.Run("invalid payload", func(t *testing.T) {
		// arrange
		ctx := context.Background()
		payload := `"message":{"messageId":12345,data":"data","attributes":{"key""value"}}`
		req := &http.Request{
			Method: http.MethodPost,
			Body:   newReadCloser(payload),
		}

		// act
		ctx = propagatePubsubTracing(ctx, req)

		// assert
		actualTraceContext := extractTraceContext(ctx)
		assert.Equal(t, "{}", actualTraceContext)

		actualPayload, err := io.ReadAll(req.Body)
		assert.NilError(t, err)
		assert.DeepEqual(t, string(actualPayload), payload)
	})
}

func TestPubsubTraceExtractor(t *testing.T) {
	t.Parallel()
	pubsubPayload := `{
		"subscription": "projects/test-project/subscriptions/test-sub",
		"message": {
			"attributes": {
				"googclient_traceparent": "00-161d8104e1e09a3e3a4d80129acbfe30-75a8fe4fee0c65b8-00"
			},
			"data": "data",
			"messageId": "12345",
			"publishTime": "2025-03-24T12:34:56Z"
		}
	}`
	nonPubsubPayload := `{"action": "login"}`

	tests := []struct {
		name                  string
		enablePubsubTracing   bool
		body                  string
		wantTraceContext      string
		wantTraceparentHeader string
		wantBodyPassedThrough bool
	}{
		{
			name:                  "pubsub message extracts trace context and sets traceparent header",
			enablePubsubTracing:   true,
			body:                  pubsubPayload,
			wantTraceContext:      `{"traceparent":"00-161d8104e1e09a3e3a4d80129acbfe30-75a8fe4fee0c65b8-00"}`,
			wantTraceparentHeader: "00-161d8104e1e09a3e3a4d80129acbfe30-75a8fe4fee0c65b8-00",
		},
		{
			name:                  "no-op when disabled",
			enablePubsubTracing:   false,
			body:                  pubsubPayload,
			wantTraceContext:      "{}",
			wantTraceparentHeader: "",
		},
		{
			name:                  "non-pubsub request passes through unchanged",
			enablePubsubTracing:   true,
			body:                  nonPubsubPayload,
			wantTraceContext:      "{}",
			wantTraceparentHeader: "",
			wantBodyPassedThrough: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// arrange
			middleware := TraceMiddleware{EnablePubsubTracing: tc.enablePubsubTracing}
			var gotTraceContext, gotTraceparentHeader, gotBody string
			inner := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				gotTraceContext = extractTraceContext(r.Context())
				gotTraceparentHeader = r.Header.Get("Traceparent")
				if tc.wantBodyPassedThrough {
					b, _ := io.ReadAll(r.Body)
					gotBody = string(b)
				}
			})
			handler := middleware.PubsubTraceExtractor(inner)
			req, err := http.NewRequestWithContext(
				context.Background(),
				http.MethodPost,
				"/pubsub/handler",
				newReadCloser(tc.body),
			)
			assert.NilError(t, err)

			// act
			handler.ServeHTTP(nil, req)

			// assert
			assert.Equal(t, tc.wantTraceContext, gotTraceContext)
			assert.Equal(t, tc.wantTraceparentHeader, gotTraceparentHeader)
			if tc.wantBodyPassedThrough {
				assert.Equal(t, tc.body, gotBody)
			}
		})
	}
}

func TestTraceMiddleware_GRPCServerInterceptors(t *testing.T) {
	t.Parallel()
	const traceparent = "00-161d8104e1e09a3e3a4d80129acbfe30-75a8fe4fee0c65b8-01"
	traceID := trace.TraceID{
		0x16, 0x1d, 0x81, 0x04, 0xe1, 0xe0, 0x9a, 0x3e, 0x3a, 0x4d, 0x80, 0x12, 0x9a, 0xcb, 0xfe, 0x30,
	}
	serverSpanID := trace.SpanID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	serverSpanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     serverSpanID,
		TraceFlags: trace.FlagsSampled,
	})
	for _, tt := range []struct {
		name string
		call func(context.Context, healthpb.HealthClient) error
		want grpcSpanContexts
	}{
		{
			name: "unary",
			call: func(ctx context.Context, client healthpb.HealthClient) error {
				_, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
				return err
			},
			want: grpcSpanContexts{
				Handler: serverSpanContext,
				Server:  serverSpanContext,
			},
		},
		{
			name: "stream",
			call: func(ctx context.Context, client healthpb.HealthClient) error {
				stream, err := client.Watch(ctx, &healthpb.HealthCheckRequest{})
				if err != nil {
					return err
				}
				_, err = stream.Recv()
				return err
			},
			want: grpcSpanContexts{
				Handler: serverSpanContext,
				Server:  serverSpanContext,
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// arrange
			recorder := tracetest.NewSpanRecorder()
			tracerProvider := sdktrace.NewTracerProvider(
				sdktrace.WithSpanProcessor(recorder),
				sdktrace.WithIDGenerator(fixedSpanIDGenerator{spanID: serverSpanID}),
			)
			t.Cleanup(func() { _ = tracerProvider.Shutdown(context.Background()) })
			server := &spanContextHealthServer{spanContexts: make(chan trace.SpanContext, 1)}
			client := newTraceMiddlewareHealthClient(t, tracerProvider, server)
			ctx := metadata.AppendToOutgoingContext(t.Context(), "traceparent", traceparent)

			// act
			err := tt.call(ctx, client)

			// assert
			assert.NilError(t, err)
			started := recorder.Started()
			assert.Equal(t, len(started), 1)
			got := grpcSpanContexts{
				Handler: <-server.spanContexts,
				Server:  started[0].SpanContext(),
			}
			assert.DeepEqual(t, got, tt.want)
		})
	}
}

type grpcSpanContexts struct {
	Handler trace.SpanContext
	Server  trace.SpanContext
}

type fixedSpanIDGenerator struct {
	spanID trace.SpanID
}

func (g fixedSpanIDGenerator) NewIDs(context.Context) (trace.TraceID, trace.SpanID) {
	return trace.TraceID{0x01}, g.spanID
}

func (g fixedSpanIDGenerator) NewSpanID(context.Context, trace.TraceID) trace.SpanID {
	return g.spanID
}

type spanContextHealthServer struct {
	healthpb.UnimplementedHealthServer
	spanContexts chan trace.SpanContext
}

func (s *spanContextHealthServer) Check(
	ctx context.Context,
	_ *healthpb.HealthCheckRequest,
) (*healthpb.HealthCheckResponse, error) {
	s.spanContexts <- trace.SpanContextFromContext(ctx)
	return &healthpb.HealthCheckResponse{}, nil
}

func (s *spanContextHealthServer) Watch(
	_ *healthpb.HealthCheckRequest,
	stream grpc.ServerStreamingServer[healthpb.HealthCheckResponse],
) error {
	s.spanContexts <- trace.SpanContextFromContext(stream.Context())
	return stream.Send(&healthpb.HealthCheckResponse{})
}

// newTraceMiddlewareHealthClient serves server behind otelgrpc and the TraceMiddleware interceptors, chained as in
// cloudrunner.NewGRPCServer.
func newTraceMiddlewareHealthClient(
	t *testing.T,
	tracerProvider trace.TracerProvider,
	server healthpb.HealthServer,
) healthpb.HealthClient {
	t.Helper()
	middleware := NewTraceMiddleware()
	grpcServer := grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler(
			otelgrpc.WithTracerProvider(tracerProvider),
			otelgrpc.WithPropagators(propagation.TraceContext{}),
		)),
		grpc.ChainUnaryInterceptor(middleware.GRPCServerUnaryInterceptor),
		grpc.ChainStreamInterceptor(middleware.GRPCStreamServerInterceptor),
	)
	healthpb.RegisterHealthServer(grpcServer, server)
	listener := bufconn.Listen(1 << 20)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient(
		"passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	assert.NilError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return healthpb.NewHealthClient(conn)
}

func extractTraceContext(ctx context.Context) string {
	propagator := propagation.TraceContext{}
	carrier := make(propagation.MapCarrier)
	propagator.Inject(ctx, carrier)
	data, err := json.Marshal(carrier)
	if err != nil {
		return ""
	}
	return string(data)
}

func newReadCloser(content string) io.ReadCloser {
	return io.NopCloser(bytes.NewReader([]byte(content)))
}
