package logging

import (
	"log/slog"
	"testing"
)

func TestParseFormat(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected Format
	}{
		{
			name:     "json lowercase",
			input:    "json",
			expected: FormatJSON,
		},
		{
			name:     "json uppercase",
			input:    "JSON",
			expected: FormatJSON,
		},
		{
			name:     "json mixed case",
			input:    "Json",
			expected: FormatJSON,
		},
		{
			name:     "text lowercase",
			input:    "text",
			expected: FormatText,
		},
		{
			name:     "text uppercase",
			input:    "TEXT",
			expected: FormatText,
		},
		{
			name:     "empty string",
			input:    "",
			expected: FormatText,
		},
		{
			name:     "unknown format",
			input:    "xml",
			expected: FormatText,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ParseFormat(tt.input)
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestParseLevel(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected slog.Level
	}{
		{
			name:     "trace",
			input:    "trace",
			expected: slog.LevelDebug,
		},
		{
			name:     "debug",
			input:    "debug",
			expected: slog.LevelDebug,
		},
		{
			name:     "DEBUG uppercase",
			input:    "DEBUG",
			expected: slog.LevelDebug,
		},
		{
			name:     "info",
			input:    "info",
			expected: slog.LevelInfo,
		},
		{
			name:     "INFO uppercase",
			input:    "INFO",
			expected: slog.LevelInfo,
		},
		{
			name:     "empty string defaults to info",
			input:    "",
			expected: slog.LevelInfo,
		},
		{
			name:     "warn",
			input:    "warn",
			expected: slog.LevelWarn,
		},
		{
			name:     "warning",
			input:    "warning",
			expected: slog.LevelWarn,
		},
		{
			name:     "WARN uppercase",
			input:    "WARN",
			expected: slog.LevelWarn,
		},
		{
			name:     "error",
			input:    "error",
			expected: slog.LevelError,
		},
		{
			name:     "ERROR uppercase",
			input:    "ERROR",
			expected: slog.LevelError,
		},
		{
			name:     "unknown level defaults to info",
			input:    "fatal",
			expected: slog.LevelInfo,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ParseLevel(tt.input)
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.ServiceName != "tempura" {
		t.Errorf("expected ServiceName tempura, got %s", cfg.ServiceName)
	}

	if cfg.Level != slog.LevelInfo {
		t.Errorf("expected Level Info, got %v", cfg.Level)
	}

	if cfg.Format != FormatText {
		t.Errorf("expected Format text, got %v", cfg.Format)
	}

	if cfg.UseOTLP {
		t.Errorf("expected UseOTLP false, got true")
	}
}

func TestNewLogger(t *testing.T) {
	tests := []struct {
		name   string
		logger string
		level  slog.Level
		format Format
	}{
		{
			name:   "text logger info level",
			logger: "test-logger",
			level:  slog.LevelInfo,
			format: FormatText,
		},
		{
			name:   "json logger debug level",
			logger: "test-logger",
			level:  slog.LevelDebug,
			format: FormatJSON,
		},
		{
			name:   "text logger warn level",
			logger: "test-logger",
			level:  slog.LevelWarn,
			format: FormatText,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := NewLogger(tt.logger, tt.level, tt.format)
			if logger == nil {
				t.Fatal("expected non-nil logger")
			}
		})
	}
}

func TestNewNullLogger(t *testing.T) {
	logger := NewNullLogger()
	if logger == nil {
		t.Fatal("expected non-nil logger")
	}

	// Test that it doesn't panic when logging
	logger.Info("test message")
	logger.Debug("debug message")
	logger.Error("error message")
}
