package handler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/store"
)

func storedGrant(id string) *store.GrantState {
	return &store.GrantState{
		Project: "demo", Location: "global", EntitlementID: "test:admin", GrantID: id,
		Resources: []store.ResourceState{{Provider: "test", ResourceType: "test_resource", ResourceID: "original"}},
	}
}

func TestReconciliationUsesPAMRegardlessOfStoredExpiry(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name    string
		expiry  time.Time
		status  pam.GrantStatus
		readErr error
		remove  bool
	}{
		{"early revocation", now.Add(time.Hour), pam.GrantStatusRevoked, nil, true},
		{"missed end", now.Add(-time.Minute), pam.GrantStatusEnded, nil, true},
		{"missing grant", time.Time{}, "", pam.ErrNotFound, true},
		{"extended grant", now.Add(-time.Hour), pam.GrantStatusActive, nil, false},
		{"unknown expiry", time.Time{}, pam.GrantStatusActive, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &mockProvider{}
			reader := &stubGrantReader{grant: &pam.GrantEvent{Status: tt.status, Requester: "user@example.com"}, err: tt.readErr}
			h, states := setupTestHandlerWithReader(t, p, reader)
			state := storedGrant("one")
			state.ExpiresAt = tt.expiry
			if err := states.SaveGrantState(t.Context(), state); err != nil {
				t.Fatal(err)
			}
			if err := h.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			key, _ := state.Key()
			if reader.gotName != key || p.deleteCalled != tt.remove || p.createCalled {
				t.Fatalf("read=%q delete=%v create=%v", reader.gotName, p.deleteCalled, p.createCalled)
			}
			saved, err := states.GetGrantState(t.Context(), key)
			if err != nil || saved == nil || (saved.Phase == store.Completed) != tt.remove {
				t.Fatalf("state=%+v err=%v", saved, err)
			}
		})
	}
}

type selectiveGrantReader struct{ err error }

func (r selectiveGrantReader) GetGrant(_ context.Context, name string) (*pam.GrantEvent, error) {
	if strings.HasSuffix(name, "/failed") {
		return nil, r.err
	}
	return &pam.GrantEvent{Status: pam.GrantStatusEnded}, nil
}

func TestReconciliationContinuesAfterPAMError(t *testing.T) {
	failure := errors.New("temporary failure")
	p := &mockProvider{}
	h, states := setupTestHandlerWithReader(t, p, selectiveGrantReader{failure})
	for _, id := range []string{"failed", "ended"} {
		if err := states.SaveGrantState(t.Context(), storedGrant(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Reconcile(t.Context()); !errors.Is(err, failure) {
		t.Fatalf("expected PAM error: %v", err)
	}
	remaining, err := states.ListGrants(t.Context())
	if err != nil || len(remaining) != 1 || remaining[0].GrantID != "failed" || !p.deleteCalled {
		t.Fatalf("remaining=%+v err=%v", remaining, err)
	}
}

func TestReconciliationRecoversOnlyInterruptedProvisioning(t *testing.T) {
	for _, tt := range []struct {
		name           string
		phase          string
		lease          time.Time
		next           pam.GrantStatus
		remove, create bool
	}{
		{"active worker", provisioning, time.Now().Add(time.Minute), pam.GrantStatusActive, false, false},
		{"expired claim", provisioning, time.Now().Add(-time.Minute), pam.GrantStatusActive, true, true},
		{"ended during rollback", provisioning, time.Time{}, pam.GrantStatusEnded, true, false},
		{"manual review", needsReview, time.Time{}, pam.GrantStatusEnded, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &mockProvider{}
			h, states := setupTestHandlerWithReader(t, p, &statusSequence{statuses: []pam.GrantStatus{pam.GrantStatusActive, tt.next}})
			state := storedGrant("one")
			state.Phase, state.LeaseUntil = tt.phase, tt.lease
			if err := states.SaveGrantState(t.Context(), state); err != nil {
				t.Fatal(err)
			}
			if err := h.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			if p.deleteCalled != tt.remove || p.createCalled != tt.create {
				t.Fatalf("delete=%v create=%v", p.deleteCalled, p.createCalled)
			}
		})
	}
}

func TestReconciliationRejectsStaleListing(t *testing.T) {
	p := &mockProvider{}
	h, states := setupTestHandlerWithReader(t, p, &statusSequence{statuses: []pam.GrantStatus{pam.GrantStatusEnded}})
	state := storedGrant("one")
	if err := states.SaveGrantState(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	stale := *state
	state.Phase = store.Completed
	if err := states.SaveGrantState(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if err := h.reconcileGrant(t.Context(), &stale); !errors.Is(err, store.ErrConflict) || p.deleteCalled {
		t.Fatalf("stale cleanup: %v", err)
	}
}

func TestReconciliationRetriesFailedRemoval(t *testing.T) {
	failure := errors.New("provider unavailable")
	p := &mockProvider{deleteErr: failure}
	h, states := setupTestHandlerWithReader(t, p, &statusSequence{statuses: []pam.GrantStatus{pam.GrantStatusRevoked}})
	state := storedGrant("one")
	if err := states.SaveGrantState(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if err := h.Reconcile(t.Context()); !errors.Is(err, failure) {
		t.Fatalf("expected cleanup error: %v", err)
	}
	p.deleteErr = nil
	p.deleteCalled = false
	if err := h.Reconcile(t.Context()); err != nil || !p.deleteCalled {
		t.Fatalf("retry failed: %v", err)
	}
	remaining, err := states.ListGrants(t.Context())
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining=%+v err=%v", remaining, err)
	}
}
