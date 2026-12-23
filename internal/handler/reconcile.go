package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/store"
	"golang.org/x/sync/errgroup"
)

func (h *GrantHandler) Reconcile(ctx context.Context) error {
	if h.grants == nil {
		return errors.New("PAM client is required for reconciliation")
	}
	grants, listErr := h.store.ListGrants(ctx)
	var workers errgroup.Group
	workers.SetLimit(4)
	for _, state := range grants {
		if ctx.Err() != nil {
			break
		}
		if state.Phase == needsReview || state.Phase == store.Completed {
			continue
		}
		workers.Go(func() error {
			if err := h.reconcileGrant(ctx, state); err != nil {
				h.logger.Error("failed to reconcile stored grant", "grant_id", state.GrantID, "project", state.Project, "error", err)
				return fmt.Errorf("reconcile grant %s: %w", state.GrantID, err)
			}
			return nil
		})
	}
	return errors.Join(listErr, workers.Wait(), ctx.Err())
}

func (h *GrantHandler) reconcileGrant(ctx context.Context, state *store.GrantState) error {
	key, err := state.Key()
	if err != nil {
		return fmt.Errorf("invalid stored grant: %w", err)
	}
	release, err := h.locks.acquire(ctx, key)
	if err != nil {
		return err
	}
	defer release()
	grant := &pam.GrantEvent{
		Project:       state.Project,
		Location:      state.Location,
		EntitlementID: state.EntitlementID,
		GrantID:       state.GrantID,
	}
	if err := h.refreshLiveGrant(ctx, grant); err != nil {
		return err
	}
	if grant.Status.IsTerminalRevoked() {
		h.logger.Warn("reconciling ended grant", "grant", key, "status", grant.Status)
		return h.revokeState(ctx, state)
	}
	if state.Phase == "" && grant.Status.IsProvisionable() {
		return nil
	}
	if time.Now().Before(state.LeaseUntil) {
		return nil
	}
	if state.Phase != provisioning || !grant.Status.IsProvisionable() {
		return fmt.Errorf("unexpected PAM status %q for stored phase %q", grant.Status, state.Phase)
	}
	h.logger.Warn("recovering interrupted grant", "grant", key)
	terminal := state.RevokeRequested
	if err := h.recoverInterrupted(ctx, state); err != nil {
		return err
	}
	if terminal {
		return nil
	}
	if err := h.refreshLiveGrant(ctx, grant); err != nil {
		return err
	}
	if grant.Status.IsProvisionable() {
		return h.approve(ctx, grant)
	}
	return nil
}
