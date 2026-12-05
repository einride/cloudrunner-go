package cloudrunner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"go.einride.tech/cloudrunner/cloudserver"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// HTTPMiddleware is an HTTP middleware.
type HTTPMiddleware = func(http.Handler) http.Handler

// NewHTTPServer creates a new HTTP server preconfigured with middleware for request logging, tracing, etc.
//
// Spans and metrics carry the route matched by an [http.ServeMux]. If handler copies the request before it reaches
// its ServeMux, wrap that ServeMux in [otelhttp.RouteMiddleware].
func NewHTTPServer(ctx context.Context, handler http.Handler, middlewares ...HTTPMiddleware) *http.Server {
	if handler == nil {
		panic("cloudrunner.NewHTTPServer: handler must not be nil")
	}
	run, ok := getRunContext(ctx)
	if !ok {
		panic("cloudrunner.NewHTTPServer: must be called with a context from cloudrunner.Run")
	}
	defaultMiddlewares := make([]cloudserver.HTTPMiddleware, 0, 5+len(middlewares))
	defaultMiddlewares = append(defaultMiddlewares,
		run.pubsubTraceMiddleware.HTTPServer,
		func(handler http.Handler) http.Handler {
			return otelhttp.NewHandler(
				handler,
				"server",
				otelhttp.WithSpanNameFormatter(httpSpanName),
				otelhttp.WithRouteTracking(),
			)
		},
		run.requestLoggerMiddleware.HTTPServer,
		run.securityHeadersMiddleware.HTTPServer,
		run.serverMiddleware.HTTPServer,
	)
	return &http.Server{
		Addr: fmt.Sprintf(":%d", run.config.Runtime.Port),
		Handler: cloudserver.ChainHTTPMiddleware(
			// Carries the ServeMux's matched route to otelhttp past the middlewares that copy the request.
			otelhttp.RouteMiddleware(handler),
			append(defaultMiddlewares, middlewares...)...,
		),
		ReadTimeout:       run.serverMiddleware.Config.Timeout,
		ReadHeaderTimeout: run.serverMiddleware.Config.Timeout,
		WriteTimeout:      run.serverMiddleware.Config.Timeout,
		IdleTimeout:       run.serverMiddleware.Config.Timeout,
	}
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
