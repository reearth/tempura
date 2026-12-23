// Package pam provides types for Google Cloud Privileged Access Manager events.
//
// Official PAM API documentation:
//   - REST API: https://cloud.google.com/iam/docs/reference/pam/rest
//   - Grant resource: https://cloud.google.com/iam/docs/reference/pam/rest/v1/projects.locations.entitlements.grants
//   - Audit logging: https://cloud.google.com/iam/docs/audit-logging/audit-logging-pam
package pam

import (
	"encoding/json"
	"fmt"
	"time"
)

// GrantEvent is Tempura's internal representation of a PAM grant event.
//
// This struct is populated from Audit Log entries received via PubSub, not directly
// from the PAM API. Some fields are extracted from the resourceName path, and others
// are simplified from the official Grant resource structure.
//
// Official Grant resource structure (for reference):
//
//	{
//	  "name": "projects/{project}/locations/{location}/entitlements/{entitlement}/grants/{grant}",
//	  "createTime": "...",
//	  "updateTime": "...",
//	  "requester": "user@example.com",
//	  "requestedDuration": "3600s",
//	  "justification": { "unstructuredJustification": "..." },
//	  "state": "APPROVED|DENIED|ACTIVATED|...",
//	  "timeline": { "events": [...] },
//	  "privilegedAccess": { "gcpIamAccess": {...} }
//	}
//
// See: https://cloud.google.com/iam/docs/reference/pam/rest/v1/projects.locations.entitlements.grants#Grant
type GrantEvent struct {
	// GrantID is extracted from the resource name path.
	//
	// Resource name formats:
	//   - projects/{project-id|project-number}/locations/{region}/entitlements/{entitlement-id}/grants/{grant-id}
	//   - folders/{folder-number}/locations/{region}/entitlements/{entitlement-id}/grants/{grant-id}
	//   - organizations/{organization-number}/locations/{region}/entitlements/{entitlement-id}/grants/{grant-id}
	//
	// See: https://cloud.google.com/iam/docs/reference/pam/rest/v1/projects.locations.entitlements.grants
	GrantID string `json:"grantId"`

	// EntitlementID is extracted from the resource name path.
	//
	// Entitlement ID constraints (from API):
	//   - 4-63 characters in length
	//   - Valid characters: [a-z], [0-9], and "-"
	//   - First character must be [a-z]
	//   - Must be unique among all entitlements under the same parent
	//
	// Example entitlement resource names:
	//   - projects/my-project/locations/global/entitlements/storage-admin-access
	//   - organizations/123456789/locations/us-central1/entitlements/prod-db-reader
	//
	// See: https://cloud.google.com/iam/docs/reference/pam/rest/v1/projects.locations.entitlements
	EntitlementID string `json:"entitlementId"`

	// Requester is the email of the principal requesting the grant.
	// Maps to: Grant.requester
	Requester string `json:"requester"`

	// Justification is the unstructured justification text.
	// Maps to: Grant.justification.unstructuredJustification
	Justification string `json:"justification"`

	// Name is the full PAM resource name from an audit-log response body.
	// Format: projects/{project}/locations/{location}/entitlements/{entitlement}/grants/{grant}
	Name string `json:"name,omitempty"`

	// RequestedDuration is the requested access duration.
	// Maps to: Grant.requestedDuration (API returns as string like "3600s")
	RequestedDuration Duration `json:"requestedDuration"`

	// ApprovedAt is extracted from timeline events.
	// Maps to: Grant.timeline.events[].approved.eventTime
	ApprovedAt time.Time `json:"approvedAt"`

	// ExpiresAt is calculated or extracted from timeline.
	ExpiresAt time.Time `json:"expiresAt"`

	// Approver is extracted from timeline events.
	// Maps to: Grant.timeline.events[].approved.actor
	Approver string `json:"approver"`

	// Status represents the grant state. The PAM payload emits this field as "state".
	// See: https://cloud.google.com/iam/docs/reference/pam/rest/v1/projects.locations.entitlements.grants#State
	Status GrantStatus `json:"state"`

	AccessGrantedAt time.Time `json:"-"`

	// Project is the GCP project ID extracted from resourceName.
	// Extracted from: projects/{project}/locations/...
	Project string `json:"project,omitempty"`

	// Location is the GCP location extracted from resourceName.
	// Extracted from: .../locations/{location}/...
	Location string `json:"location,omitempty"`
}

// GrantStatus represents the state of a grant.
//
// See: https://cloud.google.com/iam/docs/reference/pam/rest/v1/projects.locations.entitlements.grants#State
type GrantStatus string

const (
	// GrantStatusApproved indicates the grant has been approved.
	GrantStatusApproved GrantStatus = "APPROVED"
	// GrantStatusActivated indicates the grant is currently active.
	GrantStatusActivated GrantStatus = "ACTIVATED"
	// GrantStatusActive indicates PAM has granted access.
	GrantStatusActive GrantStatus = "ACTIVE"
	// GrantStatusScheduled indicates the grant is approved and waiting to activate.
	// Self-service entitlements emit this on CreateGrant; there is no separate ApproveGrant.
	GrantStatusScheduled GrantStatus = "SCHEDULED"
	// GrantStatusActivating indicates PAM is in the process of granting access.
	GrantStatusActivating GrantStatus = "ACTIVATING"
	// GrantStatusExpired indicates the grant has expired.
	GrantStatusExpired GrantStatus = "EXPIRED"
	// GrantStatusRevoked indicates the grant was revoked.
	GrantStatusRevoked GrantStatus = "REVOKED"
	// GrantStatusEnded indicates PAM took access back after the requested duration.
	// Duration expiry emits a PAMEndGrant system event, not RevokeGrant.
	GrantStatusEnded GrantStatus = "ENDED"
	// GrantStatusDenied indicates the approval workflow denied the grant.
	GrantStatusDenied GrantStatus = "DENIED"
	// GrantStatusApprovalAwaited indicates the grant is waiting for approval.
	GrantStatusApprovalAwaited GrantStatus = "APPROVAL_AWAITED"
	// GrantStatusActivationFailed indicates PAM could not grant access.
	GrantStatusActivationFailed GrantStatus = "ACTIVATION_FAILED"
	// GrantStatusRevoking indicates access is being revoked.
	GrantStatusRevoking GrantStatus = "REVOKING"
	// GrantStatusWithdrawn indicates the requester withdrew the grant.
	GrantStatusWithdrawn GrantStatus = "WITHDRAWN"
	// GrantStatusWithdrawing indicates the grant is being withdrawn.
	GrantStatusWithdrawing GrantStatus = "WITHDRAWING"
)

// IsProvisionable reports whether the live PAM state should create external access.
func (s GrantStatus) IsProvisionable() bool {
	return s == GrantStatusActive
}

// IsTerminalRevoked reports whether the live PAM state means access must not exist.
func (s GrantStatus) IsTerminalRevoked() bool {
	switch s {
	case GrantStatusRevoked, GrantStatusExpired, GrantStatusEnded, GrantStatusDenied,
		GrantStatusActivationFailed, GrantStatusRevoking, GrantStatusWithdrawn, GrantStatusWithdrawing:
		return true
	default:
		return false
	}
}

// Duration accepts the PAM/Audit Log string form ("3600s") as well as the numeric
// form, unlike a plain time.Duration which rejects the string and fails the decode.
type Duration time.Duration

func (d Duration) AsDuration() time.Duration { return time.Duration(d) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] != '"' {
		var n int64
		if err := json.Unmarshal(b, &n); err != nil {
			return fmt.Errorf("invalid numeric duration: %w", err)
		}
		*d = Duration(n)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("invalid duration string: %w", err)
	}
	if s == "" {
		return nil
	}
	parsed, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	*d = Duration(parsed)
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) {
	if d == 0 {
		return json.Marshal("0s")
	}
	return json.Marshal(time.Duration(d).String())
}

// UnmarshalJSON accepts both the API object form
// {"unstructuredJustification":"..."} and a plain string used in tests.
func (g *GrantEvent) UnmarshalJSON(data []byte) error {
	type plain GrantEvent
	aux := struct {
		*plain
		Justification json.RawMessage `json:"justification"`
		AuditTrail    struct {
			AccessGrantTime time.Time `json:"accessGrantTime"`
		} `json:"auditTrail"`
		Timeline struct {
			Events []struct {
				EventTime time.Time `json:"eventTime"`
				Approved  *struct {
					Actor string `json:"actor"`
				} `json:"approved"`
				Activated *struct{} `json:"activated"`
			} `json:"events"`
		} `json:"timeline"`
	}{plain: (*plain)(g)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	text, err := parseJustification(aux.Justification)
	if err != nil {
		return fmt.Errorf("justification: %w", err)
	}
	g.Justification = text
	g.AccessGrantedAt = aux.AuditTrail.AccessGrantTime
	for _, event := range aux.Timeline.Events {
		if event.Approved != nil {
			g.Approver = event.Approved.Actor
			g.ApprovedAt = event.EventTime
		}
		if event.Activated != nil && g.AccessGrantedAt.IsZero() {
			g.AccessGrantedAt = event.EventTime
		}
	}
	if !g.AccessGrantedAt.IsZero() && g.RequestedDuration > 0 {
		g.ExpiresAt = g.AccessGrantedAt.Add(g.RequestedDuration.AsDuration())
	}
	return nil
}

func parseJustification(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	var obj struct {
		UnstructuredJustification string `json:"unstructuredJustification"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", err
	}
	return obj.UnstructuredJustification, nil
}

// AuditLogEntry represents the structure of a PAM audit log entry from PubSub.
//
// When PAM operations occur, they generate Cloud Audit Logs that can be routed
// to PubSub via a log sink. This struct represents the relevant fields from
// those audit log entries.
//
// Audit log methods include:
//   - google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.ApproveGrant
//   - google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.DenyGrant
//   - google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.RevokeGrant
//   - google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.CreateGrant
//   - google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.WithdrawGrant
//   - PAMEndGrant (system event when the requested duration elapses)
//
// See: https://cloud.google.com/iam/docs/audit-logging/audit-logging-pam
type AuditLogEntry struct {
	ProtoPayload struct {
		// MethodName is the PAM API method that was called.
		// Example: "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.ApproveGrant"
		MethodName string `json:"methodName"`

		Request struct {
			// Grant contains the grant data from the API request.
			Grant GrantEvent `json:"grant"`
		} `json:"request"`

		// Response is the Grant resource returned by CreateGrant.
		// CreateGrant's request body has no grant ID, requester, or state;
		// those live here. ApproveGrant/RevokeGrant often leave this empty.
		Response GrantEvent `json:"response"`

		// Metadata carries the grant on PAM system events (PAMEndGrant).
		// Those logs have empty request/response.
		Metadata struct {
			UpdatedGrant GrantEvent `json:"updatedGrant"`
		} `json:"metadata"`

		AuthenticationInfo struct {
			PrincipalEmail string `json:"principalEmail"`
		} `json:"authenticationInfo"`

		// ResourceName is the full resource path of the grant.
		// Format: projects/{project}/locations/{location}/entitlements/{entitlement}/grants/{grant}
		ResourceName string `json:"resourceName"`
	} `json:"protoPayload"`

	// Resource labels include project_id. PAMEndGrant resourceName uses the
	// project number, while grant state is stored under the project ID.
	Resource struct {
		Labels struct {
			ProjectID string `json:"project_id"`
		} `json:"labels"`
	} `json:"resource"`

	Timestamp time.Time `json:"timestamp"`
}
