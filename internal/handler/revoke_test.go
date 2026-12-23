package handler

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/provider"
	"github.com/reearth/tempura/internal/store"
)

func TestGrantHandler_HandleGrantRevoked_Delete(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
		Resources: []store.ResourceState{
			{
				ResourceID:   "resource-456",
				ResourceType: "test_resource",
				Provider:     "test",
				OnRevoke: config.OnRevokeConfig{
					Action: "delete",
				},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
	}

	err := handler.HandleGrantRevoked(ctx, grant)
	if err != nil {
		t.Fatalf("HandleGrantRevoked() error = %v", err)
	}

	if !mockP.deleteCalled {
		t.Error("DeleteResource not called")
	}
	if mockP.lastID != "resource-456" {
		t.Errorf("resource ID = %q, want resource-456", mockP.lastID)
	}

	key, err := store.StateKey(grant.Project, grant.Location, grant.EntitlementID, grant.GrantID)
	if err != nil {
		t.Fatalf("StateKey() error = %v", err)
	}
	state, err := grantStore.GetGrantState(ctx, key)
	if err != nil {
		t.Fatalf("GetGrantState() error = %v", err)
	}
	if state == nil || state.Phase != store.Completed || len(state.Resources) != 0 {
		t.Fatalf("want completion marker without resources, got %+v", state)
	}
}

func TestGrantHandler_HandleGrantRevoked_Update(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "update:test",
		Resources: []store.ResourceState{
			{
				ResourceID:   "resource-456",
				ResourceType: "update_resource",
				Provider:     "test",
				OnRevoke: config.OnRevokeConfig{
					Action: "update",
					UpdateConfig: map[string]any{
						"disabled": true,
					},
				},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "update:test",
	}

	err := handler.HandleGrantRevoked(ctx, grant)
	if err != nil {
		t.Fatalf("HandleGrantRevoked() error = %v", err)
	}

	if !mockP.updateCalled {
		t.Error("UpdateResource not called")
	}
	if mockP.lastConfig["disabled"] != true {
		t.Error("disabled should be true in update config")
	}
}

func TestGrantHandler_HandleGrantRevoked_NoState(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupTestHandler(t, mockP)
	ctx := context.Background()

	grant := &pam.GrantEvent{
		GrantID:       "nonexistent",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
	}

	err := handler.HandleGrantRevoked(ctx, grant)
	if err != nil {
		t.Fatalf("HandleGrantRevoked() error = %v", err)
	}

	if mockP.deleteCalled || mockP.updateCalled {
		t.Error("should not call provider when no state exists")
	}
}

func TestGrantHandler_HandleGrantRevoked_DeleteError(t *testing.T) {
	mockP := &mockProvider{deleteErr: errors.New("delete failed")}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
		Resources: []store.ResourceState{
			{
				ResourceID:   "resource-456",
				ResourceType: "test_resource",
				Provider:     "test",
				OnRevoke: config.OnRevokeConfig{
					Action: "delete",
				},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
	}

	err := handler.HandleGrantRevoked(ctx, grant)
	if err == nil {
		t.Error("expected error when delete fails")
	}
}

func TestGrantHandler_HandleGrantRevoked_UpdateError(t *testing.T) {
	mockP := &mockProvider{updateErr: errors.New("update failed")}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "update:test",
		Resources: []store.ResourceState{
			{
				ResourceID:   "resource-456",
				ResourceType: "update_resource",
				Provider:     "test",
				OnRevoke: config.OnRevokeConfig{
					Action: "update",
					UpdateConfig: map[string]any{
						"disabled": true,
					},
				},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "update:test",
	}

	err := handler.HandleGrantRevoked(ctx, grant)
	if err == nil {
		t.Error("expected error when update fails")
	}
}

func TestGrantHandler_HandleGrantRevoked_DefaultAction(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
		Resources: []store.ResourceState{
			{
				ResourceID:   "resource-456",
				ResourceType: "test_resource",
				Provider:     "test",
				OnRevoke: config.OnRevokeConfig{
					Action: "unknown_action",
				},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
	}

	err := handler.HandleGrantRevoked(ctx, grant)
	if err != nil {
		t.Fatalf("HandleGrantRevoked() error = %v", err)
	}

	if !mockP.deleteCalled {
		t.Error("DeleteResource should be called as default action")
	}
	if mockP.lastID != "resource-456" {
		t.Errorf("resource ID = %q, want resource-456", mockP.lastID)
	}
}

func TestGrantHandler_HandleGrantRevoked_AtlasDatabaseUserImportID(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	identity := "YXV0aF9kYXRhYmFzZV9uYW1l:JGV4dGVybmFs-cHJvamVjdF9pZA==:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3-dXNlcm5hbWU=:ODlhYmNkZWYwMTIzNDU2Nzg5YWJjZGVmL2dvb2dsZS1hcHBzfHVzZXJAZXhhbXBsZS5jb20="
	grantState := &store.GrantState{
		GrantID:       "00000000-0000-4000-8000-000000000002",
		Project:       "tempura-prod",
		Location:      "global",
		EntitlementID: "mongodbatlas-tempura-prod-read",
		Resources: []store.ResourceState{
			{
				ResourceID:   identity,
				ResourceType: "mongodbatlas_database_user",
				Provider:     "test",
				OnRevoke:     config.OnRevokeConfig{Action: "delete"},
				Attributes: map[string]any{
					"project_id":         "0123456789abcdef01234567",
					"username":           "89abcdef0123456789abcdef/google-apps|user@example.com",
					"auth_database_name": "$external",
				},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	err := handler.HandleGrantRevoked(ctx, &pam.GrantEvent{
		GrantID:       grantState.GrantID,
		Project:       grantState.Project,
		Location:      grantState.Location,
		EntitlementID: grantState.EntitlementID,
	})
	if err != nil {
		t.Fatalf("HandleGrantRevoked() error = %v", err)
	}

	if !mockP.deleteWithState {
		t.Error("expected DeleteResourceWithState for persisted Atlas attributes")
	}
	if mockP.importAndDelete {
		t.Error("ImportAndDelete should not run when saved-state delete succeeds")
	}
	want := "0123456789abcdef01234567-89abcdef0123456789abcdef/google-apps|user@example.com-$external"
	if mockP.lastID != want {
		t.Errorf("import ID = %q, want %q", mockP.lastID, want)
	}
}

func TestGrantHandler_HandleGrantRevoked_AtlasImportFallback(t *testing.T) {
	mockP := &mockProvider{deleteErr: errors.New("apply destroy failed")}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "mongodbatlas-read",
		Resources: []store.ResourceState{
			{
				ResourceID:   "framework-identity",
				ResourceType: "mongodbatlas_database_user",
				Provider:     "test",
				OnRevoke:     config.OnRevokeConfig{Action: "delete"},
				Attributes: map[string]any{
					"project_id":         "abc",
					"username":           "oidc|user@example.com",
					"auth_database_name": "$external",
				},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	err := handler.HandleGrantRevoked(ctx, &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "mongodbatlas-read",
	})
	if err == nil {
		t.Fatal("expected error when both delete paths fail")
	}
	if !mockP.deleteWithState || !mockP.importAndDelete {
		t.Error("expected saved-state delete then import-and-delete fallback")
	}
	want := "abc-oidc|user@example.com-$external"
	if mockP.lastID != want {
		t.Errorf("import ID = %q, want %q", mockP.lastID, want)
	}
}

func TestGrantHandler_HandleGrantRevoked_NoStateUsesImportNotSavedState(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupTestHandler(t, mockP)
	ctx := context.Background()

	err := handler.HandleGrantRevoked(ctx, &pam.GrantEvent{
		GrantID: "grant-no-state",
		Status:  pam.GrantStatusEnded, AccessGrantedAt: time.Now().Add(-time.Hour),
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "atlas-user:read",
		Requester:     "user@example.com",
	})
	if err != nil {
		t.Fatalf("HandleGrantRevoked() error = %v", err)
	}

	if mockP.deleteWithState {
		t.Error("stateless revoke must not DeleteResourceWithState from mapping config")
	}
	if !mockP.importAndDelete {
		t.Error("stateless revoke should ImportAndDelete")
	}
	if mockP.lastID != "user@example.com-$external" {
		t.Errorf("import ID = %q, want user@example.com-$external", mockP.lastID)
	}
}

func TestGrantHandler_HandleGrantRevoked_UnresolvedAttributesSkipSavedState(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
		Resources: []store.ResourceState{
			{
				ResourceID:   "user@example.com-$external",
				ResourceType: "mongodbatlas_database_user",
				Provider:     "test",
				OnRevoke:     config.OnRevokeConfig{Action: "delete"},
				Attributes: map[string]any{
					"id":                 "user@example.com-$external",
					"project_id":         "{{.Context.project.project_id}}",
					"username":           "user@example.com",
					"auth_database_name": "$external",
				},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	err := handler.HandleGrantRevoked(ctx, &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
	})
	if err != nil {
		t.Fatalf("HandleGrantRevoked() error = %v", err)
	}

	if mockP.deleteWithState {
		t.Error("unresolved attributes must not be used as destroy state")
	}
	if !mockP.importAndDelete {
		t.Error("expected ImportAndDelete when saved attributes are incomplete")
	}
}

func TestHasPersistedDeleteState(t *testing.T) {
	tests := []struct {
		name  string
		attrs map[string]any
		want  bool
	}{
		{name: "nil", attrs: nil, want: false},
		{name: "empty", attrs: map[string]any{}, want: false},
		{
			name: "create state",
			attrs: map[string]any{
				"project_id":         "abc",
				"username":           "user@example.com",
				"auth_database_name": "$external",
			},
			want: true,
		},
		{
			name: "unresolved context template",
			attrs: map[string]any{
				"id":         "user@example.com-$external",
				"project_id": "{{.Context.project.project_id}}",
				"username":   "user@example.com",
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasPersistedDeleteState(tt.attrs); got != tt.want {
				t.Errorf("hasPersistedDeleteState() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRevokeDeletesChildrenBeforeParents(t *testing.T) {
	p := &cancelingProvider{mockProvider: &mockProvider{}}
	h, states := setupTestHandler(t, p.mockProvider)
	manager := provider.NewManager(providerFactoryFunc(func() provider.Provider { return p }), h.logger)
	manager.RegisterProvider(config.ProviderConfig{Name: "test"})
	h.providerManager = manager
	g := &pam.GrantEvent{GrantID: "g", Project: "demo", Location: "global", EntitlementID: "demo"}
	state := &store.GrantState{GrantID: g.GrantID, Project: g.Project, Location: g.Location, EntitlementID: g.EntitlementID, Resources: []store.ResourceState{
		{Provider: "test", ResourceID: "parent"}, {Provider: "test", ResourceID: "child"},
	}}
	if err := states.SaveGrantState(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if err := h.HandleGrantRevoked(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.deleted, []string{"child", "parent"}) {
		t.Fatalf("deleted %v", p.deleted)
	}
}

func TestRecoveryRequiresLiveActivation(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name      string
		status    pam.GrantStatus
		activated time.Time
		readErr   error
	}{
		{"denied", pam.GrantStatusDenied, now, nil},
		{"failed", pam.GrantStatusActivationFailed, now, nil},
		{"withdrawn before activation", pam.GrantStatusWithdrawn, time.Time{}, nil},
		{"no activation history", pam.GrantStatusEnded, time.Time{}, nil},
		{"missing from PAM", pam.GrantStatusEnded, now, pam.ErrNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &mockProvider{}
			live := &pam.GrantEvent{Status: tt.status, Requester: "user@example.com", AccessGrantedAt: tt.activated}
			h, _ := setupTestHandlerWithReader(t, p, &stubGrantReader{grant: live, err: tt.readErr})
			event := &pam.GrantEvent{Project: "project", Location: "global", EntitlementID: "atlas-user:read", GrantID: "old", Requester: "audit@example.org", AccessGrantedAt: now, Status: pam.GrantStatusEnded}
			if err := h.Handle(t.Context(), event); err != nil {
				t.Fatal(err)
			}
			if p.deleteCalled || p.updateCalled {
				t.Fatal("unverified grant modified a resource")
			}
		})
	}
}

func TestRecoveryChecksOwnershipAndIgnoresRedelivery(t *testing.T) {
	for _, tt := range []struct {
		name, requester, id string
		wantDelete          bool
	}{
		{"same requester", "user@example.com", "opaque", false},
		{"same import ID", "someone@example.com", "user@example.com-$external", false},
		{"unknown owner", "", "opaque", false},
		{"unrelated grant", "other@example.com", "other", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &mockProvider{}
			h, states := setupTestHandler(t, p)
			other := &store.GrantState{GrantID: "current", Project: "demo", Location: "global", EntitlementID: "atlas-user:read", Requester: tt.requester,
				Resources: []store.ResourceState{{ResourceType: "mongodbatlas_database_user", Provider: "test", ResourceID: tt.id}}}
			if err := states.SaveGrantState(t.Context(), other); err != nil {
				t.Fatal(err)
			}
			grant := &pam.GrantEvent{Project: "demo", Location: "global", GrantID: "old", EntitlementID: other.EntitlementID, Requester: "user@example.com", Status: pam.GrantStatusEnded, AccessGrantedAt: time.Now()}
			if err := h.HandleGrantRevoked(t.Context(), grant); err != nil {
				t.Fatal(err)
			}
			if p.deleteCalled != tt.wantDelete {
				t.Fatalf("delete=%v", p.deleteCalled)
			}
			p.deleteCalled = false
			other.Phase = store.Completed
			if err := states.SaveGrantState(t.Context(), other); err != nil {
				t.Fatal(err)
			}
			if err := h.HandleGrantRevoked(t.Context(), grant); err != nil || p.deleteCalled {
				t.Fatalf("unexpected replay: %v", err)
			}
		})
	}
}

func TestRecoveryBlocksNewProvisioning(t *testing.T) {
	p := &mockProvider{}
	h, states := setupTestHandler(t, p)
	release, err := states.LockRecovery(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	g := &pam.GrantEvent{Project: "demo", Location: "global", GrantID: "new", EntitlementID: "test:admin"}
	if err := h.HandleGrantApproved(t.Context(), g); !errors.Is(err, store.ErrConflict) || p.createCalled {
		t.Fatalf("created during recovery: %v", err)
	}
	if err := release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.HandleGrantApproved(t.Context(), g); err != nil || !p.createCalled {
		t.Fatalf("failed retry: %v", err)
	}
}
