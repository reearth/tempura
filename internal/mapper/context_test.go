package mapper

import (
	"testing"

	"github.com/reearth/tempura/internal/config"
)

func TestDetectContextDependencies(t *testing.T) {
	tests := []struct {
		name     string
		value    any
		expected []string
	}{
		{
			name:     "no dependencies",
			value:    "simple string",
			expected: nil,
		},
		{
			name:     "single dependency",
			value:    "{{.Context.project.id}}",
			expected: []string{"project"},
		},
		{
			name:     "multiple dependencies",
			value:    "{{.Context.project.id}}/{{.Context.region.name}}",
			expected: []string{"project", "region"},
		},
		{
			name: "nested map",
			value: map[string]any{
				"project_id": "{{.Context.project.id}}",
				"region":     "{{.Context.region.name}}",
			},
			expected: []string{"project", "region"},
		},
		{
			name: "array",
			value: []any{
				"{{.Context.project.id}}",
				"{{.Context.service.name}}",
			},
			expected: []string{"project", "service"},
		},
		{
			name:     "duplicate dependencies",
			value:    "{{.Context.project.id}}/{{.Context.project.name}}",
			expected: []string{"project"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := detectContextDependencies(tt.value)
			if len(deps) != len(tt.expected) {
				t.Errorf("expected %d dependencies, got %d: %v", len(tt.expected), len(deps), deps)
				return
			}

			depMap := make(map[string]bool)
			for _, dep := range deps {
				depMap[dep] = true
			}
			for _, exp := range tt.expected {
				if !depMap[exp] {
					t.Errorf("expected dependency %q not found in %v", exp, deps)
				}
			}
		})
	}
}

func TestTopologicalSortContexts(t *testing.T) {
	tests := []struct {
		name        string
		contexts    []config.ContextDefinition
		expectError bool
		errorMsg    string
	}{
		{
			name: "no dependencies",
			contexts: []config.ContextDefinition{
				{ID: "a", Source: "data_a", Config: map[string]any{"key": "value"}},
				{ID: "b", Source: "data_b", Config: map[string]any{"key": "value"}},
			},
			expectError: false,
		},
		{
			name: "simple dependency chain",
			contexts: []config.ContextDefinition{
				{ID: "b", Source: "data_b", Config: map[string]any{"project": "{{.Context.a.id}}"}},
				{ID: "a", Source: "data_a", Config: map[string]any{"name": "test"}},
			},
			expectError: false,
		},
		{
			name: "complex dependencies",
			contexts: []config.ContextDefinition{
				{ID: "c", Source: "data_c", Config: map[string]any{"a": "{{.Context.a.id}}", "b": "{{.Context.b.id}}"}},
				{ID: "b", Source: "data_b", Config: map[string]any{"a": "{{.Context.a.id}}"}},
				{ID: "a", Source: "data_a", Config: map[string]any{"name": "test"}},
			},
			expectError: false,
		},
		{
			name: "circular dependency - direct",
			contexts: []config.ContextDefinition{
				{ID: "a", Source: "data_a", Config: map[string]any{"b": "{{.Context.b.id}}"}},
				{ID: "b", Source: "data_b", Config: map[string]any{"a": "{{.Context.a.id}}"}},
			},
			expectError: true,
			errorMsg:    "circular dependency",
		},
		{
			name: "circular dependency - indirect",
			contexts: []config.ContextDefinition{
				{ID: "a", Source: "data_a", Config: map[string]any{"c": "{{.Context.c.id}}"}},
				{ID: "b", Source: "data_b", Config: map[string]any{"a": "{{.Context.a.id}}"}},
				{ID: "c", Source: "data_c", Config: map[string]any{"b": "{{.Context.b.id}}"}},
			},
			expectError: true,
			errorMsg:    "circular dependency",
		},
		{
			name: "unknown dependency",
			contexts: []config.ContextDefinition{
				{ID: "a", Source: "data_a", Config: map[string]any{"unknown": "{{.Context.nonexistent.id}}"}},
			},
			expectError: true,
			errorMsg:    "references unknown context",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sorted, err := topologicalSortContexts(tt.contexts)

			if tt.expectError {
				if err == nil {
					t.Errorf("expected error containing %q, got nil", tt.errorMsg)
					return
				}
				if tt.errorMsg != "" && !contains(err.Error(), tt.errorMsg) {
					t.Errorf("expected error containing %q, got %q", tt.errorMsg, err.Error())
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			if len(sorted) != len(tt.contexts) {
				t.Errorf("expected %d contexts, got %d", len(tt.contexts), len(sorted))
			}

			// Verify dependency order
			indexMap := make(map[string]int)
			for i, ctx := range sorted {
				indexMap[ctx.ID] = i
			}

			for _, ctx := range sorted {
				deps := detectContextDependencies(ctx.Config)
				for _, dep := range deps {
					if indexMap[dep] >= indexMap[ctx.ID] {
						t.Errorf("context %q depends on %q, but %q appears after %q in sorted order", ctx.ID, dep, dep, ctx.ID)
					}
				}
			}
		})
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && (s[:len(substr)] == substr || s[len(s)-len(substr):] == substr || findSubstring(s, substr)))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// Test resource dependency detection
func TestDetectResourceDependencies(t *testing.T) {
	tests := []struct {
		name     string
		value    any
		expected []string
	}{
		{
			name:     "no dependencies",
			value:    "simple string",
			expected: nil,
		},
		{
			name:     "single dependency",
			value:    "{{.Resource.project.id}}",
			expected: []string{"project"},
		},
		{
			name:     "multiple dependencies",
			value:    "{{.Resource.project.id}}/{{.Resource.team.name}}",
			expected: []string{"project", "team"},
		},
		{
			name: "nested map",
			value: map[string]any{
				"project_id": "{{.Resource.project.id}}",
				"team":       "{{.Resource.team.name}}",
			},
			expected: []string{"project", "team"},
		},
		{
			name: "array",
			value: []any{
				"{{.Resource.project.id}}",
				"{{.Resource.service.name}}",
			},
			expected: []string{"project", "service"},
		},
		{
			name:     "duplicate dependencies",
			value:    "{{.Resource.project.id}}/{{.Resource.project.name}}",
			expected: []string{"project"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := detectResourceDependencies(tt.value)
			if len(deps) != len(tt.expected) {
				t.Errorf("expected %d dependencies, got %d: %v", len(tt.expected), len(deps), deps)
				return
			}

			depMap := make(map[string]bool)
			for _, dep := range deps {
				depMap[dep] = true
			}
			for _, exp := range tt.expected {
				if !depMap[exp] {
					t.Errorf("expected dependency %q not found in %v", exp, deps)
				}
			}
		})
	}
}

func TestTopologicalSortResources(t *testing.T) {
	tests := []struct {
		name        string
		resources   []config.ResourceDefinition
		expectError bool
		errorMsg    string
	}{
		{
			name: "no dependencies",
			resources: []config.ResourceDefinition{
				{ID: "a", Type: "resource_a", Provider: "test", Config: map[string]any{"key": "value"}},
				{ID: "b", Type: "resource_b", Provider: "test", Config: map[string]any{"key": "value"}},
			},
			expectError: false,
		},
		{
			name: "simple dependency chain",
			resources: []config.ResourceDefinition{
				{ID: "b", Type: "resource_b", Provider: "test", Config: map[string]any{"project": "{{.Resource.a.id}}"}},
				{ID: "a", Type: "resource_a", Provider: "test", Config: map[string]any{"name": "test"}},
			},
			expectError: false,
		},
		{
			name: "complex dependencies",
			resources: []config.ResourceDefinition{
				{ID: "c", Type: "resource_c", Provider: "test", Config: map[string]any{"a": "{{.Resource.a.id}}", "b": "{{.Resource.b.id}}"}},
				{ID: "b", Type: "resource_b", Provider: "test", Config: map[string]any{"a": "{{.Resource.a.id}}"}},
				{ID: "a", Type: "resource_a", Provider: "test", Config: map[string]any{"name": "test"}},
			},
			expectError: false,
		},
		{
			name: "circular dependency - direct",
			resources: []config.ResourceDefinition{
				{ID: "a", Type: "resource_a", Provider: "test", Config: map[string]any{"b": "{{.Resource.b.id}}"}},
				{ID: "b", Type: "resource_b", Provider: "test", Config: map[string]any{"a": "{{.Resource.a.id}}"}},
			},
			expectError: true,
			errorMsg:    "circular dependency",
		},
		{
			name: "circular dependency - indirect",
			resources: []config.ResourceDefinition{
				{ID: "a", Type: "resource_a", Provider: "test", Config: map[string]any{"c": "{{.Resource.c.id}}"}},
				{ID: "b", Type: "resource_b", Provider: "test", Config: map[string]any{"a": "{{.Resource.a.id}}"}},
				{ID: "c", Type: "resource_c", Provider: "test", Config: map[string]any{"b": "{{.Resource.b.id}}"}},
			},
			expectError: true,
			errorMsg:    "circular dependency",
		},
		{
			name: "unknown dependency",
			resources: []config.ResourceDefinition{
				{ID: "a", Type: "resource_a", Provider: "test", Config: map[string]any{"unknown": "{{.Resource.nonexistent.id}}"}},
			},
			expectError: true,
			errorMsg:    "references unknown resource",
		},
		{
			name: "resources without IDs",
			resources: []config.ResourceDefinition{
				{Type: "resource_a", Provider: "test", Config: map[string]any{"key": "value"}},
				{Type: "resource_b", Provider: "test", Config: map[string]any{"key": "value"}},
			},
			expectError: false,
		},
		{
			name: "mixed with and without IDs",
			resources: []config.ResourceDefinition{
				{ID: "a", Type: "resource_a", Provider: "test", Config: map[string]any{"key": "value"}},
				{Type: "resource_b", Provider: "test", Config: map[string]any{"key": "value"}},
				{ID: "c", Type: "resource_c", Provider: "test", Config: map[string]any{"a": "{{.Resource.a.id}}"}},
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sorted, err := topologicalSortResources(tt.resources)

			if tt.expectError {
				if err == nil {
					t.Errorf("expected error containing %q, got nil", tt.errorMsg)
					return
				}
				if tt.errorMsg != "" && !contains(err.Error(), tt.errorMsg) {
					t.Errorf("expected error containing %q, got %q", tt.errorMsg, err.Error())
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			if len(sorted) != len(tt.resources) {
				t.Errorf("expected %d resources, got %d", len(tt.resources), len(sorted))
			}

			// Verify dependency order
			indexMap := make(map[string]int)
			for i, res := range sorted {
				if res.ID != "" {
					indexMap[res.ID] = i
				}
			}

			for _, res := range sorted {
				if res.ID == "" {
					continue
				}
				deps := detectResourceDependencies(res.Config)
				for _, dep := range deps {
					if indexMap[dep] >= indexMap[res.ID] {
						t.Errorf("resource %q depends on %q, but %q appears after %q in sorted order", res.ID, dep, dep, res.ID)
					}
				}
			}
		})
	}
}
