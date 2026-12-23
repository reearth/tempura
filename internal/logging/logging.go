// Package logging provides OpenTelemetry-based structured logging using slog.
package logging

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/reearth/tempura/internal/version"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutlog"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

// Format represents the log output format.
type Format string

const (
	FormatText Format = "text"
	FormatJSON Format = "json"
)

type Config struct {
	ServiceName    string
	ServiceVersion string
	Commit         string
	BuildTime      string
	Level          slog.Level
	Format         Format
	UseOTLP        bool
}

func DefaultConfig() Config {
	return Config{
		ServiceName:    "tempura",
		ServiceVersion: version.Version,
		Commit:         version.Commit,
		BuildTime:      version.BuildTime,
		Level:          slog.LevelInfo,
		Format:         FormatText,
		UseOTLP:        false,
	}
}

// ParseFormat parses a string into a Format.
func ParseFormat(format string) Format {
	switch strings.ToLower(format) {
	case "json":
		return FormatJSON
	case "text", "":
		return FormatText
	default:
		return FormatText
	}
}

type Provider struct {
	loggerProvider *sdklog.LoggerProvider
}

func NewProvider(ctx context.Context, cfg Config) (*Provider, error) {
	attrs := []attribute.KeyValue{
		semconv.ServiceName(cfg.ServiceName),
		semconv.ServiceVersion(cfg.ServiceVersion),
	}

	if cfg.Commit != "" {
		attrs = append(attrs, attribute.String("vcs.commit", cfg.Commit))
	}
	if cfg.BuildTime != "" {
		attrs = append(attrs, attribute.String("build.time", cfg.BuildTime))
	}

	res, err := resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(semconv.SchemaURL, attrs...),
	)
	if err != nil {
		return nil, err
	}

	var processor sdklog.Processor
	if cfg.UseOTLP {
		exporter, err := otlploghttp.New(ctx)
		if err != nil {
			return nil, err
		}
		processor = sdklog.NewBatchProcessor(exporter)
	} else {
		exporter, err := stdoutlog.New()
		if err != nil {
			return nil, err
		}
		processor = sdklog.NewSimpleProcessor(exporter)
	}

	loggerProvider := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(processor),
	)

	otel.SetLoggerProvider(loggerProvider)

	return &Provider{
		loggerProvider: loggerProvider,
	}, nil
}

func (p *Provider) Shutdown(ctx context.Context) error {
	if p.loggerProvider != nil {
		return p.loggerProvider.Shutdown(ctx)
	}
	return nil
}

// NewOtelLogger creates an OpenTelemetry logger filtered to the given level
// (otelslog itself applies no level filtering).
func NewOtelLogger(name string, level slog.Level) *slog.Logger {
	return slog.New(&levelHandler{level: level, inner: otelslog.NewHandler(name)})
}

type levelHandler struct {
	level slog.Level
	inner slog.Handler
}

func (h *levelHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.level && h.inner.Enabled(ctx, level)
}

func (h *levelHandler) Handle(ctx context.Context, r slog.Record) error {
	return h.inner.Handle(ctx, r)
}

func (h *levelHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &levelHandler{level: h.level, inner: h.inner.WithAttrs(attrs)}
}

func (h *levelHandler) WithGroup(name string) slog.Handler {
	return &levelHandler{level: h.level, inner: h.inner.WithGroup(name)}
}

// ParseLevel parses a string into a slog.Level.
func ParseLevel(level string) slog.Level {
	switch strings.ToLower(level) {
	case "trace", "debug":
		return slog.LevelDebug
	case "info", "":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// NewLogger creates a logger with the specified name, level, and format.
func NewLogger(name string, level slog.Level, format Format) *slog.Logger {
	opts := &slog.HandlerOptions{
		Level: level,
	}

	var handler slog.Handler
	switch format {
	case FormatJSON:
		handler = slog.NewJSONHandler(os.Stderr, opts)
	default:
		handler = slog.NewTextHandler(os.Stderr, opts)
	}

	return slog.New(handler).With("logger", name)
}
