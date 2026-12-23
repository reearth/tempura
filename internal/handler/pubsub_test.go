package handler

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/logging"
	"github.com/reearth/tempura/internal/mapper"
	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/provider"
	"github.com/reearth/tempura/internal/store"
)

func setupPubSubTestHandler(t *testing.T, mockP *mockProvider) (*PubSubHandler, *store.MemoryStore) {
	t.Helper()

	entitlements := []config.EntitlementConfig{
		{
			ID: "^test:(?P<role>.+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "test_resource",
					Provider: "test",
					Config: map[string]any{
						"username": "{{.Grant.Requester}}",
					},
					OnRevoke: config.OnRevokeConfig{Action: "delete"},
				},
			},
		},
	}

	m, err := mapper.New(entitlements)
	if err != nil {
		t.Fatalf("failed to create mapper: %v", err)
	}

	factory := &mockFactory{provider: mockP}
	logger := logging.NewNullLogger()
	manager := provider.NewManager(factory, logger)
	manager.RegisterProvider(config.ProviderConfig{
		Name:    "test",
		Source:  "test/provider",
		Version: "1.0.0",
	})

	grantStore := store.NewMemoryStore()

	grantHandler := NewGrantHandler(manager, m, grantStore, logger, nil)
	pubsubHandler := NewPubSubHandler(grantHandler, logger)

	return pubsubHandler, grantStore
}

func TestPubSubHandler_HandlePush_ApproveGrant(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	auditLog := pam.AuditLogEntry{
		Timestamp: time.Now(),
	}
	auditLog.ProtoPayload.MethodName = "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.ApproveGrant"
	auditLog.ProtoPayload.ResourceName = "projects/test/locations/global/entitlements/test:admin/grants/grant-123"
	auditLog.ProtoPayload.Request.Grant = pam.GrantEvent{
		GrantID:       "grant-123",
		EntitlementID: "test:admin",
		Requester:     "user@example.com",
	}

	data, err := json.Marshal(auditLog)
	if err != nil {
		t.Fatalf("failed to marshal audit log: %v", err)
	}

	msg := &PubSubMessage{}
	msg.Message.Data = data
	msg.Message.MessageID = "msg-123"

	err = handler.HandlePush(ctx, msg)
	if err != nil {
		t.Fatalf("HandlePush() error = %v", err)
	}

	if mockP.createCalled {
		t.Error("approval alone should not provision access")
	}
}

func TestPubSubHandler_HandlePush_RevokeGrant(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test",
		Location:      "global",
		EntitlementID: "test:admin",
		Resources: []store.ResourceState{
			{
				ResourceID:   "resource-456",
				ResourceType: "test_resource",
				Provider:     "test",
				OnRevoke:     config.OnRevokeConfig{Action: "delete"},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	auditLog := pam.AuditLogEntry{
		Timestamp: time.Now(),
	}
	auditLog.ProtoPayload.MethodName = "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.RevokeGrant"
	auditLog.ProtoPayload.ResourceName = "projects/test/locations/global/entitlements/test:admin/grants/grant-123"
	auditLog.ProtoPayload.Request.Grant = pam.GrantEvent{
		GrantID:       "grant-123",
		EntitlementID: "test:admin",
	}

	data, err := json.Marshal(auditLog)
	if err != nil {
		t.Fatalf("failed to marshal audit log: %v", err)
	}

	msg := &PubSubMessage{}
	msg.Message.Data = data
	msg.Message.MessageID = "msg-123"

	err = handler.HandlePush(ctx, msg)
	if err != nil {
		t.Fatalf("HandlePush() error = %v", err)
	}

	if !mockP.deleteCalled {
		t.Error("DeleteResource not called for revoke grant")
	}
}

func TestPubSubHandler_HandlePush_PAMEndGrant(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "00000000-0000-4000-8000-000000000001",
		Project:       "tempura-prod",
		Location:      "global",
		EntitlementID: "test:admin",
		Resources: []store.ResourceState{
			{
				ResourceID:   "resource-456",
				ResourceType: "test_resource",
				Provider:     "test",
				OnRevoke:     config.OnRevokeConfig{Action: "delete"},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	auditLog := pam.AuditLogEntry{Timestamp: time.Now()}
	auditLog.ProtoPayload.MethodName = "PAMEndGrant"
	auditLog.ProtoPayload.ResourceName = "projects/123456789012/locations/global/entitlements/test:admin/grants/00000000-0000-4000-8000-000000000001"
	auditLog.ProtoPayload.Metadata.UpdatedGrant = pam.GrantEvent{
		Name:      auditLog.ProtoPayload.ResourceName,
		Requester: "user@example.com",
		Status:    pam.GrantStatusEnded,
	}
	auditLog.Resource.Labels.ProjectID = "tempura-prod"

	data, err := json.Marshal(auditLog)
	if err != nil {
		t.Fatalf("failed to marshal audit log: %v", err)
	}

	msg := &PubSubMessage{}
	msg.Message.Data = data
	msg.Message.MessageID = "msg-end"

	if err := handler.HandlePush(ctx, msg); err != nil {
		t.Fatalf("HandlePush() error = %v", err)
	}

	if !mockP.deleteCalled {
		t.Error("DeleteResource not called for PAMEndGrant")
	}
}

func TestPubSubHandler_HandlePush_WithdrawGrant(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	grantState := &store.GrantState{
		GrantID:       "grant-123",
		Project:       "test",
		Location:      "global",
		EntitlementID: "test:admin",
		Resources: []store.ResourceState{
			{
				ResourceID:   "resource-456",
				ResourceType: "test_resource",
				Provider:     "test",
				OnRevoke:     config.OnRevokeConfig{Action: "delete"},
			},
		},
	}
	if err := grantStore.SaveGrantState(ctx, grantState); err != nil {
		t.Fatalf("SaveGrantState() error = %v", err)
	}

	auditLog := pam.AuditLogEntry{Timestamp: time.Now()}
	auditLog.ProtoPayload.MethodName = "google.cloud.privilegedaccessmanager.v1alpha.PrivilegedAccessManager.WithdrawGrant"
	auditLog.ProtoPayload.ResourceName = "projects/test/locations/global/entitlements/test:admin/grants/grant-123"
	auditLog.Resource.Labels.ProjectID = "test"

	data, err := json.Marshal(auditLog)
	if err != nil {
		t.Fatalf("failed to marshal audit log: %v", err)
	}

	msg := &PubSubMessage{}
	msg.Message.Data = data
	msg.Message.MessageID = "msg-withdraw"

	if err := handler.HandlePush(ctx, msg); err != nil {
		t.Fatalf("HandlePush() error = %v", err)
	}

	if !mockP.deleteCalled {
		t.Error("DeleteResource not called for WithdrawGrant")
	}
}

// TestPubSubHandler_HandlePush_CreateGrantRequestDoesNotProvision is the
// regression guard for the critical privilege-escalation: a CreateGrant event
// (a request, not an approval) with no active state must not provision access.
func TestPubSubHandler_HandlePush_CreateGrantRequestDoesNotProvision(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	auditLog := pam.AuditLogEntry{Timestamp: time.Now()}
	auditLog.ProtoPayload.MethodName = "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.CreateGrant"
	auditLog.ProtoPayload.ResourceName = "projects/test/locations/global/entitlements/test:admin/grants/grant-123"
	auditLog.ProtoPayload.Request.Grant = pam.GrantEvent{
		GrantID:       "grant-123",
		EntitlementID: "test:admin",
		Requester:     "user@example.com",
		// No state: this grant is merely requested, awaiting approval.
	}

	data, err := json.Marshal(auditLog)
	if err != nil {
		t.Fatalf("failed to marshal audit log: %v", err)
	}

	msg := &PubSubMessage{}
	msg.Message.Data = data
	msg.Message.MessageID = "msg-123"

	if err := handler.HandlePush(ctx, msg); err != nil {
		t.Fatalf("HandlePush() error = %v", err)
	}

	if mockP.createCalled {
		t.Error("CreateResource must NOT be called for an unapproved CreateGrant request")
	}
}

// TestPubSubHandler_HandlePush_CreateGrantAutoApprovedProvisions verifies the
// auto-approval path still works: a CreateGrant that arrives already active
// provisions access.
func TestPubSubHandler_HandlePush_CreateGrantAutoApprovedProvisions(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	auditLog := pam.AuditLogEntry{Timestamp: time.Now()}
	auditLog.ProtoPayload.MethodName = "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.CreateGrant"
	auditLog.ProtoPayload.ResourceName = "projects/test/locations/global/entitlements/test:admin/grants/grant-123"
	auditLog.ProtoPayload.Request.Grant = pam.GrantEvent{
		GrantID:       "grant-123",
		EntitlementID: "test:admin",
		Requester:     "user@example.com",
		Status:        pam.GrantStatusActive,
	}

	data, err := json.Marshal(auditLog)
	if err != nil {
		t.Fatalf("failed to marshal audit log: %v", err)
	}

	msg := &PubSubMessage{}
	msg.Message.Data = data
	msg.Message.MessageID = "msg-123"

	if err := handler.HandlePush(ctx, msg); err != nil {
		t.Fatalf("HandlePush() error = %v", err)
	}

	if !mockP.createCalled {
		t.Error("CreateResource should be called for an auto-approved (active) CreateGrant")
	}
}

// TestPubSubHandler_HandlePush_RealSelfServiceCreateGrant uses the audit-log
// shape GCP actually emits: resourceName is the entitlement, justification is an
// object, and the grant id / requester / SCHEDULED state live on the response.
func TestPubSubHandler_HandlePush_RealSelfServiceCreateGrant(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	payload := []byte(`{
		"protoPayload": {
			"methodName": "google.cloud.privilegedaccessmanager.v1alpha.PrivilegedAccessManager.CreateGrant",
			"resourceName": "projects/123456789012/locations/global/entitlements/test:admin",
			"authenticationInfo": {"principalEmail": "user@example.com"},
			"request": {
				"grant": {
					"justification": {"unstructuredJustification": "Test"},
					"requestedDuration": "1800s"
				}
			},
			"response": {
				"name": "projects/tempura-prod/locations/global/entitlements/test:admin/grants/grant-123",
				"requester": "user@example.com",
				"requestedDuration": "1800s",
				"justification": {"unstructuredJustification": "Test"},
				"state": "SCHEDULED"
			}
		}
	}`)

	msg := &PubSubMessage{}
	msg.Message.Data = payload
	msg.Message.MessageID = "msg-123"

	if err := handler.HandlePush(ctx, msg); err != nil {
		t.Fatalf("HandlePush() error = %v", err)
	}

	if mockP.createCalled {
		t.Error("scheduled access must wait for activation")
	}
}

func TestPubSubHandler_HandlePush_NonPAMEvent(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	auditLog := pam.AuditLogEntry{
		Timestamp: time.Now(),
	}
	auditLog.ProtoPayload.MethodName = "google.cloud.storage.v1.Buckets.Create"
	auditLog.ProtoPayload.ResourceName = "projects/test/buckets/my-bucket"

	data, err := json.Marshal(auditLog)
	if err != nil {
		t.Fatalf("failed to marshal audit log: %v", err)
	}

	msg := &PubSubMessage{}
	msg.Message.Data = data
	msg.Message.MessageID = "msg-123"

	err = handler.HandlePush(ctx, msg)
	if err != nil {
		t.Fatalf("HandlePush() error = %v", err)
	}

	if mockP.createCalled || mockP.deleteCalled {
		t.Error("should not call provider for non-PAM event")
	}
}

func TestPubSubHandler_HandlePush_InvalidJSON(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)
	ctx := context.Background()

	msg := &PubSubMessage{}
	msg.Message.Data = []byte("invalid json")
	msg.Message.MessageID = "msg-123"

	err := handler.HandlePush(ctx, msg)
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestPubSubHandler_isPAMGrantEvent(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)

	tests := []struct {
		name       string
		methodName string
		resource   string
		want       bool
	}{
		{
			name:       "ApproveGrant method",
			methodName: "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.ApproveGrant",
			want:       true,
		},
		{
			name:       "RevokeGrant method",
			methodName: "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.RevokeGrant",
			want:       true,
		},
		{
			name:       "CreateGrant method",
			methodName: "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.CreateGrant",
			want:       true,
		},
		{
			name:       "DenyGrant method",
			methodName: "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.DenyGrant",
			want:       true,
		},
		{
			name:       "PAMEndGrant system event",
			methodName: "PAMEndGrant",
			want:       true,
		},
		{
			name:       "WithdrawGrant method",
			methodName: "google.cloud.privilegedaccessmanager.v1alpha.PrivilegedAccessManager.WithdrawGrant",
			want:       true,
		},
		{
			name:       "PAM resource pattern",
			methodName: "SomeOtherMethod",
			resource:   "projects/test/locations/global/privilegedaccessmanager/entitlements/test/grants/123",
			want:       true,
		},
		{
			name:       "non-PAM method",
			methodName: "google.cloud.storage.v1.Buckets.Create",
			want:       false,
		},
		{
			name:       "empty method",
			methodName: "",
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auditLog := &pam.AuditLogEntry{}
			auditLog.ProtoPayload.MethodName = tt.methodName
			auditLog.ProtoPayload.ResourceName = tt.resource

			got := handler.isPAMGrantEvent(auditLog)
			if got != tt.want {
				t.Errorf("isPAMGrantEvent() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPubSubHandler_extractGrantEvent(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)

	tests := []struct {
		name         string
		methodName   string
		resourceName string
		grantID      string
		bodyState    pam.GrantStatus // the "state" field from the grant body
		wantStatus   pam.GrantStatus
		wantNil      bool
	}{
		{
			name:       "with grant ID in request",
			methodName: "ApproveGrant",
			grantID:    "grant-123",
			wantStatus: pam.GrantStatusApproved,
		},
		{
			name:         "extract grant ID from resource name",
			methodName:   "ApproveGrant",
			resourceName: "projects/test/locations/global/entitlements/test-ent/grants/grant-456",
			wantStatus:   pam.GrantStatusApproved,
		},
		{
			name:       "revoke status",
			methodName: "RevokeGrant",
			grantID:    "grant-123",
			wantStatus: pam.GrantStatusRevoked,
		},
		{
			name:       "duration expiry is ENDED",
			methodName: "PAMEndGrant",
			grantID:    "grant-123",
			wantStatus: pam.GrantStatusEnded,
		},
		{
			name:       "withdraw status",
			methodName: "WithdrawGrant",
			grantID:    "grant-123",
			wantStatus: pam.GrantStatusWithdrawn,
		},
		{
			// A CreateGrant request without an explicit active state must NOT be
			// coerced to APPROVED — it stays pending and is ignored downstream.
			name:       "create without state stays pending",
			methodName: "CreateGrant",
			grantID:    "grant-123",
			wantStatus: "",
		},
		{
			// An auto-approved entitlement's CreateGrant arrives already ACTIVE, and
			// that real state is preserved so it still provisions.
			name:       "create with active state is preserved",
			methodName: "CreateGrant",
			grantID:    "grant-123",
			bodyState:  pam.GrantStatusActive,
			wantStatus: pam.GrantStatusActive,
		},
		{
			name:       "no grant ID anywhere",
			methodName: "ApproveGrant",
			wantNil:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auditLog := &pam.AuditLogEntry{}
			auditLog.ProtoPayload.MethodName = tt.methodName
			auditLog.ProtoPayload.ResourceName = tt.resourceName
			auditLog.ProtoPayload.Request.Grant.GrantID = tt.grantID
			auditLog.ProtoPayload.Request.Grant.Status = tt.bodyState

			got := handler.extractGrantEvent(auditLog)

			if tt.wantNil {
				if got != nil {
					t.Errorf("expected nil, got %v", got)
				}
				return
			}

			if got == nil {
				t.Fatal("expected grant event, got nil")
			}

			if got.Status != tt.wantStatus {
				t.Errorf("Status = %q, want %q", got.Status, tt.wantStatus)
			}
		})
	}
}

func TestPubSubHandler_extractGrantEvent_CreateGrantResponseName(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)

	auditLog := &pam.AuditLogEntry{}
	auditLog.ProtoPayload.MethodName = "CreateGrant"
	auditLog.ProtoPayload.ResourceName = "projects/123456789012/locations/global/entitlements/test-ent"
	auditLog.ProtoPayload.Response.Name = "projects/tempura-prod/locations/global/entitlements/test-ent/grants/grant-123"
	auditLog.ProtoPayload.Response.Requester = "user@example.com"
	auditLog.ProtoPayload.Response.Status = pam.GrantStatusScheduled
	auditLog.ProtoPayload.Response.Justification = "Test"

	got := handler.extractGrantEvent(auditLog)
	if got == nil {
		t.Fatal("expected grant event from response.name")
	}
	if got.GrantID != "grant-123" {
		t.Errorf("GrantID = %q, want grant-123", got.GrantID)
	}
	if got.EntitlementID != "test-ent" {
		t.Errorf("EntitlementID = %q, want test-ent", got.EntitlementID)
	}
	if got.Requester != "user@example.com" {
		t.Errorf("Requester = %q, want user@example.com", got.Requester)
	}
	if got.Status != pam.GrantStatusScheduled {
		t.Errorf("Status = %q, want SCHEDULED", got.Status)
	}
	if got.Justification != "Test" {
		t.Errorf("Justification = %q, want Test", got.Justification)
	}
}

func TestPubSubHandler_extractGrantEvent_EntitlementFromResourceName(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)

	auditLog := &pam.AuditLogEntry{}
	auditLog.ProtoPayload.MethodName = "ApproveGrant"
	auditLog.ProtoPayload.ResourceName = "projects/test/locations/global/entitlements/my-entitlement/grants/grant-123"

	got := handler.extractGrantEvent(auditLog)
	if got == nil {
		t.Fatal("expected grant event")
	}

	if got.GrantID != "grant-123" {
		t.Errorf("GrantID = %q, want grant-123", got.GrantID)
	}
	if got.EntitlementID != "my-entitlement" {
		t.Errorf("EntitlementID = %q, want my-entitlement", got.EntitlementID)
	}
}

func TestPubSubHandler_extractGrantEvent_PathOverwritesBody(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)

	auditLog := &pam.AuditLogEntry{}
	auditLog.ProtoPayload.MethodName = "ApproveGrant"
	auditLog.ProtoPayload.ResourceName = "projects/proj-a/locations/global/entitlements/github-admin/grants/grant-from-path"
	auditLog.ProtoPayload.Request.Grant = pam.GrantEvent{
		GrantID:       "grant-from-body",
		EntitlementID: "body-entitlement",
		Project:       "body-project",
		Location:      "body-location",
	}

	got := handler.extractGrantEvent(auditLog)
	if got == nil {
		t.Fatal("expected grant event")
	}

	if got.Project != "proj-a" {
		t.Errorf("Project = %q, want proj-a", got.Project)
	}
	if got.Location != "global" {
		t.Errorf("Location = %q, want global", got.Location)
	}
	if got.EntitlementID != "github-admin" {
		t.Errorf("EntitlementID = %q, want github-admin", got.EntitlementID)
	}
	if got.GrantID != "grant-from-path" {
		t.Errorf("GrantID = %q, want grant-from-path", got.GrantID)
	}
}

func TestPubSubHandler_extractGrantEvent_ProjectIDFromLabels(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)

	auditLog := &pam.AuditLogEntry{}
	auditLog.ProtoPayload.MethodName = "PAMEndGrant"
	auditLog.ProtoPayload.ResourceName = "projects/123456789012/locations/global/entitlements/github-admin/grants/grant-123"
	auditLog.Resource.Labels.ProjectID = "tempura-prod"

	got := handler.extractGrantEvent(auditLog)
	if got == nil {
		t.Fatal("expected grant event")
	}
	if got.Project != "tempura-prod" {
		t.Errorf("Project = %q, want tempura-prod", got.Project)
	}
	if got.Status != pam.GrantStatusEnded {
		t.Errorf("Status = %q, want ENDED", got.Status)
	}
}

func TestPubSubHandler_extractGrantEvent_ProjectAndLocation(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupPubSubTestHandler(t, mockP)

	auditLog := &pam.AuditLogEntry{}
	auditLog.ProtoPayload.MethodName = "ApproveGrant"
	auditLog.ProtoPayload.ResourceName = "projects/my-project/locations/us-central1/entitlements/my-entitlement/grants/grant-123"

	got := handler.extractGrantEvent(auditLog)
	if got == nil {
		t.Fatal("expected grant event")
	}

	if got.Project != "my-project" {
		t.Errorf("Project = %q, want my-project", got.Project)
	}
	if got.Location != "us-central1" {
		t.Errorf("Location = %q, want us-central1", got.Location)
	}
	if got.EntitlementID != "my-entitlement" {
		t.Errorf("EntitlementID = %q, want my-entitlement", got.EntitlementID)
	}
	if got.GrantID != "grant-123" {
		t.Errorf("GrantID = %q, want grant-123", got.GrantID)
	}
}

type grantsByName map[string]*pam.GrantEvent

func (g grantsByName) GetGrant(_ context.Context, name string) (*pam.GrantEvent, error) {
	grant, ok := g[name]
	if !ok {
		return nil, pam.ErrNotFound
	}
	return grant, nil
}

func TestPubSubHandler_HandlePush_BodyNameCannotRedirectLiveCheck(t *testing.T) {
	const (
		pendingGrant = "projects/test/locations/global/entitlements/test:admin/grants/pending-grant"
		activeGrant  = "projects/test/locations/global/entitlements/test:viewer/grants/active-grant"
	)

	tests := []struct {
		name         string
		bodyName     string
		expectCreate bool
	}{
		{
			name:     "name of another active grant does not provision a pending grant",
			bodyName: activeGrant,
		},
		{
			name:     "name that only ends with the pending grant path does not provision",
			bodyName: activeGrant + "/locations/global/entitlements/test:admin/grants/pending-grant",
		},
		{
			name:     "matching name still reads the pending grant",
			bodyName: pendingGrant,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockP := &mockProvider{}
			reader := grantsByName{
				pendingGrant: {Status: pam.GrantStatusApprovalAwaited, Requester: "user@example.com"},
				activeGrant:  {Status: pam.GrantStatusActive, Requester: "user@example.com"},
			}
			grantHandler, grantStore := setupTestHandlerWithReader(t, mockP, reader)
			handler := NewPubSubHandler(grantHandler, logging.NewNullLogger())

			auditLog := pam.AuditLogEntry{Timestamp: time.Now()}
			auditLog.ProtoPayload.MethodName = "google.cloud.privilegedaccessmanager.v1.PrivilegedAccessManager.CreateGrant"
			auditLog.ProtoPayload.ResourceName = "projects/test/locations/global/entitlements/test:admin"
			auditLog.ProtoPayload.Request.Grant = pam.GrantEvent{Name: tt.bodyName}
			auditLog.ProtoPayload.Response = pam.GrantEvent{
				Name:      pendingGrant,
				Requester: "user@example.com",
				Status:    pam.GrantStatusApprovalAwaited,
			}

			data, err := json.Marshal(auditLog)
			if err != nil {
				t.Fatalf("failed to marshal audit log: %v", err)
			}

			msg := &PubSubMessage{}
			msg.Message.Data = data

			if err := handler.HandlePush(context.Background(), msg); err != nil {
				t.Fatalf("HandlePush() error = %v", err)
			}

			if mockP.createCalled != tt.expectCreate {
				t.Errorf("createCalled = %v, want %v", mockP.createCalled, tt.expectCreate)
			}
			state, err := grantStore.GetGrantState(context.Background(), pendingGrant)
			if err != nil {
				t.Fatalf("GetGrantState() error = %v", err)
			}
			if state != nil {
				t.Error("no state should be stored for a grant that is still awaiting approval")
			}
		})
	}
}

func TestParentScopeSurvivesProjectLabels(t *testing.T) {
	h := &PubSubHandler{}
	for _, parent := range []string{"projects/demo", "folders/123", "organizations/234"} {
		audit := &pam.AuditLogEntry{}
		audit.ProtoPayload.ResourceName = parent + "/locations/global/entitlements/projects/grants/g"
		audit.Resource.Labels.ProjectID = "other"
		grant := h.extractGrantEvent(audit)
		name, err := pam.ResourceName(grant)
		if err != nil || name != audit.ProtoPayload.ResourceName {
			t.Errorf("name = %q, err = %v", name, err)
		}
	}
}

func TestActivationRetriesUntilLivePAMIsActive(t *testing.T) {
	p := &mockProvider{}
	reader := &statusSequence{statuses: []pam.GrantStatus{pam.GrantStatusScheduled, pam.GrantStatusActivating, pam.GrantStatusActive}}
	h, _ := setupTestHandlerWithReader(t, p, reader)
	sub := NewPubSubHandler(h, logging.NewNullLogger())
	msg := &PubSubMessage{}
	msg.Message.Data = []byte(`{"protoPayload":{"methodName":"PAMActivateGrant","resourceName":"projects/demo/locations/global/entitlements/test:admin/grants/g"}}`)
	for i := range 3 {
		err := sub.HandlePush(t.Context(), msg)
		if (err != nil) != (i < 2) || p.createCalled != (i == 2) {
			t.Fatalf("attempt %d: created %t, error %v", i, p.createCalled, err)
		}
	}
}
