package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reearth/tempura/internal/config"
)

func testState(grantID string) *GrantState {
	return &GrantState{
		GrantID:       grantID,
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test-admin",
	}
}

func testKey(t *testing.T, grantID string) string {
	t.Helper()
	key, err := StateKey("test-project", "global", "test-admin", grantID)
	if err != nil {
		t.Fatalf("StateKey() error = %v", err)
	}
	return key
}

func TestMemoryStore_SaveAndGet(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	state := testState("grant-123")
	state.Resources = []ResourceState{
		{
			ResourceID:   "resource-456",
			ResourceType: "test_resource",
			Provider:     "test",
		},
	}
	state.ExpiresAt = time.Now().Add(time.Hour)

	if err := store.SaveGrantState(ctx, state); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	got, err := store.GetGrantState(ctx, testKey(t, "grant-123"))
	if err != nil {
		t.Fatalf("GetGrantState() error = %v", err)
	}

	if got == nil {
		t.Fatal("GetGrantState() returned nil")
	}

	if got.GrantID != state.GrantID {
		t.Errorf("GrantID = %q, want %q", got.GrantID, state.GrantID)
	}
	if got.Project != "test-project" {
		t.Errorf("Project = %q, want test-project", got.Project)
	}
	if len(got.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(got.Resources))
	}
	if got.Resources[0].ResourceID != "resource-456" {
		t.Errorf("ResourceID = %q, want resource-456", got.Resources[0].ResourceID)
	}
	if got.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
}

func TestMemoryStore_SameGrantIDDifferentProjects(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	stateA := &GrantState{
		GrantID:       "grant-123",
		Project:       "proj-a",
		Location:      "global",
		EntitlementID: "github-admin",
		Resources:     []ResourceState{{ResourceID: "resource-a"}},
	}
	stateB := &GrantState{
		GrantID:       "grant-123",
		Project:       "proj-b",
		Location:      "global",
		EntitlementID: "github-admin",
		Resources:     []ResourceState{{ResourceID: "resource-b"}},
	}

	if err := store.SaveGrantState(ctx, stateA); err != nil {
		t.Fatalf("SaveGrantState(proj-a) error = %v", err)
	}
	if err := store.SaveGrantState(ctx, stateB); err != nil {
		t.Fatalf("SaveGrantState(proj-b) error = %v", err)
	}

	keyA, err := StateKey("proj-a", "global", "github-admin", "grant-123")
	if err != nil {
		t.Fatalf("StateKey(proj-a) error = %v", err)
	}
	keyB, err := StateKey("proj-b", "global", "github-admin", "grant-123")
	if err != nil {
		t.Fatalf("StateKey(proj-b) error = %v", err)
	}

	gotA, err := store.GetGrantState(ctx, keyA)
	if err != nil {
		t.Fatalf("GetGrantState(proj-a) error = %v", err)
	}
	gotB, err := store.GetGrantState(ctx, keyB)
	if err != nil {
		t.Fatalf("GetGrantState(proj-b) error = %v", err)
	}

	if gotA == nil || gotA.Resources[0].ResourceID != "resource-a" {
		t.Errorf("proj-a state = %+v, want resource-a", gotA)
	}
	if gotB == nil || gotB.Resources[0].ResourceID != "resource-b" {
		t.Errorf("proj-b state = %+v, want resource-b", gotB)
	}
}

func TestMemoryStore_SaveRequiresProjectScope(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	err := store.SaveGrantState(ctx, &GrantState{GrantID: "grant-123"})
	if err == nil {
		t.Fatal("expected error when project scope fields are missing")
	}
}

func TestMemoryStore_GetNonExistent(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	got, err := store.GetGrantState(ctx, testKey(t, "nonexistent"))
	if err != nil {
		t.Fatalf("GetGrantState() error = %v", err)
	}

	if got != nil {
		t.Errorf("expected nil for nonexistent grant, got %v", got)
	}
}

func TestMemoryStore_Delete(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	state := testState("grant-123")
	state.Resources = []ResourceState{
		{ResourceID: "resource-456"},
	}

	if err := store.SaveGrantState(ctx, state); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	if err := store.DeleteGrantState(ctx, testKey(t, "grant-123"), state.Generation); err != nil {
		t.Fatalf("DeleteGrantState() error = %v", err)
	}

	got, err := store.GetGrantState(ctx, testKey(t, "grant-123"))
	if err != nil {
		t.Fatalf("GetGrantState() error = %v", err)
	}

	if got != nil {
		t.Error("expected nil after delete")
	}
}

func TestMemoryStore_DeleteNonExistent(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	err := store.DeleteGrantState(ctx, testKey(t, "nonexistent"), 1)
	if err != nil {
		t.Errorf("DeleteGrantState() should not error for nonexistent: %v", err)
	}
}

func TestMemoryStore_ListGrants(t *testing.T) {
	mem := NewMemoryStore()
	expired, active, unknown, revoked := testState("expired"), testState("active"), testState("unknown"), testState("revoked")
	expired.ExpiresAt = time.Now().Add(-time.Hour)
	active.ExpiresAt = time.Now().Add(time.Hour)
	unknown.ExpiresAt = time.Time{}
	revoked.Phase = Completed
	for _, state := range []*GrantState{expired, active, unknown, revoked} {
		if err := mem.SaveGrantState(t.Context(), state); err != nil {
			t.Fatal(err)
		}
	}
	grants, err := mem.ListGrants(t.Context())
	if err != nil || len(grants) != 3 {
		t.Fatalf("grants=%v err=%v", grants, err)
	}
	for _, g := range grants {
		if g.GrantID == "revoked" {
			t.Fatal("included a completed grant")
		}
	}
}

func TestMemoryStore_Close(t *testing.T) {
	store := NewMemoryStore()

	if err := store.Close(); err != nil {
		t.Errorf("Close() error = %v", err)
	}
}

func TestMemoryStore_Overwrite(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	state1 := testState("grant-123")
	state1.Resources = []ResourceState{
		{ResourceID: "resource-1"},
	}
	state2 := testState("grant-123")
	state2.Resources = []ResourceState{
		{ResourceID: "resource-2"},
	}

	if err := store.SaveGrantState(ctx, state1); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}
	if err := store.SaveGrantState(ctx, state2); !errors.Is(err, ErrConflict) {
		t.Fatalf("unconditional overwrite: %v", err)
	}
	state2.Generation = state1.Generation
	if err := store.SaveGrantState(ctx, state2); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	if err := store.DeleteGrantState(ctx, testKey(t, "grant-123"), state1.Generation); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale delete: %v", err)
	}
	got, err := store.GetGrantState(ctx, testKey(t, "grant-123"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Resources) != 1 || got.Resources[0].ResourceID != "resource-2" {
		t.Errorf("ResourceID = %q, want resource-2", got.Resources[0].ResourceID)
	}
}

func TestMemoryStore_OnRevokeConfig(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	state := testState("grant-123")
	state.Resources = []ResourceState{
		{
			ResourceID: "resource-456",
			OnRevoke: config.OnRevokeConfig{
				Action: "update",
				UpdateConfig: map[string]any{
					"disabled": true,
				},
			},
		},
	}

	if err := store.SaveGrantState(ctx, state); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	got, err := store.GetGrantState(ctx, testKey(t, "grant-123"))
	if err != nil {
		t.Fatalf("GetGrantState() error = %v", err)
	}

	if len(got.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(got.Resources))
	}
	if got.Resources[0].OnRevoke.Action != "update" {
		t.Errorf("OnRevoke.Action = %q, want update", got.Resources[0].OnRevoke.Action)
	}
	if got.Resources[0].OnRevoke.UpdateConfig["disabled"] != true {
		t.Error("OnRevoke.UpdateConfig[disabled] should be true")
	}
}

func TestMemoryStore_MultipleResources(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	state := testState("grant-123")
	state.Resources = []ResourceState{
		{
			ResourceID:   "resource-1",
			ResourceType: "type_a",
			Provider:     "provider_a",
		},
		{
			ResourceID:   "resource-2",
			ResourceType: "type_b",
			Provider:     "provider_b",
		},
	}
	state.ExpiresAt = time.Now().Add(time.Hour)

	if err := store.SaveGrantState(ctx, state); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	got, err := store.GetGrantState(ctx, testKey(t, "grant-123"))
	if err != nil {
		t.Fatalf("GetGrantState() error = %v", err)
	}

	if len(got.Resources) != 2 {
		t.Fatalf("expected 2 resources, got %d", len(got.Resources))
	}

	if got.Resources[0].ResourceID != "resource-1" {
		t.Errorf("Resources[0].ResourceID = %q, want resource-1", got.Resources[0].ResourceID)
	}
	if got.Resources[1].ResourceID != "resource-2" {
		t.Errorf("Resources[1].ResourceID = %q, want resource-2", got.Resources[1].ResourceID)
	}
}
