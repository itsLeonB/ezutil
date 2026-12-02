package otel_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"

	"github.com/itsLeonB/ezutil/v2/otel"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/embedded"
	"go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/trace"
)

type captureProvider struct {
	embedded.LoggerProvider
	logger captureLogger
	name   string
}

func (p *captureProvider) Logger(name string, _ ...log.LoggerOption) log.Logger {
	p.name = name
	return &p.logger
}

type captureLogger struct {
	embedded.Logger
	contexts []context.Context
	records  []log.Record
}

func (l *captureLogger) Emit(ctx context.Context, record log.Record) {
	l.contexts = append(l.contexts, ctx)
	l.records = append(l.records, record)
}

func (*captureLogger) Enabled(context.Context, log.EnabledParameters) bool { return true }

type recordingSpan struct {
	trace.Span
	sc trace.SpanContext
}

func (s recordingSpan) IsRecording() bool              { return true }
func (s recordingSpan) SpanContext() trace.SpanContext { return s.sc }

func TestInitEmitsJSONWithTraceContext(t *testing.T) {
	provider := &captureProvider{}
	previousProvider := global.GetLoggerProvider()
	global.SetLoggerProvider(provider)
	t.Cleanup(func() { global.SetLoggerProvider(previousProvider) })

	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	require.NoError(t, err)
	previousStdout := os.Stdout
	os.Stdout = stdout
	t.Cleanup(func() {
		os.Stdout = previousStdout
		require.NoError(t, stdout.Close())
	})

	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1},
		SpanID:     trace.SpanID{2},
		TraceFlags: trace.FlagsSampled,
	})
	ctx := trace.ContextWithSpan(context.Background(), recordingSpan{sc: sc})
	before := time.Now()
	otel.Init("test-app").WithContext(ctx).Info("hello")
	after := time.Now()

	require.Equal(t, "test-app", provider.name)
	require.Len(t, provider.logger.records, 1)
	require.Same(t, ctx, provider.logger.contexts[0])
	require.Equal(t, sc, trace.SpanContextFromContext(provider.logger.contexts[0]))
	record := provider.logger.records[0]
	require.False(t, record.Timestamp().Before(before))
	require.False(t, record.Timestamp().After(after))
	_, err = stdout.Seek(0, io.SeekStart)
	require.NoError(t, err)
	output, err := io.ReadAll(stdout)
	require.NoError(t, err)
	require.Equal(t, string(output), record.Body().AsString())
	var fields map[string]any
	require.NoError(t, json.Unmarshal(output, &fields))
	require.Equal(t, "hello", fields["message"])
	require.Equal(t, "info", fields["level"])
	require.Equal(t, sc.TraceID().String(), fields["trace_id"])
	require.Equal(t, sc.SpanID().String(), fields["span_id"])
}

func TestInitEmitsRecordWhenStdoutFails(t *testing.T) {
	provider := &captureProvider{}
	previousProvider := global.GetLoggerProvider()
	global.SetLoggerProvider(provider)
	t.Cleanup(func() { global.SetLoggerProvider(previousProvider) })

	stdout, err := os.CreateTemp(t.TempDir(), "closed-stdout")
	require.NoError(t, err)
	require.NoError(t, stdout.Close())
	previousStdout := os.Stdout
	os.Stdout = stdout
	t.Cleanup(func() { os.Stdout = previousStdout })

	previousHandler := zerolog.ErrorHandler
	var writeErr error
	zerolog.ErrorHandler = func(err error) { writeErr = err }
	t.Cleanup(func() { zerolog.ErrorHandler = previousHandler })

	otel.Init("test-app").Info("still emitted")

	require.ErrorIs(t, writeErr, os.ErrClosed)
	require.Len(t, provider.logger.records, 1)
	require.NotNil(t, provider.logger.contexts[0])
	require.False(t, trace.SpanContextFromContext(provider.logger.contexts[0]).IsValid())
	var fields map[string]any
	require.NoError(t, json.Unmarshal([]byte(provider.logger.records[0].Body().AsString()), &fields))
	require.Equal(t, "still emitted", fields["message"])
	require.Equal(t, "info", fields["level"])
}
