package cloudrunner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.einride.tech/cloudrunner/cloudotel"
	"go.einride.tech/cloudrunner/cloudserver"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"gotest.tools/v3/assert"
)

func TestHTTPServerRoute(t *testing.T) {
	t.Parallel()
	type telemetry struct {
		SpanNames []string
		Routes    []string
	}
	for _, tt := range []struct {
		name string
		path string
		want telemetry
	}{
		{
			name: "matched pattern",
			path: "/users/123",
			want: telemetry{SpanNames: []string{"GET /users/{id}"}, Routes: []string{"/users/{id}"}},
		},
		{
			name: "matched pattern, handler panics",
			path: "/panic/123",
			want: telemetry{SpanNames: []string{"GET /panic/{id}"}, Routes: []string{"/panic/{id}"}},
		},
		{
			name: "no match",
			path: "/unknown",
			want: telemetry{SpanNames: []string{"GET /unknown"}, Routes: []string{""}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			spanRecorder := tracetest.NewSpanRecorder()
			metricReader := sdkmetric.NewManualReader()
			mux := http.NewServeMux()
			mux.HandleFunc("GET /users/{id}", func(http.ResponseWriter, *http.Request) {})
			mux.HandleFunc("GET /panic/{id}", func(http.ResponseWriter, *http.Request) { panic("boom") })
			// A timeout makes the server middleware pass a copy of the request on.
			serverMiddleware := cloudserver.Middleware{Config: cloudserver.Config{Timeout: time.Second}}
			// The order of NewHTTPServer: otelhttp, then middlewares, then the handler.
			handler := otelhttp.NewHandler(
				serverMiddleware.HTTPServer(otelhttp.RouteMiddleware(mux)),
				"server",
				otelhttp.WithSpanNameFormatter(httpSpanName),
				otelhttp.WithRouteTracking(),
				otelhttp.WithTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))),
				otelhttp.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))),
			)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.path, nil)

			handler.ServeHTTP(httptest.NewRecorder(), req)

			got := telemetry{
				SpanNames: spanNames(spanRecorder.Ended()),
				Routes:    httpRoutes(t, metricReader),
			}
			assert.DeepEqual(t, tt.want, got)
		})
	}
}

// Not parallel: sets the global tracer provider and propagator.
func TestNewHTTPServer_pubsubPushSpan(t *testing.T) {
	// arrange
	const payload = `{
		"subscription": "projects/test-project/subscriptions/test-sub",
		"message": {
			"attributes": {
				"googclient_traceparent": "00-161d8104e1e09a3e3a4d80129acbfe30-75a8fe4fee0c65b8-01"
			},
			"data": "ZGF0YQ==",
			"messageId": "12345",
			"publishTime": "2025-03-24T12:34:56Z"
		}
	}`
	traceID := trace.TraceID{
		0x16, 0x1d, 0x81, 0x04, 0xe1, 0xe0, 0x9a, 0x3e, 0x3a, 0x4d, 0x80, 0x12, 0x9a, 0xcb, 0xfe, 0x30,
	}
	publisherSpanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     trace.SpanID{0x75, 0xa8, 0xfe, 0x4f, 0xee, 0x0c, 0x65, 0xb8},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})
	serverSpanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     trace.SpanID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		TraceFlags: trace.FlagsSampled,
	})
	recorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(recorder),
		sdktrace.WithIDGenerator(staticSpanIDGenerator{spanID: serverSpanContext.SpanID()}),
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
	ctx := withRunContext(t.Context(), &runContext{
		pubsubTraceMiddleware: cloudotel.PubsubTraceMiddleware{EnablePubsubTracing: true},
	})
	var handlerSpanContext trace.SpanContext
	server := NewHTTPServer(ctx, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		handlerSpanContext = trace.SpanContextFromContext(r.Context())
	}))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/pubsub", strings.NewReader(payload))
	// An unrelated incoming trace, which the message's trace context replaces.
	req.Header.Set("traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")

	// act
	server.Handler.ServeHTTP(httptest.NewRecorder(), req)

	// assert
	got := pubsubPushSpans{
		Handler: handlerSpanContext,
		Ended:   spanStubs(recorder.Ended()),
	}
	// BUG: want Handler: serverSpanContext, and Ended: one span stub
	// {Name: "POST /pubsub", SpanContext: serverSpanContext, Parent: publisherSpanContext}.
	want := pubsubPushSpans{
		Handler: publisherSpanContext,
		Ended:   []spanStub{},
	}
	assert.DeepEqual(t, got, want)
}

type staticSpanIDGenerator struct {
	spanID trace.SpanID
}

func (g staticSpanIDGenerator) NewIDs(context.Context) (trace.TraceID, trace.SpanID) {
	return trace.TraceID{0x01}, g.spanID
}

func (g staticSpanIDGenerator) NewSpanID(context.Context, trace.TraceID) trace.SpanID {
	return g.spanID
}

type pubsubPushSpans struct {
	Handler trace.SpanContext
	Ended   []spanStub
}

type spanStub struct {
	Name        string
	SpanContext trace.SpanContext
	Parent      trace.SpanContext
}

func spanStubs(spans []sdktrace.ReadOnlySpan) []spanStub {
	stubs := make([]spanStub, 0, len(spans))
	for _, span := range spans {
		stubs = append(stubs, spanStub{
			Name:        span.Name(),
			SpanContext: span.SpanContext(),
			Parent:      span.Parent(),
		})
	}
	return stubs
}

func spanNames(spans []sdktrace.ReadOnlySpan) []string {
	names := make([]string, 0, len(spans))
	for _, span := range spans {
		names = append(names, span.Name())
	}
	return names
}

// httpRoutes returns the http.route attribute of each http.server.request.duration data point.
func httpRoutes(t *testing.T, reader sdkmetric.Reader) []string {
	t.Helper()
	var rm metricdata.ResourceMetrics
	assert.NilError(t, reader.Collect(t.Context(), &rm))
	var routes []string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "http.server.request.duration" {
				continue
			}
			histogram, ok := m.Data.(metricdata.Histogram[float64])
			assert.Assert(t, ok, "unexpected data type %T", m.Data)
			for _, dp := range histogram.DataPoints {
				route, _ := dp.Attributes.Value(attribute.Key("http.route"))
				routes = append(routes, route.AsString())
			}
		}
	}
	return routes
}

func TestHTTPSpanName(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		request  *http.Request
		wantName string
	}{
		{
			name: "pattern with method prefix",
			request: &http.Request{
				Method:  http.MethodPost,
				Pattern: "POST /pubsub/events",
				URL:     &url.URL{Path: "/pubsub/events"},
			},
			wantName: "POST /pubsub/events",
		},
		{
			name: "pattern without method prefix",
			request: &http.Request{
				Method:  http.MethodPost,
				Pattern: "/pubsub/events",
				URL:     &url.URL{Path: "/pubsub/events"},
			},
			wantName: "POST /pubsub/events",
		},
		{
			name: "HEAD request matching GET pattern uses actual method",
			request: &http.Request{
				Method:  http.MethodHead,
				Pattern: "GET /healthz",
				URL:     &url.URL{Path: "/healthz"},
			},
			wantName: "HEAD /healthz",
		},
		{
			name: "no pattern falls back to method and path",
			request: &http.Request{
				Method: http.MethodGet,
				URL:    &url.URL{Path: "/healthz"},
			},
			wantName: "GET /healthz",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := httpSpanName("", tt.request)
			assert.Equal(t, tt.wantName, got)
		})
	}
}
