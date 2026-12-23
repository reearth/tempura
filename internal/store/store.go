// Package store provides storage for grant state.
package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/pam"
)

const Completed = "revoked"
const LeaseDuration = 10 * time.Minute

var ErrConflict = errors.New("grant state changed")

// GrantState represents the state of a processed grant.
type GrantState struct {
	Generation      int64     `json:"-"`
	Phase           string    `json:",omitempty"`
	LeaseUntil      time.Time `json:",omitzero"`
	RevokeRequested bool      `json:",omitempty"`

	Requester     string `json:",omitempty"`
	GrantID       string
	Project       string
	Location      string
	EntitlementID string
	Resources     []ResourceState
	ExpiresAt     time.Time
	CreatedAt     time.Time
}

func (s *GrantState) clone() *GrantState {
	if s == nil {
		return nil
	}
	copy := *s
	copy.Resources = slices.Clone(s.Resources)
	return &copy
}

// ResourceState represents the state of a single resource created for a grant.
type ResourceState struct {
	ResourceID   string
	ResourceType string
	Provider     string
	OnRevoke     config.OnRevokeConfig
	Attributes   map[string]any
}

// StateKey returns the store key for a PAM grant.
// It mirrors the PAM resource name so the same grant ID in different projects
// (or entitlements) does not collide:
//
//	projects/{project}/locations/{location}/entitlements/{entitlement}/grants/{grant}
func StateKey(project, location, entitlementID, grantID string) (string, error) {
	switch {
	case project == "":
		return "", fmt.Errorf("project is required for grant state key")
	case location == "":
		return "", fmt.Errorf("location is required for grant state key")
	case entitlementID == "":
		return "", fmt.Errorf("entitlement ID is required for grant state key")
	case grantID == "":
		return "", fmt.Errorf("grant ID is required for grant state key")
	}
	return pam.ResourceName(&pam.GrantEvent{Project: project, Location: location, EntitlementID: entitlementID, GrantID: grantID})
}

// Key returns the store key for this grant state.
func (s *GrantState) Key() (string, error) {
	return StateKey(s.Project, s.Location, s.EntitlementID, s.GrantID)
}

// Store is the interface for storing grant state.
type Store interface {
	SaveGrantState(ctx context.Context, state *GrantState) error
	// GetGrantState looks up state by StateKey (not bare grant ID).
	GetGrantState(ctx context.Context, key string) (*GrantState, error)
	// DeleteGrantState deletes state by StateKey (not bare grant ID).
	DeleteGrantState(ctx context.Context, key string, generation int64) error
	CheckRecovery(ctx context.Context) error
	LockRecovery(ctx context.Context) (func(context.Context) error, error)
	// ListGrants may return partial results with an error.
	ListGrants(ctx context.Context) ([]*GrantState, error)
	Close() error
}
