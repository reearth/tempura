package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		wantErr     bool
		errContains string
	}{
		{
			name: "valid config with id",
			content: `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
    config:
      public_key: test-key
entitlements:
  - id: "^test:(.+)$"
    resources:
      - type: mongodbatlas_project
        provider: mongodb
        config:
          name: test
`,
			wantErr: false,
		},
		{
			name: "missing providers",
			content: `
entitlements:
  - id: "^test:(.+)$"
    resources:
      - type: mongodbatlas_project
        provider: mongodb
`,
			wantErr:     true,
			errContains: "at least one provider must be configured",
		},
		{
			name: "missing entitlements",
			content: `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
`,
			wantErr:     true,
			errContains: "at least one entitlement must be configured",
		},
		{
			name: "resource references unknown provider",
			content: `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
entitlements:
  - id: "^test:(.+)$"
    resources:
      - type: mongodbatlas_project
        provider: unknown
`,
			wantErr:     true,
			errContains: "provider \"unknown\" not found",
		},
		{
			name: "entitlement missing id",
			content: `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
entitlements:
  - resources:
      - type: mongodbatlas_project
        provider: mongodb
`,
			wantErr:     true,
			errContains: "'id' is required",
		},
		{
			name: "resource missing provider",
			content: `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
entitlements:
  - id: "^test:(.+)$"
    resources:
      - type: mongodbatlas_project
`,
			wantErr:     true,
			errContains: "provider is required",
		},
		{
			name: "entitlement missing resources",
			content: `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
entitlements:
  - id: "^test:(.+)$"
`,
			wantErr:     true,
			errContains: "at least one resource must be defined",
		},
		{
			name: "multiple resources",
			content: `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
entitlements:
  - id: "^test:(.+)$"
    resources:
      - type: mongodbatlas_project
        provider: mongodb
        config:
          name: project1
      - type: mongodbatlas_user
        provider: mongodb
        config:
          username: user1
`,
			wantErr: false,
		},
		{
			name: "mixed providers",
			content: `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
  - name: datadog
    source: datadog/datadog
    version: "3.0.0"
entitlements:
  - id: "^test:(.+)$"
    resources:
      - type: mongodbatlas_project
        provider: mongodb
        config:
          name: test
      - type: datadog_user
        provider: datadog
        config:
          email: test@example.com
`,
			wantErr: false,
		},
		{
			name:        "invalid yaml",
			content:     "invalid: yaml: content:",
			wantErr:     true,
			errContains: "failed to parse config file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			configPath := filepath.Join(tmpDir, "config.yaml")

			if err := os.WriteFile(configPath, []byte(tt.content), 0644); err != nil {
				t.Fatalf("failed to write config file: %v", err)
			}

			cfg, err := Load(context.Background(), configPath)
			if tt.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				} else if tt.errContains != "" && !contains(err.Error(), tt.errContains) {
					t.Errorf("error %q does not contain %q", err.Error(), tt.errContains)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if cfg == nil {
				t.Fatal("expected config, got nil")
			}
		})
	}
}

func TestLoad_FileNotFound(t *testing.T) {
	_, err := Load(context.Background(), "/nonexistent/path/config.yaml")
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr bool
	}{
		{
			name: "valid config",
			config: Config{
				Providers: []ProviderConfig{
					{Name: "test", Source: "test/provider", Version: "1.0.0"},
				},
				Entitlements: []EntitlementConfig{
					{
						ID: "^test$",
						Resources: []ResourceDefinition{
							{Type: "test_resource", Provider: "test"},
						},
					},
				},
				Store: StoreConfig{Type: "memory"},
			},
			wantErr: false,
		},
		{
			name: "empty providers",
			config: Config{
				Providers: []ProviderConfig{},
				Entitlements: []EntitlementConfig{
					{
						ID: "^test$",
						Resources: []ResourceDefinition{
							{Type: "test_resource", Provider: "test"},
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "empty entitlements",
			config: Config{
				Providers: []ProviderConfig{
					{Name: "test", Source: "test/provider"},
				},
				Entitlements: []EntitlementConfig{},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestLoad_EnvironmentVariableExpansion(t *testing.T) {
	t.Setenv("TEST_PUBLIC_KEY", "my-secret-key")
	t.Setenv("TEST_PROJECT_ID", "project-123")

	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	content := `
providers:
  - name: test
    source: test/provider
    version: "1.0.0"
    config:
      public_key: ${TEST_PUBLIC_KEY}
      project_id: $TEST_PROJECT_ID
entitlements:
  - id: "^test$"
    resources:
      - type: test_resource
        provider: test
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	cfg, err := Load(context.Background(), configPath)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	provider, ok := cfg.GetProvider("test")
	if !ok {
		t.Fatal("GetProvider() returned false, want true")
	}
	if provider.Config["public_key"] != "my-secret-key" {
		t.Errorf("public_key = %v, want my-secret-key", provider.Config["public_key"])
	}
	if provider.Config["project_id"] != "project-123" {
		t.Errorf("project_id = %v, want project-123", provider.Config["project_id"])
	}
}

func TestLoad_PreservesLiteralDollarValues(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	content := `
providers:
  - name: mongodbatlas
    source: mongodb/mongodbatlas
    version: "1.0.0"
entitlements:
  - id: "^mongodbatlas-read$"
    resources:
      - type: mongodbatlas_database_user
        provider: mongodbatlas
        config:
          auth_database_name: "$external"
          username: test@example.com
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	cfg, err := Load(context.Background(), configPath)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.Entitlements[0].Resources[0].Config["auth_database_name"]
	if got != "$external" {
		t.Errorf("auth_database_name = %q, want $external", got)
	}
}

func TestLoad_ProviderAlias(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	content := `
providers:
  - name: mongodb
    source: mongodb/mongodbatlas
    version: "1.0.0"
    config:
      public_key: base-key
      project_id: default-project
  - name: mongodb
    alias: dev
    source: mongodb/mongodbatlas
    version: "1.0.0"
    config:
      public_key: dev-key
      project_id: dev-project
  - name: mongodb
    alias: prod
    source: mongodb/mongodbatlas
    version: "1.0.0"
    config:
      public_key: prod-key
      project_id: prod-project
entitlements:
  - id: "^mongodb-dev:.*$"
    resources:
      - type: mongodbatlas_project_invitation
        provider: mongodb.dev
        config:
          username: test@example.com
  - id: "^mongodb-prod:.*$"
    resources:
      - type: mongodbatlas_project_invitation
        provider: mongodb.prod
        config:
          username: test@example.com
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	cfg, err := Load(context.Background(), configPath)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	// Test GetProvider for aliased providers
	devProvider, ok := cfg.GetProvider("mongodb.dev")
	if !ok {
		t.Fatal("GetProvider(mongodb.dev) returned false, want true")
	}
	if devProvider.Config["project_id"] != "dev-project" {
		t.Errorf("dev project_id = %v, want dev-project", devProvider.Config["project_id"])
	}

	prodProvider, ok := cfg.GetProvider("mongodb.prod")
	if !ok {
		t.Fatal("GetProvider(mongodb.prod) returned false, want true")
	}
	if prodProvider.Config["project_id"] != "prod-project" {
		t.Errorf("prod project_id = %v, want prod-project", prodProvider.Config["project_id"])
	}

	// Test GetProvider for default provider (no alias)
	defaultProvider, ok := cfg.GetProvider("mongodb")
	if !ok {
		t.Fatal("GetProvider(mongodb) returned false, want true")
	}
	if defaultProvider.Config["project_id"] != "default-project" {
		t.Errorf("default project_id = %v, want default-project", defaultProvider.Config["project_id"])
	}

	// Test ProviderMap
	providerMap := cfg.ProviderMap()
	if len(providerMap) != 3 {
		t.Errorf("ProviderMap len = %d, want 3", len(providerMap))
	}
	if _, ok := providerMap["mongodb"]; !ok {
		t.Error("ProviderMap missing 'mongodb'")
	}
	if _, ok := providerMap["mongodb.dev"]; !ok {
		t.Error("ProviderMap missing 'mongodb.dev'")
	}
	if _, ok := providerMap["mongodb.prod"]; !ok {
		t.Error("ProviderMap missing 'mongodb.prod'")
	}
}

func TestValidate_Vars(t *testing.T) {
	base := func() Config {
		return Config{
			Providers: []ProviderConfig{
				{Name: "test", Source: "test/provider", Version: "1.0.0"},
			},
			Entitlements: []EntitlementConfig{
				{
					ID: "^test$",
					Resources: []ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			Store: StoreConfig{Type: "memory"},
		}
	}

	tests := []struct {
		name        string
		vars        map[string]VarConfig
		wantErr     bool
		errContains string
	}{
		{
			name: "valid var",
			vars: map[string]VarConfig{
				"login": {
					Pattern:  `login:(?P<value>[a-zA-Z0-9_-]+)`,
					Required: true,
				},
			},
			wantErr: false,
		},
		{
			name: "missing pattern",
			vars: map[string]VarConfig{
				"bad": {Pattern: ""},
			},
			wantErr:     true,
			errContains: "pattern is required",
		},
		{
			name: "invalid regex",
			vars: map[string]VarConfig{
				"bad": {Pattern: "[invalid"},
			},
			wantErr:     true,
			errContains: "invalid pattern",
		},
		{
			name: "missing value capture group",
			vars: map[string]VarConfig{
				"bad": {Pattern: `github:([a-z]+)`},
			},
			wantErr:     true,
			errContains: `named capture group "value"`,
		},
		{
			name: "unsupported source",
			vars: map[string]VarConfig{
				"bad": {
					Pattern: `(?P<value>.+)`,
					Source:  "invalid_field",
				},
			},
			wantErr:     true,
			errContains: "unsupported source",
		},
		{
			name: "valid custom source",
			vars: map[string]VarConfig{
				"username": {
					Pattern: `(?P<value>[^@]+)`,
					Source:  "requester",
				},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base()
			cfg.Entitlements[0].Vars = tt.vars
			err := cfg.Validate()
			if tt.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				} else if tt.errContains != "" && !contains(err.Error(), tt.errContains) {
					t.Errorf("error %q does not contain %q", err.Error(), tt.errContains)
				}
			} else {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			}
		})
	}
}

func TestLoad_WithVars(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	content := `
providers:
  - name: github
    source: github/github
    version: "1.0.0"
entitlements:
  - id: "^github-(?P<team>[a-z-]+)$"
    vars:
      login:
        pattern: 'login:(?P<value>[a-zA-Z0-9_-]+)'
        required: true
    resources:
      - type: github_team_membership
        provider: github
        config:
          username: "{{.Vars.login}}"
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	cfg, err := Load(context.Background(), configPath)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if len(cfg.Entitlements) != 1 {
		t.Fatalf("expected 1 entitlement, got %d", len(cfg.Entitlements))
	}

	vars := cfg.Entitlements[0].Vars
	if len(vars) != 1 {
		t.Fatalf("expected 1 var, got %d", len(vars))
	}

	v, ok := vars["login"]
	if !ok {
		t.Fatal("expected login var")
	}
	if !v.Required {
		t.Error("expected login to be required")
	}
	if v.Pattern != `login:(?P<value>[a-zA-Z0-9_-]+)` {
		t.Errorf("pattern = %q, unexpected", v.Pattern)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestLoadConditionValidation(t *testing.T) {
	for _, tt := range []struct {
		name, condition string
		valid           bool
	}{
		{"allow list", "project: {in: [prod]}", true},
		{"empty allow list", "project: {in: []}", false},
		{"empty deny list", "project: {not_in: []}", false},
		{"missing operator", "requester: {}", false},
		{"multiple operators", "location: {equals: global, in: [global]}", false},
		{"unknown operator", "project: {equal: prod}", false},
		{"unknown field", "projects: {not_equals: dev}", false},
		{"invalid regex", "requester: {regex: '['}", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			data := `
providers: [{name: example, source: test/example, version: "1.0.0"}]
entitlements:
  - id: ^demo$
    conditions:
      ` + tt.condition + `
    resources:
      - {type: example_user, provider: example, config: {arbitrary: true}}
`
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(t.Context(), path); (err == nil) != tt.valid {
				t.Fatalf("Load error = %v, want valid=%t", err, tt.valid)
			}
		})
	}
}
