package mapper

import (
	"testing"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/pam"
)

func benchEntitlements() []config.EntitlementConfig {
	return []config.EntitlementConfig{{
		ID: "^mongodb-atlas-(?P<role>.+)$",
		Vars: map[string]config.VarConfig{
			"login": {Pattern: `login:(?P<value>[a-zA-Z0-9_-]+)`},
		},
		Resources: []config.ResourceDefinition{
			{
				ID:       "user",
				Type:     "mongodbatlas_database_user",
				Provider: "mongodb",
				Contexts: []config.ContextDefinition{{
					ID:     "project",
					Source: "mongodbatlas_project",
					Config: map[string]any{"name": "{{.Grant.Project}}"},
				}},
				Config: map[string]any{
					"username":           "{{.Grant.Requester}}",
					"project_id":         "{{.Context.project.project_id}}",
					"auth_database_name": "$external",
					"roles": []any{
						map[string]any{"role_name": "{{.Captures.role}}", "database_name": "admin"},
					},
					"labels": []any{
						map[string]any{"key": "grant", "value": "{{.Grant.GrantID}}"},
						map[string]any{"key": "login", "value": "{{.Vars.login}}"},
					},
				},
				ResourceID: "{{.Context.project.project_id}}-{{.Grant.Requester}}-$external",
			},
			{
				Type:     "mongodbatlas_project_ip_access_list",
				Provider: "mongodb",
				Config: map[string]any{
					"project_id": "{{.Context.project.project_id}}",
					"comment":    "{{.Resource.user.username}}",
				},
			},
		},
	}}
}

func BenchmarkMapper_Map(b *testing.B) {
	m, err := New(benchEntitlements())
	if err != nil {
		b.Fatalf("New() error = %v", err)
	}
	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "my-project",
		Location:      "global",
		EntitlementID: "mongodb-atlas-readWrite",
		Requester:     "user@example.com",
		Justification: "Need access. login:octocat",
	}

	b.ReportAllocs()
	for b.Loop() {
		_, err := m.Map(grant)
		if err != nil {
			b.Fatalf("Map() error = %v", err)
		}
	}
}
