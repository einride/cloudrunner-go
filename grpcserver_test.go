package cloudrunner

import (
	"context"
	"net"
	"testing"

	"go.einride.tech/cloudrunner/cloudotel"
	"go.opentelemetry.io/otel"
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

// Not parallel: sets the global tracer provider and propagator.
func TestNewGRPCServer_handlerSpanContext(t *testing.T) {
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
	recorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(recorder),
		sdktrace.WithIDGenerator(fixedSpanIDGenerator{spanID: serverSpanID}),
	)
	previousTracerProvider := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	otel.SetTracerProvider(tracerProvider)
	cloudotel.RegisterPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTracerProvider)
		otel.SetTextMapPropagator(previousPropagator)
		_ = tracerProvider.Shutdown(context.Background())
	})
	ctx := withRunContext(t.Context(), &runContext{})
	server := &spanContextHealthServer{spanContexts: make(chan trace.SpanContext, 1)}
	client := newHealthClient(t, NewGRPCServer(ctx), server)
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
			// arrange
			recorder.Reset()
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

// newHealthClient serves server on grpcServer over an in-memory listener.
func newHealthClient(
	t *testing.T,
	grpcServer *grpc.Server,
	server healthpb.HealthServer,
) healthpb.HealthClient {
	t.Helper()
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
