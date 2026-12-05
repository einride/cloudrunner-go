package cloudrunner

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"go.einride.tech/cloudrunner/cloudserver"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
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
				exposePattern(serverMiddleware.HTTPServer(recordPattern(mux))),
				"server",
				otelhttp.WithSpanNameFormatter(httpSpanName),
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

func TestHTTPServerRouteAfterTimeout(t *testing.T) {
	t.Parallel()
	handlerDone := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	// http.TimeoutHandler returns at the timeout, while recordPattern still runs in its own goroutine.
	handler := exposePattern(http.TimeoutHandler(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(handlerDone)
			recordPattern(mux).ServeHTTP(w, r)
		}),
		time.Millisecond,
		"",
	))
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/users/123", nil))
	<-handlerDone

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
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
