package mapper

import (
	"testing"
	"time"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/pam"
)

func TestNew(t *testing.T) {
	tests := []struct {
		name         string
		entitlements []config.EntitlementConfig
		wantErr      bool
	}{
		{
			name: "valid entitlements",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^mongodb-atlas-(?P<role>[a-z0-9-]+)$",
					Resources: []config.ResourceDefinition{
						{Type: "mongodbatlas_project", Provider: "mongodb"},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "invalid regex pattern",
			entitlements: []config.EntitlementConfig{
				{
					ID: "[invalid",
					Resources: []config.ResourceDefinition{
						{Type: "mongodbatlas_project", Provider: "mongodb"},
					},
				},
			},
			wantErr: true,
		},
		{
			name:         "empty entitlements",
			entitlements: []config.EntitlementConfig{},
			wantErr:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.entitlements)
			if (err != nil) != tt.wantErr {
				t.Errorf("New() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestMapper_Map(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^mongodb-atlas-(?P<role>[a-z0-9-]+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "mongodbatlas_project_invitation",
					Provider: "mongodb",
					Config: map[string]any{
						"username": "{{.Grant.Requester}}",
						"role":     "{{.Captures.role}}",
					},
					OnRevoke: config.OnRevokeConfig{
						Action: "delete",
					},
				},
			},
		},
		{
			ID: "^datadog-(?P<team>[a-z0-9-]+)-(?P<role>[a-z0-9-]+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "datadog_user",
					Provider: "datadog",
					Config: map[string]any{
						"email": "{{.Grant.Requester}}",
						"team":  "{{.Captures.team}}",
						"role":  "{{.Captures.role}}",
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	tests := []struct {
		name             string
		grant            *pam.GrantEvent
		wantProvider     string
		wantResourceType string
		wantConfig       map[string]any
		wantCaptures     map[string]string
		wantErr          bool
	}{
		{
			name: "matches mongodb pattern",
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "mongodb-atlas-reader",
				Requester:     "user@example.com",
			},
			wantProvider:     "mongodb",
			wantResourceType: "mongodbatlas_project_invitation",
			wantConfig: map[string]any{
				"username": "user@example.com",
				"role":     "reader",
			},
			wantCaptures: map[string]string{
				"role": "reader",
				"_1":   "reader",
			},
			wantErr: false,
		},
		{
			name: "matches datadog pattern with multiple captures",
			grant: &pam.GrantEvent{
				GrantID:       "grant-2",
				EntitlementID: "datadog-engineering-admin",
				Requester:     "admin@example.com",
			},
			wantProvider:     "datadog",
			wantResourceType: "datadog_user",
			wantConfig: map[string]any{
				"email": "admin@example.com",
				"team":  "engineering",
				"role":  "admin",
			},
			wantCaptures: map[string]string{
				"team": "engineering",
				"role": "admin",
				"_1":   "engineering",
				"_2":   "admin",
			},
			wantErr: false,
		},
		{
			name: "no matching pattern",
			grant: &pam.GrantEvent{
				GrantID:       "grant-3",
				EntitlementID: "unknown:something",
				Requester:     "user@example.com",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := m.Map(tt.grant)
			if tt.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if len(results) == 0 {
				t.Fatal("expected at least one result")
			}

			result := results[0]
			if result.Provider != tt.wantProvider {
				t.Errorf("Provider = %q, want %q", result.Provider, tt.wantProvider)
			}
			if result.ResourceType != tt.wantResourceType {
				t.Errorf("ResourceType = %q, want %q", result.ResourceType, tt.wantResourceType)
			}

			for k, want := range tt.wantConfig {
				got, ok := result.Config[k]
				if !ok {
					t.Errorf("Config missing key %q", k)
					continue
				}
				if got != want {
					t.Errorf("Config[%q] = %v, want %v", k, got, want)
				}
			}

			for k, want := range tt.wantCaptures {
				got, ok := result.Captures[k]
				if !ok {
					t.Errorf("Captures missing key %q", k)
					continue
				}
				if got != want {
					t.Errorf("Captures[%q] = %q, want %q", k, got, want)
				}
			}
		})
	}
}

func TestMapper_Map_DefersContextTemplates(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^mongodbatlas-tempura-prod-read$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "mongodbatlas_database_user",
					Provider: "mongodbatlas",
					Contexts: []config.ContextDefinition{
						{
							ID:     "project",
							Source: "mongodbatlas_project",
							Config: map[string]any{"name": "tempura-prod"},
						},
					},
					Config: map[string]any{
						"username":   "oidc|{{.Grant.Requester}}",
						"project_id": "{{.Context.project.project_id}}",
					},
					ResourceID: "{{.Context.project.project_id}}/{{.ResourceConfig.username}}/db",
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "mongodbatlas-tempura-prod-read",
		Requester:     "user@example.com",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("Map() should leave Context templates for later, got error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d mappings, want 1", len(results))
	}
	if got := results[0].Config["username"]; got != "oidc|user@example.com" {
		t.Errorf("username = %v, want oidc|user@example.com", got)
	}
	if got := results[0].Config["project_id"]; got != "{{.Context.project.project_id}}" {
		t.Errorf("project_id = %v, want deferred template", got)
	}
}

func TestMapper_Map_NestedConfig(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^test:(?P<name>.+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "test_resource",
					Provider: "test",
					Config: map[string]any{
						"name": "{{.Captures.name}}",
						"nested": map[string]any{
							"requester": "{{.Grant.Requester}}",
							"deep": map[string]any{
								"value": "{{.Grant.Justification}}",
							},
						},
						"list": []any{
							"{{.Grant.Requester}}",
							"static",
						},
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "test:my-resource",
		Requester:     "user@example.com",
		Justification: "testing",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) == 0 {
		t.Fatal("expected at least one result")
	}
	result := results[0]

	if result.Config["name"] != "my-resource" {
		t.Errorf("name = %v, want my-resource", result.Config["name"])
	}

	nested, ok := result.Config["nested"].(map[string]any)
	if !ok {
		t.Fatal("nested is not a map")
	}
	if nested["requester"] != "user@example.com" {
		t.Errorf("nested.requester = %v, want user@example.com", nested["requester"])
	}

	deep, ok := nested["deep"].(map[string]any)
	if !ok {
		t.Fatal("deep is not a map")
	}
	if deep["value"] != "testing" {
		t.Errorf("deep.value = %v, want testing", deep["value"])
	}

	list, ok := result.Config["list"].([]any)
	if !ok {
		t.Fatal("list is not a slice")
	}
	if len(list) != 2 {
		t.Fatalf("list length = %d, want 2", len(list))
	}
	if list[0] != "user@example.com" {
		t.Errorf("list[0] = %v, want user@example.com", list[0])
	}
}

func TestMapper_Map_OnRevokeConfig(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^test:(?P<name>.+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "test_resource",
					Provider: "test",
					Config: map[string]any{
						"name": "{{.Captures.name}}",
					},
					OnRevoke: config.OnRevokeConfig{
						Action: "update",
						UpdateConfig: map[string]any{
							"disabled":    true,
							"disabled_by": "{{.Grant.Requester}}",
						},
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "test:my-resource",
		Requester:     "user@example.com",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) == 0 {
		t.Fatal("expected at least one result")
	}
	result := results[0]

	if result.OnRevoke.Action != "update" {
		t.Errorf("OnRevoke.Action = %q, want update", result.OnRevoke.Action)
	}

	if result.OnRevoke.UpdateConfig["disabled_by"] != "user@example.com" {
		t.Errorf("OnRevoke.UpdateConfig[disabled_by] = %v, want user@example.com", result.OnRevoke.UpdateConfig["disabled_by"])
	}
}

func TestMapper_Map_AllGrantFields(t *testing.T) {
	now := time.Now()
	entitlements := []config.EntitlementConfig{
		{
			ID: "^test$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "test_resource",
					Provider: "test",
					Config: map[string]any{
						"grant_id":      "{{.Grant.GrantID}}",
						"entitlement":   "{{.Grant.EntitlementID}}",
						"requester":     "{{.Grant.Requester}}",
						"justification": "{{.Grant.Justification}}",
						"approver":      "{{.Grant.Approver}}",
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		EntitlementID: "test",
		Requester:     "user@example.com",
		Justification: "Need access",
		Approver:      "admin@example.com",
		ApprovedAt:    now,
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) == 0 {
		t.Fatal("expected at least one result")
	}
	result := results[0]

	expected := map[string]string{
		"grant_id":      "grant-123",
		"entitlement":   "test",
		"requester":     "user@example.com",
		"justification": "Need access",
		"approver":      "admin@example.com",
	}

	for k, want := range expected {
		got, ok := result.Config[k].(string)
		if !ok {
			t.Errorf("Config[%q] is not a string", k)
			continue
		}
		if got != want {
			t.Errorf("Config[%q] = %q, want %q", k, got, want)
		}
	}
}

func TestMapper_Map_MultipleResources(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^multi:(?P<name>.+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "type_a",
					Provider: "provider_a",
					Config: map[string]any{
						"name":      "{{.Captures.name}}",
						"requester": "{{.Grant.Requester}}",
					},
					OnRevoke: config.OnRevokeConfig{Action: "delete"},
				},
				{
					Type:     "type_b",
					Provider: "provider_b",
					Config: map[string]any{
						"alias": "{{.Captures.name}}-alias",
					},
					OnRevoke: config.OnRevokeConfig{
						Action: "update",
						UpdateConfig: map[string]any{
							"disabled": true,
						},
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "multi:my-resource",
		Requester:     "user@example.com",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("Map() error = %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	// First resource
	if results[0].ResourceType != "type_a" {
		t.Errorf("results[0].ResourceType = %q, want type_a", results[0].ResourceType)
	}
	if results[0].Provider != "provider_a" {
		t.Errorf("results[0].Provider = %q, want provider_a", results[0].Provider)
	}
	if results[0].Config["name"] != "my-resource" {
		t.Errorf("results[0].Config[name] = %v, want my-resource", results[0].Config["name"])
	}
	if results[0].Config["requester"] != "user@example.com" {
		t.Errorf("results[0].Config[requester] = %v, want user@example.com", results[0].Config["requester"])
	}
	if results[0].OnRevoke.Action != "delete" {
		t.Errorf("results[0].OnRevoke.Action = %q, want delete", results[0].OnRevoke.Action)
	}

	// Second resource
	if results[1].ResourceType != "type_b" {
		t.Errorf("results[1].ResourceType = %q, want type_b", results[1].ResourceType)
	}
	if results[1].Provider != "provider_b" {
		t.Errorf("results[1].Provider = %q, want provider_b", results[1].Provider)
	}
	if results[1].Config["alias"] != "my-resource-alias" {
		t.Errorf("results[1].Config[alias] = %v, want my-resource-alias", results[1].Config["alias"])
	}
	if results[1].OnRevoke.Action != "update" {
		t.Errorf("results[1].OnRevoke.Action = %q, want update", results[1].OnRevoke.Action)
	}
	if results[1].OnRevoke.UpdateConfig["disabled"] != true {
		t.Error("results[1].OnRevoke.UpdateConfig[disabled] should be true")
	}

	// Both should share the same captures
	if results[0].Captures["name"] != "my-resource" || results[1].Captures["name"] != "my-resource" {
		t.Error("both results should have same captures")
	}
}

func TestMapper_Map_MixedProviders(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^mixed:(?P<name>.+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "mongodbatlas_project",
					Provider: "mongodb",
					Config: map[string]any{
						"name": "{{.Captures.name}}",
					},
				},
				{
					Type:     "datadog_user",
					Provider: "datadog",
					Config: map[string]any{
						"email": "{{.Grant.Requester}}",
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "mixed:my-resource",
		Requester:     "user@example.com",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("Map() error = %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	if results[0].Provider != "mongodb" {
		t.Errorf("results[0].Provider = %q, want mongodb", results[0].Provider)
	}
	if results[0].ResourceType != "mongodbatlas_project" {
		t.Errorf("results[0].ResourceType = %q, want mongodbatlas_project", results[0].ResourceType)
	}

	if results[1].Provider != "datadog" {
		t.Errorf("results[1].Provider = %q, want datadog", results[1].Provider)
	}
	if results[1].ResourceType != "datadog_user" {
		t.Errorf("results[1].ResourceType = %q, want datadog_user", results[1].ResourceType)
	}
}

func TestMapper_Map_Conditions(t *testing.T) {
	tests := []struct {
		name         string
		entitlements []config.EntitlementConfig
		grant        *pam.GrantEvent
		wantMatch    bool
	}{
		{
			name: "condition equals match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project": {Equals: "prod-project"},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "prod-project",
			},
			wantMatch: true,
		},
		{
			name: "condition equals no match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project": {Equals: "prod-project"},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "dev-project",
			},
			wantMatch: false,
		},
		{
			name: "condition regex match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project": {Regex: "^prod-.*"},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "prod-us-east1",
			},
			wantMatch: true,
		},
		{
			name: "condition regex no match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project": {Regex: "^prod-.*"},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "dev-us-east1",
			},
			wantMatch: false,
		},
		{
			name: "condition in match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"location": {In: []string{"us-central1", "us-east1"}},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Location:      "us-central1",
			},
			wantMatch: true,
		},
		{
			name: "condition in no match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"location": {In: []string{"us-central1", "us-east1"}},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Location:      "europe-west1",
			},
			wantMatch: false,
		},
		{
			name: "condition not_in match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project": {NotIn: []string{"dev-project", "staging-project"}},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "prod-project",
			},
			wantMatch: true,
		},
		{
			name: "condition not_in no match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project": {NotIn: []string{"dev-project", "staging-project"}},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "dev-project",
			},
			wantMatch: false,
		},
		{
			name: "condition not_equals match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project": {NotEquals: "blocked-project"},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "allowed-project",
			},
			wantMatch: true,
		},
		{
			name: "multiple conditions all match",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project":  {Regex: "^prod-.*"},
						"location": {In: []string{"us-central1", "us-east1"}},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "prod-main",
				Location:      "us-central1",
			},
			wantMatch: true,
		},
		{
			name: "multiple conditions one fails",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project":  {Regex: "^prod-.*"},
						"location": {In: []string{"us-central1", "us-east1"}},
					},
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "prod-main",
				Location:      "europe-west1",
			},
			wantMatch: false,
		},
		{
			name: "fallback to next entitlement when conditions fail",
			entitlements: []config.EntitlementConfig{
				{
					ID: "^test$",
					Conditions: map[string]config.Condition{
						"project": {Equals: "prod-project"},
					},
					Resources: []config.ResourceDefinition{
						{Type: "prod_resource", Provider: "prod"},
					},
				},
				{
					ID: "^test$",
					Resources: []config.ResourceDefinition{
						{Type: "default_resource", Provider: "default"},
					},
				},
			},
			grant: &pam.GrantEvent{
				GrantID:       "grant-1",
				EntitlementID: "test",
				Project:       "dev-project",
			},
			wantMatch: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := New(tt.entitlements)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}

			results, err := m.Map(tt.grant)
			if tt.wantMatch {
				if err != nil {
					t.Errorf("Map() error = %v, expected match", err)
				}
				if len(results) == 0 {
					t.Error("expected results, got none")
				}
			} else {
				if err == nil {
					t.Error("expected no match, but got results")
				}
			}
		})
	}
}

func TestMapper_Map_Conditions_FallbackToDefault(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^test$",
			Conditions: map[string]config.Condition{
				"project": {Equals: "prod-project"},
			},
			Resources: []config.ResourceDefinition{
				{Type: "prod_resource", Provider: "prod"},
			},
		},
		{
			ID: "^test$",
			Resources: []config.ResourceDefinition{
				{Type: "default_resource", Provider: "default"},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "test",
		Project:       "dev-project",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("Map() error = %v", err)
	}

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}

	if results[0].ResourceType != "default_resource" {
		t.Errorf("ResourceType = %q, want default_resource", results[0].ResourceType)
	}
}

func TestNew_InvalidConditionRegex(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^test$",
			Conditions: map[string]config.Condition{
				"project": {Regex: "[invalid"},
			},
			Resources: []config.ResourceDefinition{
				{Type: "test_resource", Provider: "test"},
			},
		},
	}

	_, err := New(entitlements)
	if err == nil {
		t.Error("expected error for invalid condition regex")
	}
}

func TestMapper_Map_Vars(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^github-(?P<team>[a-z-]+)$",
			Vars: map[string]config.VarConfig{
				"login": {
					Pattern:  `login:(?P<value>[a-zA-Z0-9_-]+)`,
					Required: true,
				},
			},
			Resources: []config.ResourceDefinition{
				{
					Type:     "github_team_membership",
					Provider: "github",
					Config: map[string]any{
						"username": "{{.Vars.login}}",
						"team":     "{{.Captures.team}}",
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	t.Run("extracts var from justification", func(t *testing.T) {
		grant := &pam.GrantEvent{
			GrantID:       "grant-1",
			EntitlementID: "github-platform",
			Requester:     "user@example.com",
			Justification: "Need access. login:octocat",
		}

		results, err := m.Map(grant)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if len(results) != 1 {
			t.Fatalf("expected 1 result, got %d", len(results))
		}

		if results[0].Config["username"] != "octocat" {
			t.Errorf("Config[username] = %v, want octocat", results[0].Config["username"])
		}
		if results[0].Config["team"] != "platform" {
			t.Errorf("Config[team] = %v, want platform", results[0].Config["team"])
		}
		if results[0].Vars["login"] != "octocat" {
			t.Errorf("Vars[login] = %v, want octocat", results[0].Vars["login"])
		}
	})

	t.Run("fails when required var is missing", func(t *testing.T) {
		grant := &pam.GrantEvent{
			GrantID:       "grant-2",
			EntitlementID: "github-platform",
			Requester:     "user@example.com",
			Justification: "Need access for project work",
		}

		_, err := m.Map(grant)
		if err == nil {
			t.Fatal("expected error for missing required var")
		}
		if !contains(err.Error(), "required var") {
			t.Errorf("error %q does not mention 'required var'", err.Error())
		}
	})
}

func TestMapper_Map_Vars_OptionalVar(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^test$",
			Vars: map[string]config.VarConfig{
				"nickname": {
					Pattern:  `nickname:(?P<value>[a-zA-Z0-9_-]+)`,
					Required: false,
				},
			},
			Resources: []config.ResourceDefinition{
				{
					Type:     "test_resource",
					Provider: "test",
					Config: map[string]any{
						"requester": "{{.Grant.Requester}}",
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "test",
		Requester:     "user@example.com",
		Justification: "No vars here",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}

	if results[0].Config["requester"] != "user@example.com" {
		t.Errorf("Config[requester] = %v, want user@example.com", results[0].Config["requester"])
	}
}

func TestMapper_Map_Vars_CustomSource(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^test$",
			Vars: map[string]config.VarConfig{
				"username": {
					Pattern: `(?P<value>[^@]+)`,
					Source:  "requester",
				},
			},
			Resources: []config.ResourceDefinition{
				{
					Type:     "test_resource",
					Provider: "test",
					Config: map[string]any{
						"name": "{{.Vars.username}}",
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "test",
		Requester:     "alice@example.com",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}

	if results[0].Config["name"] != "alice" {
		t.Errorf("Config[name] = %v, want alice", results[0].Config["name"])
	}
}

func TestMapper_Map_Vars_MultipleVars(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^multi-service$",
			Vars: map[string]config.VarConfig{
				"login": {
					Pattern:  `github:(?P<value>[a-zA-Z0-9_-]+)`,
					Required: true,
				},
				"slack_id": {
					Pattern:  `slack:(?P<value>[A-Z0-9]+)`,
					Required: true,
				},
			},
			Resources: []config.ResourceDefinition{
				{
					Type:     "test_resource",
					Provider: "test",
					Config: map[string]any{
						"github_user": "{{.Vars.login}}",
						"slack_user":  "{{.Vars.slack_id}}",
					},
				},
			},
		},
	}

	m, err := New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-1",
		EntitlementID: "multi-service",
		Requester:     "user@example.com",
		Justification: "Need access github:octocat slack:U12345",
	}

	results, err := m.Map(grant)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if results[0].Config["github_user"] != "octocat" {
		t.Errorf("Config[github_user] = %v, want octocat", results[0].Config["github_user"])
	}
	if results[0].Config["slack_user"] != "U12345" {
		t.Errorf("Config[slack_user] = %v, want U12345", results[0].Config["slack_user"])
	}
}

func TestNew_InvalidVarPattern(t *testing.T) {
	entitlements := []config.EntitlementConfig{
		{
			ID: "^test$",
			Vars: map[string]config.VarConfig{
				"bad": {Pattern: "[invalid"},
			},
			Resources: []config.ResourceDefinition{
				{Type: "test_resource", Provider: "test"},
			},
		},
	}

	_, err := New(entitlements)
	if err == nil {
		t.Error("expected error for invalid var pattern")
	}
}

func TestNewRejectsInvalidContextDependencies(t *testing.T) {
	for _, value := range []string{"{{.Context.missing.id}}", "{{.Context.team.id}}", "{{"} {
		_, err := New([]config.EntitlementConfig{{ID: "demo", Resources: []config.ResourceDefinition{{
			Config:   map[string]any{"role": "{{.Context.team.id}}"},
			Contexts: []config.ContextDefinition{{ID: "team", Config: map[string]any{"name": value}}},
		}}}})
		if err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}
