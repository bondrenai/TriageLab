package investigation

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/kagent"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestRunTelemetrySpansAndRedaction runs a fixture investigation under an
// in-memory tracer and asserts the span shape plus the security boundary:
// identifiers and fixed states only, never case content or credentials.
func TestRunTelemetrySpansAndRedaction(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	f := newFixture()
	f.summaryReply = true
	dir := filepath.Join(t.TempDir(), "report")
	secret := "top-secret-token-value"
	investigator := Investigator{Client: f, Config: fixtureConfig(), Trigger: "test", Secrets: []string{secret}}
	c := casefile.Case{ID: "telemetry-case", Description: "unique case description marker", Attachments: []casefile.Attachment{{Path: "app.py", Content: []byte("example"), SizeBytes: 7}}}
	result, err := investigator.Run(context.Background(), c, dir)
	if err != nil || result.Status != StatusCompleted {
		t.Fatalf("run failed: %v %v", result, err)
	}

	spans := exporter.GetSpans()
	names := map[string]bool{}
	for _, span := range spans {
		names[span.Name] = true
		if span.Name != "investigation.run" && span.Name != "investigation.cleanup" && strings.Contains(span.Name, "telemetry-case") {
			t.Fatalf("run identifier leaked into span name %q", span.Name)
		}
		for _, attr := range span.Attributes {
			text := attr.Value.String()
			if strings.Contains(text, secret) || strings.Contains(text, "unique case description marker") {
				t.Fatalf("span %q attribute %q=%q leaked sensitive content", span.Name, attr.Key, text)
			}
		}
		if span.Status.Description != "" && (strings.Contains(span.Status.Description, secret) || strings.Contains(span.Status.Description, "unique case")) {
			t.Fatalf("span %q status description leaked content: %q", span.Name, span.Status.Description)
		}
	}
	runSpan := findSpanByName(spans, "investigation.run")
	if runSpan == nil {
		t.Fatal("investigation.run span missing")
	}
	attrs := spanAttributes(runSpan)
	if attrs["run_id"] != "telemetry-case" || attrs["trigger"] != "test" || attrs["status"] != "completed" || attrs["outcome"] != "reproduced" {
		t.Fatalf("run span attributes incomplete: %v", attrs)
	}
	for _, phase := range []string{
		"investigation.sandbox.create", "investigation.inputs.upload",
		"investigation.session.create", "investigation.session.invoke",
		"investigation.session.poll", "investigation.evidence.observe",
		"investigation.cleanup",
	} {
		if !names[phase] {
			t.Fatalf("phase span missing: %s (have %v)", phase, names)
		}
	}
}

func recordSpans(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	return exporter
}

func TestCleanupWithNothingToDeleteIsReportedComplete(t *testing.T) {
	exporter := recordSpans(t)
	f := newFixture()
	f.createErrors = []error{&kagent.Error{Kind: "http", Code: 403, Message: "refused"}}
	if _, _, err := runFixture(t, f); err == nil {
		t.Fatal("refused sandbox creation succeeded")
	}
	span := findSpanByName(exporter.GetSpans(), "investigation.cleanup")
	if span == nil || span.Status.Code == codes.Error {
		t.Fatalf("cleanup span=%+v", span)
	}
}

func TestSandboxSpanRecordsAttemptsOnSuccess(t *testing.T) {
	exporter := recordSpans(t)
	f := newFixture()
	f.createErrors = []error{&kagent.Error{Kind: "timeout", Message: "lost"}, nil}
	if _, _, err := runFixture(t, f); err != nil {
		t.Fatal(err)
	}
	span := findSpanByName(exporter.GetSpans(), "investigation.sandbox.create")
	if span == nil || spanAttributes(span)["attempts"] != "2" {
		t.Fatalf("sandbox span=%+v", span)
	}
}

func TestSteeredRoundStaysInTheRunTrace(t *testing.T) {
	exporter := recordSpans(t)
	f := newLifecycleFixture()
	f.missing = false
	f.state = "TASK_STATE_WORKING"
	dir := t.TempDir()
	f.onFirstPoll = func() error {
		return RequestSteer(dir, casefile.Case{Description: "Inspect config.yaml instead"}, "operator")
	}
	i := &Investigator{Client: f, Config: fixtureConfig()}
	r, err := i.Run(context.Background(), casefile.Case{ID: "traced-steer", Description: "Original problem"}, dir)
	if err != nil || r.Round != 2 {
		t.Fatalf("report=%+v err=%v", r, err)
	}
	spans := exporter.GetSpans()
	run, polls := findSpanByName(spans, "investigation.run"), 0
	for _, span := range spans {
		if span.Name == "investigation.session.poll" {
			polls++
			if span.Parent.SpanID() != run.SpanContext.SpanID() {
				t.Fatalf("poll %d is outside the run trace", polls)
			}
		}
	}
	if polls < 2 {
		t.Fatalf("polls=%d, want both rounds", polls)
	}
}

func findSpanByName(spans []tracetest.SpanStub, name string) *tracetest.SpanStub {
	for i := range spans {
		if spans[i].Name == name {
			return &spans[i]
		}
	}
	return nil
}

func spanAttributes(span *tracetest.SpanStub) map[string]string {
	attrs := map[string]string{}
	for _, attr := range span.Attributes {
		attrs[string(attr.Key)] = attr.Value.String()
	}
	return attrs
}
