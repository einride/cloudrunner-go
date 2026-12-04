package cloudotel

import (
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// RegisterPropagator registers the W3C Trace Context and Baggage propagators as the global OpenTelemetry propagator.
func RegisterPropagator() {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
}
