package store

import (
	"testing"
)

func TestStateKey(t *testing.T) {
	tests := []struct {
		name          string
		project       string
		location      string
		entitlementID string
		grantID       string
		want          string
		wantErr       bool
	}{
		{
			name:          "full key",
			project:       "proj-a",
			location:      "global",
			entitlementID: "github-admin",
			grantID:       "grant-123",
			want:          "projects/proj-a/locations/global/entitlements/github-admin/grants/grant-123",
		},
		{
			name:          "missing project",
			location:      "global",
			entitlementID: "github-admin",
			grantID:       "grant-123",
			wantErr:       true,
		},
		{
			name:          "missing location",
			project:       "proj-a",
			entitlementID: "github-admin",
			grantID:       "grant-123",
			wantErr:       true,
		},
		{
			name:     "missing entitlement",
			project:  "proj-a",
			location: "global",
			grantID:  "grant-123",
			wantErr:  true,
		},
		{
			name:          "missing grant ID",
			project:       "proj-a",
			location:      "global",
			entitlementID: "github-admin",
			wantErr:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := StateKey(tt.project, tt.location, tt.entitlementID, tt.grantID)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("StateKey() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("StateKey() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStateKey_DifferentProjectsDoNotCollide(t *testing.T) {
	keyA, err := StateKey("proj-a", "global", "github-admin", "grant-123")
	if err != nil {
		t.Fatalf("StateKey(proj-a) error = %v", err)
	}
	keyB, err := StateKey("proj-b", "global", "github-admin", "grant-123")
	if err != nil {
		t.Fatalf("StateKey(proj-b) error = %v", err)
	}
	if keyA == keyB {
		t.Fatalf("expected distinct keys for same grant ID across projects, both = %q", keyA)
	}
}
