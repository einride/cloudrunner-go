package cloudrunner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"

	"go.einride.tech/cloudrunner/cloudserver"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// HTTPMiddleware is an HTTP middleware.
type HTTPMiddleware = func(http.Handler) http.Handler

// NewHTTPServer creates a new HTTP server preconfigured with middleware for request logging, tracing, etc.
func NewHTTPServer(ctx context.Context, handler http.Handler, middlewares ...HTTPMiddleware) *http.Server {
	if handler == nil {
		panic("cloudrunner.NewHTTPServer: handler must not be nil")
	}
	run, ok := getRunContext(ctx)
	if !ok {
		panic("cloudrunner.NewHTTPServer: must be called with a context from cloudrunner.Run")
	}
	tracingMiddleware := run.otelTraceMiddleware.HTTPServer //nolint:staticcheck // SA1019: deprecated, pending removal
	if run.useLegacyTracing {
		tracingMiddleware = run.traceMiddleware.HTTPServer
	}
	defaultMiddlewares := make([]cloudserver.HTTPMiddleware, 0, 7+len(middlewares))
	defaultMiddlewares = append(defaultMiddlewares,
		run.otelTraceMiddleware.PubsubTraceExtractor,
		func(handler http.Handler) http.Handler {
			return otelhttp.NewHandler(
				exposePattern(handler),
				"server",
				otelhttp.WithSpanNameFormatter(httpSpanName),
			)
		},
		run.loggerMiddleware.HTTPServer,
		tracingMiddleware,
		run.requestLoggerMiddleware.HTTPServer,
		run.securityHeadersMiddleware.HTTPServer,
		run.serverMiddleware.HTTPServer,
	)
	return &http.Server{
		Addr: fmt.Sprintf(":%d", run.config.Runtime.Port),
		Handler: cloudserver.ChainHTTPMiddleware(
			recordPattern(handler),
			append(defaultMiddlewares, middlewares...)...,
		),
		ReadTimeout:       run.serverMiddleware.Config.Timeout,
		ReadHeaderTimeout: run.serverMiddleware.Config.Timeout,
		WriteTimeout:      run.serverMiddleware.Config.Timeout,
		IdleTimeout:       run.serverMiddleware.Config.Timeout,
	}
}

// TODO: Replace patternKey, exposePattern and recordPattern with otelhttp.WithRouteTracking and
// otelhttp.RouteMiddleware once released: https://github.com/open-telemetry/opentelemetry-go-contrib/pull/10096

// patternKey is the context key of the *atomic.Pointer[string] that recordPattern stores the matched pattern in.
// Atomic, since a middleware such as http.TimeoutHandler can return while the handler still runs.
type patternKey struct{}

// exposePattern sets the request's Pattern to the one recordPattern records further down the chain.
// otelhttp reads Pattern from the request it passes on, after the handler returns, for the span name and the
// http.route metric attribute. A ServeMux sets Pattern only on the request it receives, and the middlewares in
// between pass copies on (r.WithContext), so without this otelhttp never sees it.
func exposePattern(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var pattern atomic.Pointer[string]
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), patternKey{}, &pattern)))
		if p := pattern.Load(); p != nil && r.Pattern == "" {
			r.Pattern = *p
		}
	})
}

// recordPattern records the Pattern that next, such as a ServeMux, sets on the request, for exposePattern.
func recordPattern(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pattern, ok := r.Context().Value(patternKey{}).(*atomic.Pointer[string]); ok {
			defer func() {
				p := r.Pattern
				pattern.Store(&p)
			}()
		}
		next.ServeHTTP(w, r)
	})
}

// httpSpanName returns a span name following the OpenTelemetry HTTP semantic
// conventions: "{method} {route}".
// See https://opentelemetry.io/docs/specs/semconv/http/http-spans/#name
func httpSpanName(_ string, r *http.Request) string {
	route := r.URL.Path
	if r.Pattern != "" {
		// ServeMux patterns may include a method prefix (e.g. "GET /path").
		// Strip it so we always use the actual request method — this matters
		// when GET patterns match HEAD requests (r.Method=HEAD, r.Pattern="GET /path").
		_, path, found := strings.Cut(r.Pattern, " ")
		if found {
			route = path
		} else {
			route = r.Pattern
		}
	}
	return r.Method + " " + route
}

// ListenHTTP binds a listener on the configured port and listens for HTTP requests.
func ListenHTTP(ctx context.Context, httpServer *http.Server) error {
	run, ok := getRunContext(ctx)
	if !ok {
		return fmt.Errorf("cloudrunner.ListenHTTP: must be called with a context from cloudrunner.Run")
	}
	shutdownTimeout := run.serverMiddleware.Config.ShutdownTimeout
	shutdown := make(chan struct{})
	//nolint:gosec // G118: intentional use of context.Background for graceful shutdown after parent context cancellation
	go func() {
		<-ctx.Done()
		slog.InfoContext(ctx, "HTTPServer shutting down")

		shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		httpServer.SetKeepAlivesEnabled(false)
		if err := httpServer.Shutdown(shutdownContext); err != nil {
			slog.ErrorContext(ctx, "HTTPServer shutdown error", slog.Any("error", err))
		}
		close(shutdown)
	}()
	slog.InfoContext(ctx, "HTTPServer listening", slog.String("address", httpServer.Addr))
	err := httpServer.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) && ctx.Err() != nil {
		<-shutdown
	} else if err != nil {
		return err
	}
	return nil
}
