package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reearth/tempura/internal/mapper"
	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/provider"
	"github.com/reearth/tempura/internal/store"
)

const detachedTimeout = 2 * time.Minute

// Rollback and the state write must still run after the request is canceled.
func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), detachedTimeout)
}

func (h *GrantHandler) HandleGrantApproved(ctx context.Context, grant *pam.GrantEvent) error {
	release, err := h.lockGrant(ctx, grant)
	if err != nil {
		return err
	}
	defer release()

	return h.approve(ctx, grant)
}

func (h *GrantHandler) approve(ctx context.Context, grant *pam.GrantEvent) error {
	h.logger.Info("handling grant approved",
		"grant_id", grant.GrantID,
		"project", grant.Project,
		"entitlement_id", grant.EntitlementID,
		"requester", grant.Requester,
	)

	key, err := store.StateKey(grant.Project, grant.Location, grant.EntitlementID, grant.GrantID)
	if err != nil {
		return fmt.Errorf("invalid grant for state lookup: %w", err)
	}

	// Fail closed on a read error so PubSub redelivers instead of duplicating resources.
	existing, err := h.store.GetGrantState(ctx, key)
	if err != nil {
		return fmt.Errorf("failed to check existing grant state: %w", err)
	}
	if existing != nil {
		switch existing.Phase {
		case "", store.Completed:
			h.logger.Info("grant already processed, skipping (idempotent)", "grant_id", grant.GrantID)
			return nil
		case provisioning:
			if err := h.recoverInterrupted(ctx, existing); err != nil {
				return err
			}
			return fmt.Errorf("recheck PAM after recovering incomplete grant %s", key)
		default:
			return store.ErrConflict
		}
	}

	mappings, err := h.mapper.Map(grant)
	if err != nil {
		return fmt.Errorf("failed to map entitlement: %w", err)
	}
	state := &store.GrantState{
		GrantID:       grant.GrantID,
		Project:       grant.Project,
		Location:      grant.Location,
		EntitlementID: grant.EntitlementID,
		Requester:     grant.Requester,
		ExpiresAt:     grant.ExpiresAt,
		Phase:         provisioning,
		LeaseUntil:    time.Now().Add(workLease),
	}
	if err := h.store.SaveGrantState(ctx, state); err != nil {
		return fmt.Errorf("claim grant: %w", err)
	}

	// Publish the claim before checking the recovery lock so a concurrent scan sees it.
	if err := h.store.CheckRecovery(ctx); err != nil {
		return errors.Join(err, h.store.DeleteGrantState(ctx, key, state.Generation))
	}

	work, cancel := context.WithTimeout(ctx, workLease/2)
	defer cancel()
	resourceData := make(map[string]map[string]any)
	for _, mapping := range mappings {
		res, err := h.createResourceWithData(work, grant, mapping, resourceData)
		if err != nil {
			return h.rollback(ctx, state, err)
		}
		if mapping.ResourceID != "" {
			resourceData[mapping.ResourceID] = res.Attributes
		}
		state.Resources = append(state.Resources, store.ResourceState{
			ResourceID:   res.ID,
			ResourceType: mapping.ResourceType,
			Provider:     mapping.Provider,
			OnRevoke:     mapping.OnRevoke,
			Attributes:   res.Attributes,
		})
		save, stop := detached(ctx)
		err = h.store.SaveGrantState(save, state)
		stop()
		if err != nil {
			return h.rollback(ctx, state, fmt.Errorf("checkpoint grant: %w", err))
		}
	}

	finish, stop := detached(ctx)
	defer stop()
	if h.grants != nil {
		if err := h.refreshLiveGrant(finish, grant); err != nil {
			return h.rollback(ctx, state, err)
		}
		if !grant.Status.IsProvisionable() {
			return h.cleanup(finish, state, grant.Status.IsTerminalRevoked())
		}
	}
	state.ExpiresAt = grant.ExpiresAt
	state.Phase = ""
	state.LeaseUntil = time.Time{}
	if err := h.store.SaveGrantState(finish, state); err != nil {
		// The commit may have succeeded. A retry can recover the last checkpoint.
		return fmt.Errorf("commit grant: %w", err)
	}
	return nil
}

const (
	workLease    = store.LeaseDuration
	provisioning = "provisioning"
	revoking     = "revoking"
)

func (h *GrantHandler) recoverInterrupted(ctx context.Context, state *store.GrantState) error {
	if time.Now().Before(state.LeaseUntil) {
		return store.ErrConflict
	}
	state.LeaseUntil = time.Now().Add(workLease)
	if err := h.store.SaveGrantState(ctx, state); err != nil {
		return fmt.Errorf("claim interrupted grant: %w", err)
	}
	return h.cleanup(ctx, state, state.RevokeRequested)
}

func (h *GrantHandler) rollback(ctx context.Context, state *store.GrantState, cause error) error {
	ctx, cancel := detached(ctx)
	defer cancel()
	key, _ := state.Key()
	h.logger.Error("rolling back grant", "grant_id", state.GrantID, "error", cause)
	current, err := h.store.GetGrantState(ctx, key)
	if err == nil {
		if current == nil || !current.CreatedAt.Equal(state.CreatedAt) || current.Phase != provisioning || !current.LeaseUntil.Equal(state.LeaseUntil) {
			return errors.Join(cause, store.ErrConflict)
		}
		state.Generation = current.Generation
		if current.RevokeRequested {
			return h.cleanup(ctx, state, true)
		}
	} else if !time.Now().Before(state.LeaseUntil) {
		return errors.Join(cause, err)
	}
	return errors.Join(cause, h.cleanup(ctx, state, false))
}

func (h *GrantHandler) createResourceWithData(ctx context.Context, grant *pam.GrantEvent, mapping *mapper.ResourceMapping, resourceData map[string]map[string]any) (*provider.ResourceState, error) {
	state, err := h.doCreateResourceWithData(ctx, grant, mapping, resourceData)
	if err != nil && isConnectionError(err) {
		h.logger.Warn("provider connection error, resetting and retrying",
			"provider", mapping.Provider,
			"error", err,
		)
		h.providerManager.ResetProvider(mapping.Provider)
		return h.doCreateResourceWithData(ctx, grant, mapping, resourceData)
	}
	return state, err
}

func (h *GrantHandler) doCreateResourceWithData(ctx context.Context, grant *pam.GrantEvent, mapping *mapper.ResourceMapping, resourceData map[string]map[string]any) (*provider.ResourceState, error) {
	h.logger.Info("creating resource",
		"provider", mapping.Provider,
		"resource_type", mapping.ResourceType,
		"resource_id", mapping.ResourceID,
	)

	contextData := make(map[string]map[string]any, len(mapping.Contexts))
	for _, ctxDef := range mapping.Contexts {
		cfg, err := h.mapper.ResolveContext(grant, mapping, ctxDef, contextData)
		if err != nil {
			return nil, fmt.Errorf("resolve context %q: %w", ctxDef.ID, err)
		}
		ctxProvider := ctxDef.Provider
		if ctxProvider == "" {
			ctxProvider = mapping.Provider
		}

		p, err := h.providerManager.GetProvider(ctx, ctxProvider)
		if err != nil {
			return nil, fmt.Errorf("failed to get provider for context %q: %w", ctxDef.ID, err)
		}

		ctxState, err := p.ReadDataSource(ctx, ctxDef.Source, cfg)
		if err != nil {
			return nil, fmt.Errorf("failed to read context %q data source %s: %w", ctxDef.ID, ctxDef.Source, err)
		}

		contextData[ctxDef.ID] = ctxState.Attributes
	}

	finalConfig, err := h.mapper.ResolveResource(grant, mapping, contextData, resourceData)
	if err != nil {
		return nil, fmt.Errorf("resolve resource %q: %w", mapping.ResourceType, err)
	}

	p, err := h.providerManager.GetProvider(ctx, mapping.Provider)
	if err != nil {
		return nil, fmt.Errorf("failed to get provider: %w", err)
	}

	state, err := p.CreateResource(ctx, mapping.ResourceType, finalConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create resource %s: %w", mapping.ResourceType, err)
	}

	h.logger.Info("created resource",
		"resource_id", state.ID,
		"resource_type", state.Type,
	)

	return state, nil
}
