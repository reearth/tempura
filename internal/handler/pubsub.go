package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"cloud.google.com/go/pubsub/v2"
	"github.com/reearth/tempura/internal/pam"
)

type PubSubHandler struct {
	grantHandler *GrantHandler
	logger       *slog.Logger
}

func NewPubSubHandler(grantHandler *GrantHandler, logger *slog.Logger) *PubSubHandler {
	return &PubSubHandler{
		grantHandler: grantHandler,
		logger:       logger,
	}
}

// PubSubMessage represents the structure of a PubSub push message.
type PubSubMessage struct {
	Message struct {
		Data        []byte            `json:"data"`
		Attributes  map[string]string `json:"attributes"`
		MessageID   string            `json:"messageId"`
		PublishTime string            `json:"publishTime"`
	} `json:"message"`
	Subscription string `json:"subscription"`
}

func (h *PubSubHandler) HandlePush(ctx context.Context, msg *PubSubMessage) error {
	h.logger.Debug("received pubsub message", "message_id", msg.Message.MessageID)

	var auditLog pam.AuditLogEntry
	if err := json.Unmarshal(msg.Message.Data, &auditLog); err != nil {
		return fmt.Errorf("failed to parse audit log: %w", err)
	}

	if !h.isPAMGrantEvent(&auditLog) {
		h.logger.Debug("ignoring non-PAM grant event", "method", auditLog.ProtoPayload.MethodName)
		return nil
	}

	grant := h.extractGrantEvent(&auditLog)
	if grant == nil {
		h.logger.Debug("no grant event found in audit log")
		return nil
	}

	return h.deliver(ctx, grant, auditLog.ProtoPayload.MethodName)
}

func (h *PubSubHandler) HandlePull(ctx context.Context, msg *pubsub.Message) error {
	h.logger.Debug("received pubsub message", "message_id", msg.ID)

	var auditLog pam.AuditLogEntry
	if err := json.Unmarshal(msg.Data, &auditLog); err != nil {
		msg.Nack()
		return fmt.Errorf("failed to parse audit log: %w", err)
	}

	if !h.isPAMGrantEvent(&auditLog) {
		h.logger.Debug("ignoring non-PAM grant event", "method", auditLog.ProtoPayload.MethodName)
		msg.Ack()
		return nil
	}

	grant := h.extractGrantEvent(&auditLog)
	if grant == nil {
		h.logger.Debug("no grant event found in audit log")
		msg.Ack()
		return nil
	}

	if err := h.deliver(ctx, grant, auditLog.ProtoPayload.MethodName); err != nil {
		msg.Nack()
		return err
	}

	msg.Ack()
	return nil
}

func (h *PubSubHandler) deliver(ctx context.Context, grant *pam.GrantEvent, method string) error {
	if err := h.grantHandler.Handle(ctx, grant); err != nil {
		return err
	}
	if strings.HasSuffix(method, "PAMActivateGrant") && !grant.Status.IsProvisionable() && !grant.Status.IsTerminalRevoked() {
		return fmt.Errorf("PAM activation not visible yet for %s", grant.GrantID)
	}
	return nil
}

// pamGrantMethodSuffixes match both the fully-qualified and short method names.
var pamGrantMethodSuffixes = []string{"ApproveGrant", "DenyGrant", "RevokeGrant", "CreateGrant", "PAMActivateGrant", "PAMEndGrant", "PAMExpireGrant", "WithdrawGrant"}

func (h *PubSubHandler) isPAMGrantEvent(auditLog *pam.AuditLogEntry) bool {
	method := auditLog.ProtoPayload.MethodName
	for _, suffix := range pamGrantMethodSuffixes {
		if strings.HasSuffix(method, suffix) {
			return true
		}
	}

	rn := auditLog.ProtoPayload.ResourceName
	return strings.Contains(rn, "privilegedaccessmanager") && strings.Contains(rn, "/grants/")
}

func (h *PubSubHandler) extractGrantEvent(auditLog *pam.AuditLogEntry) *pam.GrantEvent {
	grant := auditLog.ProtoPayload.Request.Grant
	mergeGrantFromResponse(&grant, &auditLog.ProtoPayload.Response)
	mergeGrantFromResponse(&grant, &auditLog.ProtoPayload.Metadata.UpdatedGrant)

	// Always prefer resourceName path segments so approve/revoke share the same
	// store key across projects (body fields alone are not globally unique).
	// Format: projects/{project}/locations/{location}/entitlements/{entitlement}/grants/{grant}
	applyResourcePath(&grant, auditLog.ProtoPayload.ResourceName)
	// CreateGrant logs the entitlement as resourceName; the grant path is in response.name.
	if grant.GrantID == "" {
		applyResourcePath(&grant, auditLog.ProtoPayload.Response.Name)
	}
	if grant.GrantID == "" {
		applyResourcePath(&grant, auditLog.ProtoPayload.Metadata.UpdatedGrant.Name)
	}

	if grant.Requester == "" {
		grant.Requester = auditLog.ProtoPayload.AuthenticationInfo.PrincipalEmail
	}

	method := auditLog.ProtoPayload.MethodName
	switch {
	case strings.Contains(method, "EndGrant"):
		grant.Status = pam.GrantStatusEnded
	case strings.Contains(method, "Withdraw"):
		grant.Status = pam.GrantStatusWithdrawn
	case strings.Contains(method, "Approve"):
		grant.Status = pam.GrantStatusApproved
	case strings.Contains(method, "Revoke"):
		grant.Status = pam.GrantStatusRevoked
	default:
		// CreateGrant is a request, not an approval: keep the body's real state so an
		// unapproved grant is not provisioned. Do not coerce to APPROVED here.
	}

	// PAMEndGrant resourceName uses the project number; CreateGrant state is stored
	// under the project ID.
	_, numericErr := strconv.ParseUint(grant.Project, 10, 64)
	if id := auditLog.Resource.Labels.ProjectID; numericErr == nil && id != "" && !strings.Contains(id, "/") {
		grant.Project = id
	}

	if grant.GrantID == "" {
		return nil
	}

	return &grant
}

func mergeGrantFromResponse(dst, src *pam.GrantEvent) {
	if dst.Requester == "" {
		dst.Requester = src.Requester
	}
	if dst.Justification == "" {
		dst.Justification = src.Justification
	}
	if dst.Status == "" {
		dst.Status = src.Status
	}
	if dst.RequestedDuration == 0 {
		dst.RequestedDuration = src.RequestedDuration
	}
	if dst.Name == "" {
		dst.Name = src.Name
	}
}

func applyResourcePath(grant *pam.GrantEvent, path string) {
	path = strings.TrimPrefix(path, "//privilegedaccessmanager.googleapis.com/")
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if (len(parts) != 6 && len(parts) != 8) || parts[2] != "locations" || parts[4] != "entitlements" {
		return
	}
	switch parts[0] {
	case "projects":
		grant.Project = parts[1]
	case "folders", "organizations":
		grant.Project = parts[0] + "/" + parts[1]
	default:
		return
	}
	grant.Location, grant.EntitlementID = parts[3], parts[5]
	if len(parts) == 8 && parts[6] == "grants" {
		grant.GrantID = parts[7]
	}
}
