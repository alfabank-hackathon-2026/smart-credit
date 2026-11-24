package telemetry

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestProcessMetricsExposeHeapWithoutDisk(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	observeProcess(provider.Meter("test"))
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}

	var heapBytes int64
	for _, scope := range data.ScopeMetrics {
		for _, metric := range scope.Metrics {
			switch metric.Name {
			case "smartcredit.process.memory.heap":
				gauge, ok := metric.Data.(metricdata.Gauge[int64])
				if !ok || len(gauge.DataPoints) != 1 || metric.Unit != "By" {
					t.Fatalf("unexpected heap observation: %v", metric)
				}
				heapBytes = gauge.DataPoints[0].Value
			case "smartcredit.disk.free.ratio":
				t.Error("disk free ratio is still being collected")
			}
		}
	}

	if heapBytes <= 0 {
		t.Fatalf("Go heap should be collected in bytes, got %d", heapBytes)
	}
}
