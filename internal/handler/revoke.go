package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/provider"
	"github.com/reearth/tempura/internal/store"
)

func (h *GrantHandler) HandleGrantRevoked(ctx context.Context, grant *pam.GrantEvent) error {
	release, err := h.lockGrant(ctx, grant)
	if err != nil {
		return err
	}
	defer release()

	return h.revoke(ctx, grant)
}

func (h *GrantHandler) revoke(ctx context.Context, grant *pam.GrantEvent) error {
	h.logger.Info("handling grant revoked",
		"grant_id", grant.GrantID,
		"project", grant.Project,
		"entitlement_id", grant.EntitlementID,
	)

	key, err := store.StateKey(grant.Project, grant.Location, grant.EntitlementID, grant.GrantID)
	if err != nil {
		return fmt.Errorf("invalid grant for state lookup: %w", err)
	}

	grantState, err := h.store.GetGrantState(ctx, key)
	if err != nil {
		return fmt.Errorf("failed to get grant state: %w", err)
	}

	if grantState == nil {
		return h.revokeWithoutState(ctx, grant)
	}
	return h.revokeState(ctx, grantState)
}

func (h *GrantHandler) revokeState(ctx context.Context, grantState *store.GrantState) error {
	if grantState.Phase == recovering {
		return h.recoverResources(ctx, grantState)
	}
	if grantState.Phase == store.Completed || grantState.Phase == needsReview {
		return nil
	}
	if time.Now().Before(grantState.LeaseUntil) {
		if grantState.Phase == provisioning && !grantState.RevokeRequested {
			grantState.RevokeRequested = true
			if err := h.store.SaveGrantState(ctx, grantState); err != nil {
				return fmt.Errorf("record revocation: %w", err)
			}
		}
		return store.ErrConflict
	}
	grantState.Phase = revoking
	grantState.LeaseUntil = time.Now().Add(workLease)
	if err := h.store.SaveGrantState(ctx, grantState); err != nil {
		return fmt.Errorf("claim revocation: %w", err)
	}
	return h.cleanup(ctx, grantState, true)
}

func (h *GrantHandler) cleanup(ctx context.Context, state *store.GrantState, terminal bool) error {
	ctx, cancel := context.WithTimeout(ctx, workLease/2)
	defer cancel()
	key, err := state.Key()
	if err != nil {
		return fmt.Errorf("cleanup grant: %w", err)
	}
	for i, res := range slices.Backward(state.Resources) {
		if err := h.revokeResource(ctx, res); err != nil {
			h.logger.Error("grant cleanup failed", "grant_id", state.GrantID, "error", err)
			state.LeaseUntil = time.Time{}
			state.Resources = state.Resources[:i+1]
			state.RevokeRequested = terminal
			save, cancel := detached(ctx)
			defer cancel()
			return errors.Join(err, h.store.SaveGrantState(save, state))
		}
	}
	if !terminal {
		return h.store.DeleteGrantState(ctx, key, state.Generation)
	}
	state.Resources = nil
	state.Requester = ""
	state.Phase = store.Completed
	state.LeaseUntil = time.Time{}
	state.RevokeRequested = false
	return h.store.SaveGrantState(ctx, state)
}

const (
	recovering  = "recovering"
	needsReview = "review"
)

func (h *GrantHandler) revokeWithoutState(ctx context.Context, grant *pam.GrantEvent) error {
	switch grant.Status {
	case pam.GrantStatusRevoked, pam.GrantStatusRevoking, pam.GrantStatusEnded, pam.GrantStatusWithdrawn, pam.GrantStatusWithdrawing:
	default:
		return nil
	}
	if grant.Requester == "" || grant.AccessGrantedAt.IsZero() {
		h.logger.Warn("cannot verify prior access without grant state", "grant_id", grant.GrantID, "status", grant.Status)
		return nil
	}
	original := *grant
	original.Status = pam.GrantStatusActive
	mappings, err := h.mapper.Map(&original)
	if err != nil {
		h.logger.Warn("failed to map entitlement for revocation", "grant_id", grant.GrantID, "error", err)
		return nil
	}
	state := &store.GrantState{
		GrantID:       grant.GrantID,
		Project:       grant.Project,
		Location:      grant.Location,
		EntitlementID: grant.EntitlementID,
		Requester:     grant.Requester,
		Phase:         recovering,
	}
	for _, mapping := range mappings {
		id, err := mapping.ResolveResourceID(&original)
		if err != nil || strings.TrimSpace(id) == "" || strings.Contains(id, "{{") || strings.Contains(id, "<no value>") {
			h.logger.Warn("cannot recover resource without a resolved resource_id", "grant_id", grant.GrantID, "resource_type", mapping.ResourceType, "error", err)
			continue
		}
		state.Resources = append(state.Resources, store.ResourceState{
			ResourceID:   provider.ImportID(mapping.ResourceType, id, mapping.Config),
			ResourceType: mapping.ResourceType,
			Provider:     mapping.Provider,
			OnRevoke:     mapping.OnRevoke,
		})
	}
	if len(state.Resources) == 0 {
		return nil
	}
	return h.recoverResources(ctx, state)
}

func (h *GrantHandler) recoverResources(ctx context.Context, state *store.GrantState) error {
	ctx, cancel := context.WithTimeout(ctx, workLease/2)
	defer cancel()
	release, err := h.store.LockRecovery(ctx)
	if err != nil {
		return err
	}
	defer func() {
		finish, stop := detached(ctx)
		defer stop()
		if err := release(finish); err != nil {
			h.logger.Error("release recovery lock", "error", err)
		}
	}()
	if err := h.store.SaveGrantState(ctx, state); err != nil {
		return fmt.Errorf("claim recovery: %w", err)
	}
	grants, err := h.store.ListGrants(ctx)
	if err != nil {
		return fmt.Errorf("check grant ownership: %w", err)
	}
	for _, other := range grants {
		if other.Phase == recovering || other.Phase == needsReview {
			continue
		}
		if other.Phase == provisioning {
			return store.ErrConflict
		}
		for _, res := range state.Resources {
			if mayOwnResource(other, state.Requester, res) {
				h.logger.Error("skipping recovery because another grant may own the resource", "grant_id", state.GrantID, "other_grant_id", other.GrantID, "resource_type", res.ResourceType)
				state.Phase = needsReview
				return h.store.SaveGrantState(ctx, state)
			}
		}
	}
	return h.cleanup(ctx, state, true)
}

func mayOwnResource(other *store.GrantState, requester string, candidate store.ResourceState) bool {
	for _, res := range other.Resources {
		if res.Provider != candidate.Provider || res.ResourceType != candidate.ResourceType {
			continue
		}
		if other.Requester == "" || strings.EqualFold(other.Requester, requester) || res.ResourceID == candidate.ResourceID || provider.ImportID(res.ResourceType, res.ResourceID, res.Attributes) == candidate.ResourceID {
			return true
		}
	}
	return false
}

func (h *GrantHandler) revokeResource(ctx context.Context, res store.ResourceState) error {
	err := h.doRevokeResource(ctx, res)
	if err != nil && isConnectionError(err) {
		h.logger.Warn("provider connection error, resetting and retrying",
			"provider", res.Provider,
			"error", err,
		)
		h.providerManager.ResetProvider(res.Provider)
		return h.doRevokeResource(ctx, res)
	}
	return err
}

func (h *GrantHandler) doRevokeResource(ctx context.Context, res store.ResourceState) error {
	p, err := h.providerManager.GetProvider(ctx, res.Provider)
	if err != nil {
		return fmt.Errorf("failed to get provider %s: %w", res.Provider, err)
	}

	switch res.OnRevoke.Action {
	case "delete":
		if err := h.deleteResource(ctx, p, res); err != nil {
			return fmt.Errorf("failed to delete resource %s: %w", res.ResourceID, err)
		}
		h.logger.Info("deleted resource", "resource_id", res.ResourceID)

	case "update":
		if _, err := p.UpdateResource(ctx, res.ResourceType, res.ResourceID, res.OnRevoke.UpdateConfig); err != nil {
			return fmt.Errorf("failed to update resource %s: %w", res.ResourceID, err)
		}
		h.logger.Info("updated resource", "resource_id", res.ResourceID)

	default:
		if err := h.deleteResource(ctx, p, res); err != nil {
			return fmt.Errorf("failed to delete resource %s: %w", res.ResourceID, err)
		}
		h.logger.Info("deleted resource (default action)", "resource_id", res.ResourceID)
	}

	return nil
}

func (h *GrantHandler) deleteResource(ctx context.Context, p provider.Provider, res store.ResourceState) error {
	importID := provider.ImportID(res.ResourceType, res.ResourceID, res.Attributes)
	h.logger.Info("deleting resource",
		"resource_id", res.ResourceID,
		"import_id", importID,
		"resource_type", res.ResourceType,
	)

	// Only destroy from attributes persisted at create time. Mapping config is
	// not create state: a 404 there must not skip ImportAndDelete.
	if hasPersistedDeleteState(res.Attributes) {
		if err := p.DeleteResourceWithState(ctx, res.ResourceType, importID, res.Attributes); err != nil {
			h.logger.Warn("delete with saved state failed, falling back to import-and-delete",
				"resource_type", res.ResourceType,
				"import_id", importID,
				"error", err,
			)
		} else {
			return nil
		}
	}

	return p.ImportAndDeleteResource(ctx, res.ResourceType, importID)
}

func hasPersistedDeleteState(attrs map[string]any) bool {
	if len(attrs) == 0 {
		return false
	}
	for _, v := range attrs {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if strings.Contains(s, "{{") || strings.Contains(s, "<no value>") {
			return false
		}
	}
	return true
}

func isConnectionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) {
		return true
	}
	errStr := err.Error()
	return strings.Contains(errStr, "EOF") ||
		strings.Contains(errStr, "connection refused") ||
		strings.Contains(errStr, "broken pipe")
}
