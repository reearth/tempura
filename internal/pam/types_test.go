package pam

import (
	"encoding/json"
	"testing"
	"time"
)

func TestGrantEvent_JSONSerialization(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	grant := GrantEvent{
		GrantID:           "grant-123",
		EntitlementID:     "entitlement-456",
		Requester:         "user@example.com",
		Justification:     "Need access for project",
		RequestedDuration: Duration(2 * time.Hour),
		ApprovedAt:        now,
		ExpiresAt:         now.Add(2 * time.Hour),
		Approver:          "admin@example.com",
		Status:            GrantStatusApproved,
	}

	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var decoded GrantEvent
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if decoded.GrantID != grant.GrantID {
		t.Errorf("GrantID mismatch: got %q, want %q", decoded.GrantID, grant.GrantID)
	}
	if decoded.Status != grant.Status {
		t.Errorf("Status mismatch: got %q, want %q", decoded.Status, grant.Status)
	}
}

func TestGrantStatus_IsProvisionable(t *testing.T) {
	tests := []struct {
		status GrantStatus
		want   bool
	}{
		{GrantStatusApproved, false},
		{GrantStatusActivated, false},
		{GrantStatusActive, true},
		{GrantStatusScheduled, false},
		{GrantStatusActivating, false},
		{GrantStatusEnded, false},
		{GrantStatusRevoked, false},
		{GrantStatusExpired, false},
		{GrantStatusDenied, false},
		{GrantStatusApprovalAwaited, false},
		{"UNKNOWN", false},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			if got := tt.status.IsProvisionable(); got != tt.want {
				t.Errorf("IsProvisionable() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGrantStatus_IsTerminalRevoked(t *testing.T) {
	tests := []struct {
		status GrantStatus
		want   bool
	}{
		{GrantStatusEnded, true},
		{GrantStatusRevoked, true},
		{GrantStatusExpired, true},
		{GrantStatusDenied, true},
		{GrantStatusActivationFailed, true},
		{GrantStatusApproved, false},
		{GrantStatusScheduled, false},
		{GrantStatusApprovalAwaited, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			if got := tt.status.IsTerminalRevoked(); got != tt.want {
				t.Errorf("IsTerminalRevoked() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGrantStatus_Values(t *testing.T) {
	tests := []struct {
		status GrantStatus
		want   string
	}{
		{GrantStatusApproved, "APPROVED"},
		{GrantStatusActivated, "ACTIVATED"},
		{GrantStatusExpired, "EXPIRED"},
		{GrantStatusRevoked, "REVOKED"},
		{GrantStatusEnded, "ENDED"},
	}

	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			if string(tt.status) != tt.want {
				t.Errorf("got %q, want %q", tt.status, tt.want)
			}
		})
	}
}

func TestDuration_UnmarshalJSON(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    time.Duration
		wantErr bool
	}{
		{name: "protobuf string form", input: `"3600s"`, want: time.Hour},
		{name: "minutes string form", input: `"90m"`, want: 90 * time.Minute},
		{name: "numeric nanoseconds", input: `7200000000000`, want: 2 * time.Hour},
		{name: "null", input: `null`, want: 0},
		{name: "empty string", input: `""`, want: 0},
		{name: "invalid string", input: `"not-a-duration"`, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var d Duration
			err := json.Unmarshal([]byte(tt.input), &d)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if d.AsDuration() != tt.want {
				t.Errorf("got %v, want %v", d.AsDuration(), tt.want)
			}
		})
	}
}

// TestGrantEvent_UnmarshalsRealPAMPayload guards against the regression where a
// real PAM/Audit Log grant body (state + string duration) failed to decode.
func TestGrantEvent_UnmarshalsRealPAMPayload(t *testing.T) {
	body := `{"requester":"user@example.com","requestedDuration":"3600s","state":"APPROVED"}`
	var g GrantEvent
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatalf("failed to unmarshal real-shaped payload: %v", err)
	}
	if g.Status != GrantStatusApproved {
		t.Errorf("Status: got %q, want APPROVED (state field must populate Status)", g.Status)
	}
	if g.RequestedDuration.AsDuration() != time.Hour {
		t.Errorf("RequestedDuration: got %v, want 1h", g.RequestedDuration.AsDuration())
	}
}

func TestGrantEvent_UnmarshalsJustification(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "plain string",
			input: `{"justification":"Need access"}`,
			want:  "Need access",
		},
		{
			name:  "PAM unstructured object",
			input: `{"justification":{"unstructuredJustification":"Test"}}`,
			want:  "Test",
		},
		{
			name:  "null",
			input: `{"justification":null}`,
			want:  "",
		},
		{
			name:  "omitted",
			input: `{"requester":"user@example.com"}`,
			want:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var g GrantEvent
			if err := json.Unmarshal([]byte(tt.input), &g); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if g.Justification != tt.want {
				t.Errorf("Justification = %q, want %q", g.Justification, tt.want)
			}
		})
	}
}

// TestGrantEvent_UnmarshalsRealCreateGrantResponse is the payload Cloud Audit
// Logs emit for a self-service CreateGrant. justification is an object and state
// is SCHEDULED (there is no ApproveGrant event).
func TestGrantEvent_UnmarshalsRealCreateGrantResponse(t *testing.T) {
	body := `{
		"name":"projects/tempura-prod/locations/global/entitlements/mongodbatlas-tempura-prod-read/grants/00000000-0000-4000-8000-000000000003",
		"requester":"user@example.com",
		"requestedDuration":"1800s",
		"justification":{"unstructuredJustification":"Test"},
		"state":"SCHEDULED"
	}`
	var g GrantEvent
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatalf("failed to unmarshal CreateGrant response: %v", err)
	}
	if g.Requester != "user@example.com" {
		t.Errorf("Requester = %q", g.Requester)
	}
	if g.Justification != "Test" {
		t.Errorf("Justification = %q, want Test", g.Justification)
	}
	if g.Status != GrantStatusScheduled {
		t.Errorf("Status = %q, want SCHEDULED", g.Status)
	}
	if g.Name == "" {
		t.Error("Name should be populated from the response")
	}
	if g.RequestedDuration.AsDuration() != 30*time.Minute {
		t.Errorf("RequestedDuration = %v, want 30m", g.RequestedDuration.AsDuration())
	}
}

func TestAuditLogEntry_JSONSerialization(t *testing.T) {
	entry := AuditLogEntry{
		Timestamp: time.Now(),
	}
	entry.ProtoPayload.MethodName = "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.ApproveGrant"
	entry.ProtoPayload.ResourceName = "projects/test/locations/global/entitlements/test-entitlement/grants/grant-123"
	entry.ProtoPayload.Request.Grant = GrantEvent{
		GrantID:       "grant-123",
		EntitlementID: "test-entitlement",
		Requester:     "user@example.com",
		Status:        GrantStatusApproved,
	}

	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var decoded AuditLogEntry
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if decoded.ProtoPayload.MethodName != entry.ProtoPayload.MethodName {
		t.Errorf("MethodName mismatch: got %q, want %q", decoded.ProtoPayload.MethodName, entry.ProtoPayload.MethodName)
	}
	if decoded.ProtoPayload.Request.Grant.GrantID != entry.ProtoPayload.Request.Grant.GrantID {
		t.Errorf("GrantID mismatch: got %q, want %q", decoded.ProtoPayload.Request.Grant.GrantID, entry.ProtoPayload.Request.Grant.GrantID)
	}
}

func TestAuditLogEntry_UnmarshalsPAMEndGrant(t *testing.T) {
	raw := []byte(`{
		"protoPayload": {
			"methodName": "PAMEndGrant",
			"resourceName": "projects/123456789012/locations/global/entitlements/mongo-ent/grants/grant-123",
			"metadata": {
				"updatedGrant": {
					"name": "projects/123456789012/locations/global/entitlements/mongo-ent/grants/grant-123",
					"requester": "user@example.com",
					"state": "ENDED",
					"justification": {"unstructuredJustification": "Test"}
				}
			}
		},
		"resource": {"labels": {"project_id": "tempura-prod"}}
	}`)

	var decoded AuditLogEntry
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("failed to unmarshal PAMEndGrant: %v", err)
	}
	if decoded.ProtoPayload.MethodName != "PAMEndGrant" {
		t.Errorf("MethodName = %q", decoded.ProtoPayload.MethodName)
	}
	if decoded.ProtoPayload.Metadata.UpdatedGrant.Status != GrantStatusEnded {
		t.Errorf("updatedGrant.state = %q, want ENDED", decoded.ProtoPayload.Metadata.UpdatedGrant.Status)
	}
	if decoded.ProtoPayload.Metadata.UpdatedGrant.Requester != "user@example.com" {
		t.Errorf("updatedGrant.requester = %q", decoded.ProtoPayload.Metadata.UpdatedGrant.Requester)
	}
	if decoded.Resource.Labels.ProjectID != "tempura-prod" {
		t.Errorf("resource.labels.project_id = %q", decoded.Resource.Labels.ProjectID)
	}
}

func TestGrantExpiryUsesAccessTime(t *testing.T) {
	var g GrantEvent
	err := json.Unmarshal([]byte(`{"requestedDuration":"3600s","timeline":{"events":[{"eventTime":"2026-01-01T09:00:00Z","approved":{"actor":"admin@example.com"}},{"eventTime":"2026-01-01T12:00:00Z","activated":{}}]}}`), &g)
	if err != nil {
		t.Fatal(err)
	}
	if g.Approver != "admin@example.com" || g.ApprovedAt.Hour() != 9 || g.AccessGrantedAt.Hour() != 12 || g.ExpiresAt.Hour() != 13 {
		t.Fatalf("unexpected timeline: %+v", g)
	}
}
