package cloudotel

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	collectormetrics "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/grpc"
	"gotest.tools/v3/assert"
)

func TestNewMeterProvider(t *testing.T) {
	type exportRequest struct {
		ResourceAttributes []map[string]string
		DataPoints         int
	}
	resourceAttributes := map[string]string{
		"gcp.project_id": "project",
		"service.name":   "service",
	}
	for _, tt := range []struct {
		name       string
		dataPoints int
		expected   []exportRequest
	}{
		{
			name:       "data points fit in one request",
			dataPoints: 10,
			expected: []exportRequest{
				{ResourceAttributes: []map[string]string{resourceAttributes}, DataPoints: 10},
			},
		},
		{
			name:       "data points are split into requests of at most 200",
			dataPoints: 250,
			expected: []exportRequest{
				{ResourceAttributes: []map[string]string{resourceAttributes}, DataPoints: 200},
				{ResourceAttributes: []map[string]string{resourceAttributes}, DataPoints: 50},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			service := &fakeMetricsService{}
			conn := startFakeCollector(t, func(server *grpc.Server) {
				collectormetrics.RegisterMetricsServiceServer(server, service)
			})
			provider, err := newMeterProvider(
				ctx,
				MetricExporterConfig{Interval: time.Hour},
				resource.NewSchemaless(attribute.String("service.name", "service")),
				"project",
				otlpmetricgrpc.WithGRPCConn(conn),
			)
			assert.NilError(t, err)
			counter, err := provider.Meter("test").Int64Counter("counter")
			assert.NilError(t, err)
			for i := range tt.dataPoints {
				counter.Add(ctx, 1, metric.WithAttributes(attribute.String("key", strconv.Itoa(i))))
			}
			assert.NilError(t, provider.Shutdown(ctx))
			requests := service.Requests()
			actual := make([]exportRequest, 0, len(requests))
			for _, request := range requests {
				var exported exportRequest
				for _, resourceMetrics := range request.GetResourceMetrics() {
					exported.ResourceAttributes = append(
						exported.ResourceAttributes,
						stringAttributes(resourceMetrics.GetResource().GetAttributes()),
					)
					for _, scopeMetrics := range resourceMetrics.GetScopeMetrics() {
						for _, m := range scopeMetrics.GetMetrics() {
							exported.DataPoints += len(m.GetSum().GetDataPoints())
						}
					}
				}
				actual = append(actual, exported)
			}
			assert.DeepEqual(t, tt.expected, actual)
		})
	}
}

func TestNewMeterProvider_Interval(t *testing.T) {
	type result struct {
		ExportedBeforeShutdown bool
	}
	for _, tt := range []struct {
		name     string
		interval time.Duration
		env      map[string]string
		expected result
	}{
		{
			name:     "config interval",
			interval: 50 * time.Millisecond,
			expected: result{ExportedBeforeShutdown: true},
		},
		{
			name:     "OTEL_METRIC_EXPORT_INTERVAL when config interval is unset",
			env:      map[string]string{"OTEL_METRIC_EXPORT_INTERVAL": "50"},
			expected: result{ExportedBeforeShutdown: true},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			ctx := t.Context()
			service := &fakeMetricsService{}
			conn := startFakeCollector(t, func(server *grpc.Server) {
				collectormetrics.RegisterMetricsServiceServer(server, service)
			})
			provider, err := newMeterProvider(
				ctx,
				MetricExporterConfig{Interval: tt.interval},
				resource.Empty(),
				"project",
				otlpmetricgrpc.WithGRPCConn(conn),
			)
			assert.NilError(t, err)
			counter, err := provider.Meter("test").Int64Counter("counter")
			assert.NilError(t, err)
			counter.Add(ctx, 1)
			// Far shorter than the 60s default interval.
			deadline := time.Now().Add(2 * time.Second)
			for len(service.Requests()) == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			actual := result{ExportedBeforeShutdown: len(service.Requests()) > 0}
			assert.NilError(t, provider.Shutdown(ctx))
			assert.DeepEqual(t, tt.expected, actual)
		})
	}
}

func TestDropMetricView(t *testing.T) {
	t.Run("drops exact metric name", func(t *testing.T) {
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(reader),
			sdkmetric.WithView(dropMetricView("test.dropped.counter")),
		)
		meter := provider.Meter("test")

		// Create two counters - one should be dropped, one should not
		droppedCounter, err := meter.Int64Counter("test.dropped.counter")
		assert.NilError(t, err)
		keptCounter, err := meter.Int64Counter("test.kept.counter")
		assert.NilError(t, err)

		// Record values
		ctx := t.Context()
		droppedCounter.Add(ctx, 10)
		keptCounter.Add(ctx, 20)

		// Collect metrics
		var rm metricdata.ResourceMetrics
		err = reader.Collect(ctx, &rm)
		assert.NilError(t, err)

		// Verify only the kept counter is present
		var metricNames []string
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				metricNames = append(metricNames, m.Name)
			}
		}
		assert.DeepEqual(t, metricNames, []string{"test.kept.counter"})
	})

	t.Run("drops metrics matching wildcard pattern", func(t *testing.T) {
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(reader),
			sdkmetric.WithView(dropMetricView("test.dropped.*")),
		)
		meter := provider.Meter("test")

		// Create counters - those matching the pattern should be dropped
		dropped1, err := meter.Int64Counter("test.dropped.counter1")
		assert.NilError(t, err)
		dropped2, err := meter.Int64Counter("test.dropped.counter2")
		assert.NilError(t, err)
		kept, err := meter.Int64Counter("test.kept.counter")
		assert.NilError(t, err)

		// Record values
		ctx := t.Context()
		dropped1.Add(ctx, 10)
		dropped2.Add(ctx, 20)
		kept.Add(ctx, 30)

		// Collect metrics
		var rm metricdata.ResourceMetrics
		err = reader.Collect(ctx, &rm)
		assert.NilError(t, err)

		// Verify only the kept counter is present
		var metricNames []string
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				metricNames = append(metricNames, m.Name)
			}
		}
		assert.DeepEqual(t, metricNames, []string{"test.kept.counter"})
	})

	t.Run("multiple drop views", func(t *testing.T) {
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(reader),
			sdkmetric.WithView(
				dropMetricView("test.dropped.first"),
				dropMetricView("test.dropped.second"),
			),
		)
		meter := provider.Meter("test")

		// Create counters
		dropped1, err := meter.Int64Counter("test.dropped.first")
		assert.NilError(t, err)
		dropped2, err := meter.Int64Counter("test.dropped.second")
		assert.NilError(t, err)
		kept, err := meter.Int64Counter("test.kept.counter")
		assert.NilError(t, err)

		// Record values
		ctx := t.Context()
		dropped1.Add(ctx, 10)
		dropped2.Add(ctx, 20)
		kept.Add(ctx, 30)

		// Collect metrics
		var rm metricdata.ResourceMetrics
		err = reader.Collect(ctx, &rm)
		assert.NilError(t, err)

		// Verify only the kept counter is present
		var metricNames []string
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				metricNames = append(metricNames, m.Name)
			}
		}
		assert.DeepEqual(t, metricNames, []string{"test.kept.counter"})
	})
}

// fakeMetricsService records the OTLP metric export requests it receives.
type fakeMetricsService struct {
	collectormetrics.UnimplementedMetricsServiceServer
	mu       sync.Mutex
	requests []*collectormetrics.ExportMetricsServiceRequest
}

func (s *fakeMetricsService) Export(
	_ context.Context,
	request *collectormetrics.ExportMetricsServiceRequest,
) (*collectormetrics.ExportMetricsServiceResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, request)
	return &collectormetrics.ExportMetricsServiceResponse{}, nil
}

// Requests returns the received export requests.
func (s *fakeMetricsService) Requests() []*collectormetrics.ExportMetricsServiceRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}
