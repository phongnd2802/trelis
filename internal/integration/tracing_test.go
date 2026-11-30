//go:build integration

package integration

import (
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// exportedSpan is the part of an OTLP span this test reads.
type exportedSpan struct {
	name     string
	traceID  string
	spanID   string
	parentID string
	status   string
	attrs    map[string]any
}

// traceCollector is an OTLP/HTTP collector that decodes the protobuf batches
// Trelis exports. It is the integration test's stand-in for Langfuse: the
// production exporter path is exercised, including its headers and shutdown
// flush.
type traceCollector struct {
	server *httptest.Server
	mu     sync.Mutex
	spans  []exportedSpan
}

func newTraceCollector(t *testing.T) *traceCollector {
	t.Helper()
	c := &traceCollector{}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		var request coltracepb.ExportTraceServiceRequest
		if err := proto.Unmarshal(body, &request); err != nil {
			http.Error(w, "decode OTLP", http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		for _, resourceSpans := range request.ResourceSpans {
			for _, scopeSpans := range resourceSpans.ScopeSpans {
				for _, span := range scopeSpans.Spans {
					c.spans = append(c.spans, exportedSpan{
						name:     span.Name,
						traceID:  hex.EncodeToString(span.TraceId),
						spanID:   hex.EncodeToString(span.SpanId),
						parentID: hex.EncodeToString(span.ParentSpanId),
						status:   span.Status.GetMessage(),
						attrs:    spanAttributes(span),
					})
				}
			}
		}
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		out, _ := proto.Marshal(&coltracepb.ExportTraceServiceResponse{})
		_, _ = w.Write(out)
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *traceCollector) collected() []exportedSpan {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]exportedSpan(nil), c.spans...)
}

// spanAttributes flattens the scalar attribute values this test asserts on.
func spanAttributes(span *tracepb.Span) map[string]any {
	attrs := make(map[string]any, len(span.Attributes))
	for _, attr := range span.Attributes {
		if attr.Value == nil {
			continue
		}
		switch value := attr.Value.Value.(type) {
		case *commonpb.AnyValue_StringValue:
			attrs[attr.Key] = value.StringValue
		case *commonpb.AnyValue_IntValue:
			attrs[attr.Key] = value.IntValue
		case *commonpb.AnyValue_DoubleValue:
			attrs[attr.Key] = value.DoubleValue
		case *commonpb.AnyValue_BoolValue:
			attrs[attr.Key] = value.BoolValue
		}
	}
	return attrs
}

// withTrace returns the spans in traceID named name.
func withTrace(spans []exportedSpan, traceID, name string) (exportedSpan, bool) {
	for _, span := range spans {
		if span.traceID == traceID && span.name == name {
			return span, true
		}
	}
	return exportedSpan{}, false
}

// countTemporalSpans counts every workflow-start, workflow-run and activity
// span name in one trace. Each name should occur once per execution; a second
// interceptor registration makes every one occur twice.
func countTemporalSpans(spans []exportedSpan, traceID string) map[string]int {
	counts := make(map[string]int)
	for _, span := range spans {
		if span.traceID != traceID {
			continue
		}
		if strings.HasPrefix(span.name, "StartWorkflow:") ||
			strings.HasPrefix(span.name, "RunWorkflow:") ||
			strings.HasPrefix(span.name, "StartActivity:") ||
			strings.HasPrefix(span.name, "RunActivity:") {
			counts[span.name]++
		}
	}
	return counts
}

// anyWithChain reports whether a trace has a span named name whose ancestor
// chain includes every name in ancestors. It walks the parent IDs within the
// trace, so a replayed workflow's several spans do not have to be told apart
// by name.
func anyWithChain(spans []exportedSpan, traceID, name string, ancestors ...string) bool {
	byID := make(map[string]exportedSpan, len(spans))
	for _, span := range spans {
		if span.traceID == traceID {
			byID[span.spanID] = span
		}
	}
	for _, span := range spans {
		if span.traceID != traceID || span.name != name {
			continue
		}
		found := make(map[string]bool, len(ancestors)+1)
		for id := span.spanID; id != ""; {
			current, ok := byID[id]
			if !ok {
				break
			}
			found[current.name] = true
			id = current.parentID
		}
		complete := true
		for _, ancestor := range ancestors {
			if !found[ancestor] {
				complete = false
				break
			}
		}
		if complete {
			return true
		}
	}
	return false
}

func TestAnIngestIsOneTraceAcrossTheRequestWorkflowAndModelCalls(t *testing.T) {
	collector := newTraceCollector(t)
	tr := startWith(t,
		"TRELIS_TRACING_ENABLED=true",
		"TRELIS_TRACING_ENDPOINT="+collector.server.URL,
		"TRELIS_TRACING_PUBLIC_KEY=pk-integration",
		"TRELIS_TRACING_SECRET_KEY=sk-integration",
		"TRELIS_TRACING_SAMPLE_RATIO=1",
		"TRELIS_MODELS_EMBEDDING_PRICE_INPUT_PER_MILLION=0.02",
	)
	alice := tr.principalKey(t, "alice")
	documentID := tr.upload(t, alice, "trace.md", "# Trace\n\nThe launch was in 2024.\n")
	if doc := tr.waitForIngest(t, alice, documentID); doc.ParseStatus != "completed" {
		t.Fatalf("Document = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
	}
	// Stop the process so the batch processor flushes; the collector then has
	// every span of the ingest.
	tr.stop(t)

	spans := collector.collected()
	workflowPrefix := "ingest/" + documentID + "/"
	traceID := ""
	for _, span := range spans {
		if workflowID, ok := span.attrs["temporalWorkflowID"].(string); ok &&
			strings.HasPrefix(workflowID, workflowPrefix) {
			traceID = span.traceID
			break
		}
	}
	if traceID == "" {
		t.Fatalf("no span names the ingest workflow %s* among %d spans", workflowPrefix, len(spans))
	}

	for _, name := range []string{
		"POST /documents",
		"StartWorkflow:ingest",
		"RunWorkflow:ingest",
		"RunActivity:ingest.parse_and_chunk",
		"RunActivity:ingest.embed_batch",
		"RunActivity:ingest.complete",
		"embedding test-embedding",
	} {
		if _, ok := withTrace(spans, traceID, name); !ok {
			t.Errorf("trace %s has no span %q with temporalWorkflowID %s*", traceID, name, workflowPrefix)
		}
	}

	// The client interceptor is also a worker interceptor, so registering it
	// once on the client must yield one span per workflow/activity execution.
	// Registering it on the workers too produces a second of every name.
	counts := countTemporalSpans(spans, traceID)
	if len(counts) == 0 {
		t.Fatalf("trace %s has no Temporal spans", traceID)
	}
	for name, count := range counts {
		if count != 1 {
			t.Errorf("%s occurs %d times in trace %s, want once per execution", name, count, traceID)
		}
	}

	// The acceptance criterion is the chain, not only one trace ID: the
	// request is the root, the workflow start is its child, the workflow run
	// is the start's child, each activity is scheduled by a child of the
	// workflow, and the model call is the embedding activity's child. A
	// workflow may replay, so the chain is walked instead of assuming one span
	// per name.
	request, _ := withTrace(spans, traceID, "POST /documents")
	if request.parentID != "" {
		t.Errorf("POST /documents parent = %s, want a trace root", request.parentID)
	}
	for _, activityName := range []string{
		"ingest.parse_and_chunk",
		"ingest.embed_batch",
		"ingest.complete",
	} {
		if !anyWithChain(spans, traceID, "RunActivity:"+activityName,
			"StartActivity:"+activityName, "RunWorkflow:ingest",
			"StartWorkflow:ingest", "POST /documents") {
			t.Errorf("trace %s has no RunActivity:%s under the upload request and its workflow",
				traceID, activityName)
		}
	}
	if !anyWithChain(spans, traceID, "embedding test-embedding",
		"RunActivity:ingest.embed_batch", "StartActivity:ingest.embed_batch",
		"RunWorkflow:ingest", "StartWorkflow:ingest", "POST /documents") {
		t.Errorf("trace %s has no embedding model call under the upload request, workflow and activity", traceID)
	}

	model, ok := withTrace(spans, traceID, "embedding test-embedding")
	if !ok {
		t.Fatalf("trace %s has no embedding model-call span", traceID)
	}
	if role, _ := model.attrs["trelis.model.role"].(string); role != "embedding" {
		t.Errorf("model span role = %q, want embedding", role)
	}
	tokens, ok := model.attrs["gen_ai.usage.input_tokens"].(int64)
	if !ok || tokens <= 0 {
		t.Errorf("model span input_tokens = %v, want a positive count", model.attrs["gen_ai.usage.input_tokens"])
	}
	cost, ok := model.attrs["gen_ai.usage.cost"].(float64)
	if !ok || cost <= 0 {
		t.Errorf("model span cost = %v, want a positive computed cost", model.attrs["gen_ai.usage.cost"])
	}
}
