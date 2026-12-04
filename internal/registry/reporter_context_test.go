package registry

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/pomerium/pomerium/pkg/grpc/registry"
)

type reporterContextKey struct{}

type recordingRegistryClient struct {
	registry.RegistryClient
	tracer       oteltrace.Tracer
	cancel       context.CancelFunc
	parentSpans  []oteltrace.SpanContext
	reportIDs    []oteltrace.TraceID
	contextValue []any
}

func (c *recordingRegistryClient) Report(ctx context.Context, _ *registry.RegisterRequest, _ ...grpc.CallOption) (*registry.RegisterResponse, error) {
	c.parentSpans = append(c.parentSpans, oteltrace.SpanFromContext(ctx).SpanContext())
	c.contextValue = append(c.contextValue, ctx.Value(reporterContextKey{}))
	_, span := c.tracer.Start(ctx, "registry.Report")
	c.reportIDs = append(c.reportIDs, span.SpanContext().TraceID())
	span.End()
	if len(c.reportIDs) == 2 {
		c.cancel()
	}
	return &registry.RegisterResponse{CallBackAfter: durationpb.New(time.Millisecond)}, nil
}

func TestRunReporterStartsIndependentTraceForEachReport(t *testing.T) {
	provider := sdktrace.NewTracerProvider()
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
	tracer := provider.Tracer("registry-test")

	baseCtx, cancel := context.WithCancel(context.WithValue(context.Background(), reporterContextKey{}, "preserved"))
	t.Cleanup(cancel)
	parentCtx, updateSpan := tracer.Start(baseCtx, "databroker.fastforward.UpdateRecords")
	updateTraceID := updateSpan.SpanContext().TraceID()
	updateSpan.End()

	client := &recordingRegistryClient{tracer: tracer, cancel: cancel}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runReporter(parentCtx, client, nil)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("reporter did not stop after cancellation")
	}

	require.Len(t, client.reportIDs, 2)
	require.NotEqual(t, updateTraceID, client.reportIDs[0])
	require.NotEqual(t, updateTraceID, client.reportIDs[1])
	require.NotEqual(t, client.reportIDs[0], client.reportIDs[1])
	for _, parent := range client.parentSpans {
		require.False(t, parent.IsValid(), "periodic Report must not inherit the completed UpdateRecords span")
	}
	require.Equal(t, []any{"preserved", "preserved"}, client.contextValue)
}
