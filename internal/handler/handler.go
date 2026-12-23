// Package handler provides handlers for PAM events.
package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/reearth/tempura/internal/mapper"
	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/provider"
	"github.com/reearth/tempura/internal/store"
)

type GrantHandler struct {
	providerManager *provider.Manager
	mapper          *mapper.Mapper
	store           store.Store
	logger          *slog.Logger
	grants          pam.GrantReader
	locks           grantLocks
}

func NewGrantHandler(
	providerManager *provider.Manager,
	mapper *mapper.Mapper,
	store store.Store,
	logger *slog.Logger,
	grants pam.GrantReader,
) *GrantHandler {
	return &GrantHandler{
		providerManager: providerManager,
		mapper:          mapper,
		store:           store,
		logger:          logger,
		grants:          grants,
	}
}

// Handle routes an event based on the grant's live PAM state. Audit-log payloads
// can be redelivered after the grant has already ended, so we do not trust them.
func (h *GrantHandler) Handle(ctx context.Context, grant *pam.GrantEvent) error {
	// Lock before the live read so a waiting delivery does not act on stale state.
	release, err := h.lockGrant(ctx, grant)
	if err != nil {
		return err
	}
	defer release()

	if err := h.refreshLiveGrant(ctx, grant); err != nil {
		return err
	}

	switch {
	case grant.Status.IsProvisionable():
		return h.approve(ctx, grant)
	case grant.Status.IsTerminalRevoked():
		return h.revoke(ctx, grant)
	default:
		h.logger.Info("ignoring grant: not in an actionable state",
			"grant_id", grant.GrantID,
			"project", grant.Project,
			"entitlement_id", grant.EntitlementID,
			"requester", grant.Requester,
			"status", grant.Status,
		)
		return nil
	}
}

func (h *GrantHandler) lockGrant(ctx context.Context, grant *pam.GrantEvent) (func(), error) {
	key, err := store.StateKey(grant.Project, grant.Location, grant.EntitlementID, grant.GrantID)
	if err != nil {
		return func() {}, nil
	}
	return h.locks.acquire(ctx, key)
}

func (h *GrantHandler) refreshLiveGrant(ctx context.Context, grant *pam.GrantEvent) error {
	if h.grants == nil {
		return nil
	}

	name, err := pam.ResourceName(grant)
	if err != nil {
		return fmt.Errorf("live grant name: %w", err)
	}

	live, err := h.grants.GetGrant(ctx, name)
	if err != nil {
		if errors.Is(err, pam.ErrNotFound) {
			h.logger.Info("PAM grant no longer exists; treating as ended",
				"grant_id", grant.GrantID,
				"name", name,
			)
			*grant = pam.GrantEvent{Project: grant.Project, Location: grant.Location, EntitlementID: grant.EntitlementID, GrantID: grant.GrantID, Name: name, Status: pam.GrantStatusEnded}
			return nil
		}
		return fmt.Errorf("get live PAM grant: %w", err)
	}

	h.logger.Info("refreshed grant from PAM API",
		"grant_id", grant.GrantID,
		"audit_status", grant.Status,
		"live_status", live.Status,
		"name", name,
	)
	if live.Status.IsProvisionable() && live.Requester == "" {
		return fmt.Errorf("PAM grant %s has no requester", name)
	}
	verified := *live
	verified.Project, verified.Location = grant.Project, grant.Location
	verified.EntitlementID, verified.GrantID = grant.EntitlementID, grant.GrantID
	*grant = verified
	return nil
}
