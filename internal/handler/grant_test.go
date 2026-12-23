package handler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/logging"
	"github.com/reearth/tempura/internal/mapper"
	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/provider"
	"github.com/reearth/tempura/internal/store"
)

type mockProvider struct {
	createErr       error
	readErr         error
	updateErr       error
	deleteErr       error
	createCalled    bool
	readCalled      bool
	updateCalled    bool
	deleteCalled    bool
	deleteWithState bool
	importAndDelete bool
	lastType        string
	lastID          string
	lastConfig      map[string]any
	lastPriorState  map[string]any
}

func (m *mockProvider) Configure(ctx context.Context, config map[string]any) error {
	return nil
}

func (m *mockProvider) ReadDataSource(ctx context.Context, dataSourceType string, config map[string]any) (*provider.ResourceState, error) {
	return &provider.ResourceState{
		ID:         "data-123",
		Type:       dataSourceType,
		Attributes: map[string]any{"id": "data-123"},
	}, nil
}

func (m *mockProvider) CreateResource(ctx context.Context, resourceType string, config map[string]any) (*provider.ResourceState, error) {
	m.createCalled = true
	m.lastType = resourceType
	m.lastConfig = config
	if m.createErr != nil {
		return nil, m.createErr
	}
	return &provider.ResourceState{ID: "resource-123", Type: resourceType}, nil
}

func (m *mockProvider) ReadResource(ctx context.Context, resourceType string, id string) (*provider.ResourceState, error) {
	m.readCalled = true
	m.lastType = resourceType
	m.lastID = id
	if m.readErr != nil {
		return nil, m.readErr
	}
	return &provider.ResourceState{ID: id, Type: resourceType}, nil
}

func (m *mockProvider) UpdateResource(ctx context.Context, resourceType string, id string, config map[string]any) (*provider.ResourceState, error) {
	m.updateCalled = true
	m.lastType = resourceType
	m.lastID = id
	m.lastConfig = config
	if m.updateErr != nil {
		return nil, m.updateErr
	}
	return &provider.ResourceState{ID: id, Type: resourceType}, nil
}

func (m *mockProvider) DeleteResource(ctx context.Context, resourceType string, id string) error {
	m.deleteCalled = true
	m.lastType = resourceType
	m.lastID = id
	return m.deleteErr
}

func (m *mockProvider) DeleteResourceWithState(ctx context.Context, resourceType string, id string, priorState map[string]any) error {
	m.deleteCalled = true
	m.deleteWithState = true
	m.lastType = resourceType
	m.lastID = id
	m.lastPriorState = priorState
	return m.deleteErr
}

func (m *mockProvider) ImportResource(ctx context.Context, resourceType string, id string) (*provider.ResourceState, error) {
	return &provider.ResourceState{
		ID:         id,
		Type:       resourceType,
		Attributes: map[string]any{"id": id, "etag": "mock-etag"},
	}, nil
}

func (m *mockProvider) ImportAndDeleteResource(ctx context.Context, resourceType string, id string) error {
	m.deleteCalled = true
	m.importAndDelete = true
	m.lastType = resourceType
	m.lastID = id
	return m.deleteErr
}

func (m *mockProvider) Close() error {
	return nil
}

type mockFactory struct {
	provider *mockProvider
}

func (f *mockFactory) Create(ctx context.Context, source string, version string) (provider.Provider, error) {
	return f.provider, nil
}

func setupTestHandler(t *testing.T, mockP *mockProvider) (*GrantHandler, *store.MemoryStore) {
	t.Helper()
	return setupTestHandlerWithReader(t, mockP, nil)
}

func setupTestHandlerWithReader(t *testing.T, mockP *mockProvider, grants pam.GrantReader) (*GrantHandler, *store.MemoryStore) {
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
						"role":     "{{.Captures.role}}",
					},
					OnRevoke: config.OnRevokeConfig{
						Action: "delete",
					},
				},
			},
		},
		{
			ID: "^atlas-user:(?P<role>.+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "mongodbatlas_database_user",
					Provider: "test",
					Config: map[string]any{
						"username":           "{{.Grant.Requester}}",
						"project_id":         "{{.Context.project.project_id}}",
						"auth_database_name": "$external",
					},
					ResourceID: "{{.Grant.Requester}}-$external",
					OnRevoke: config.OnRevokeConfig{
						Action: "delete",
					},
				},
			},
		},
		{
			ID: "^update:(?P<name>.+)$",
			Resources: []config.ResourceDefinition{
				{
					Type:     "update_resource",
					Provider: "test",
					Config: map[string]any{
						"name": "{{.Captures.name}}",
					},
					OnRevoke: config.OnRevokeConfig{
						Action: "update",
						UpdateConfig: map[string]any{
							"disabled": true,
						},
					},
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

	handler := NewGrantHandler(manager, m, grantStore, logger, grants)

	return handler, grantStore
}

func TestGrantHandler_HandleGrantApproved(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
		Requester:     "user@example.com",
		ExpiresAt:     time.Now().Add(time.Hour),
	}

	err := handler.HandleGrantApproved(ctx, grant)
	if err != nil {
		t.Fatalf("HandleGrantApproved() error = %v", err)
	}

	if !mockP.createCalled {
		t.Error("CreateResource not called")
	}
	if mockP.lastType != "test_resource" {
		t.Errorf("resource type = %q, want test_resource", mockP.lastType)
	}

	key, err := store.StateKey(grant.Project, grant.Location, grant.EntitlementID, grant.GrantID)
	if err != nil {
		t.Fatalf("StateKey() error = %v", err)
	}
	state, err := grantStore.GetGrantState(ctx, key)
	if err != nil {
		t.Fatalf("GetGrantState() error = %v", err)
	}
	if state == nil {
		t.Fatal("grant state not saved")
	}
	if len(state.Resources) == 0 {
		t.Fatal("no resources in grant state")
	}
	if state.Resources[0].ResourceID != "resource-123" {
		t.Errorf("ResourceID = %q, want resource-123", state.Resources[0].ResourceID)
	}
}

func TestGrantHandler_HandleGrantApproved_MissingProject(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupTestHandler(t, mockP)
	ctx := context.Background()

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		EntitlementID: "test:admin",
		Requester:     "user@example.com",
	}

	err := handler.HandleGrantApproved(ctx, grant)
	if err == nil {
		t.Fatal("expected error when project is missing")
	}
}

func TestGrantHandler_HandleGrantApproved_SameGrantIDDifferentProjects(t *testing.T) {
	mockP := &mockProvider{}
	handler, grantStore := setupTestHandler(t, mockP)
	ctx := context.Background()

	grantA := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "proj-a",
		Location:      "global",
		EntitlementID: "test:admin",
		Requester:     "user-a@example.com",
		ExpiresAt:     time.Now().Add(time.Hour),
	}
	grantB := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "proj-b",
		Location:      "global",
		EntitlementID: "test:admin",
		Requester:     "user-b@example.com",
		ExpiresAt:     time.Now().Add(time.Hour),
	}

	if err := handler.HandleGrantApproved(ctx, grantA); err != nil {
		t.Fatalf("HandleGrantApproved(proj-a) error = %v", err)
	}
	if err := handler.HandleGrantApproved(ctx, grantB); err != nil {
		t.Fatalf("HandleGrantApproved(proj-b) error = %v", err)
	}

	keyA, err := store.StateKey(grantA.Project, grantA.Location, grantA.EntitlementID, grantA.GrantID)
	if err != nil {
		t.Fatalf("StateKey(proj-a) error = %v", err)
	}
	keyB, err := store.StateKey(grantB.Project, grantB.Location, grantB.EntitlementID, grantB.GrantID)
	if err != nil {
		t.Fatalf("StateKey(proj-b) error = %v", err)
	}

	stateA, err := grantStore.GetGrantState(ctx, keyA)
	if err != nil {
		t.Fatalf("GetGrantState(proj-a) error = %v", err)
	}
	stateB, err := grantStore.GetGrantState(ctx, keyB)
	if err != nil {
		t.Fatalf("GetGrantState(proj-b) error = %v", err)
	}
	if stateA == nil || stateB == nil {
		t.Fatal("expected both project grant states to be persisted")
	}
	if stateA.Project != "proj-a" || stateB.Project != "proj-b" {
		t.Errorf("projects = %q / %q, want proj-a / proj-b", stateA.Project, stateB.Project)
	}
}

func TestGrantHandler_HandleGrantApproved_NoMapping(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupTestHandler(t, mockP)
	ctx := context.Background()

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "unknown:something",
		Requester:     "user@example.com",
	}

	err := handler.HandleGrantApproved(ctx, grant)
	if err == nil {
		t.Error("expected error for unmapped entitlement")
	}
}

func TestGrantHandler_HandleGrantApproved_CreateError(t *testing.T) {
	mockP := &mockProvider{createErr: errors.New("create failed")}
	handler, _ := setupTestHandler(t, mockP)
	ctx := context.Background()

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
		Requester:     "user@example.com",
	}

	err := handler.HandleGrantApproved(ctx, grant)
	if err == nil {
		t.Error("expected error when create fails")
	}
}

func TestGrantHandler_Handle_StatusRouting(t *testing.T) {
	tests := []struct {
		name         string
		status       pam.GrantStatus
		expectCreate bool
		expectDelete bool
	}{
		{
			name:         "active triggers create",
			status:       pam.GrantStatusActive,
			expectCreate: true,
		},
		{
			name:   "scheduled waits for activation",
			status: pam.GrantStatusScheduled,
		},
		{
			name:         "revoked triggers delete",
			status:       pam.GrantStatusRevoked,
			expectDelete: true,
		},
		{
			name:         "expired triggers delete",
			status:       pam.GrantStatusExpired,
			expectDelete: true,
		},
		{
			name:         "ended triggers delete",
			status:       pam.GrantStatusEnded,
			expectDelete: true,
		},
		{
			name:   "ended without stored state is a no-op",
			status: pam.GrantStatusEnded,
		},
		{
			name:   "activating waits for activation",
			status: pam.GrantStatusActivating,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockP := &mockProvider{}
			handler, grantStore := setupTestHandler(t, mockP)
			ctx := context.Background()

			if tt.expectDelete {
				grantState := &store.GrantState{
					GrantID:       "grant-123",
					Project:       "test-project",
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
			}

			grant := &pam.GrantEvent{
				GrantID:       "grant-123",
				Project:       "test-project",
				Location:      "global",
				EntitlementID: "test:admin",
				Requester:     "user@example.com",
				Status:        tt.status,
			}

			err := handler.Handle(ctx, grant)
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}

			if tt.expectCreate != mockP.createCalled {
				t.Errorf("create = %v, want %v", mockP.createCalled, tt.expectCreate)
			}
			if tt.expectDelete && !mockP.deleteCalled {
				t.Error("expected DeleteResource to be called")
			}
		})
	}
}

func TestGrantHandler_Handle_UnknownStatus(t *testing.T) {
	mockP := &mockProvider{}
	handler, _ := setupTestHandler(t, mockP)
	ctx := context.Background()

	grant := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
		Status:        "UNKNOWN",
	}

	err := handler.Handle(ctx, grant)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	if mockP.createCalled || mockP.deleteCalled {
		t.Error("should not call provider for unknown status")
	}
}

type stubGrantReader struct {
	grant   *pam.GrantEvent
	err     error
	gotName string
}

func (s *stubGrantReader) GetGrant(_ context.Context, name string) (*pam.GrantEvent, error) {
	s.gotName = name
	if s.err != nil {
		return nil, s.err
	}
	return s.grant, nil
}

func TestGrantHandler_Handle_UsesLivePAMState(t *testing.T) {
	scheduledAudit := &pam.GrantEvent{
		GrantID:       "grant-123",
		Project:       "test-project",
		Location:      "global",
		EntitlementID: "test:admin",
		Requester:     "user@example.com",
		Status:        pam.GrantStatusScheduled,
		ExpiresAt:     time.Now().Add(time.Hour),
	}

	tests := []struct {
		name         string
		reader       pam.GrantReader
		expectCreate bool
		wantErr      bool
	}{
		{
			name: "live ENDED does not provision even if audit log is SCHEDULED",
			reader: &stubGrantReader{grant: &pam.GrantEvent{
				Status: pam.GrantStatusEnded,
			}},
		},
		{
			name: "live ACTIVE provisions",
			reader: &stubGrantReader{grant: &pam.GrantEvent{
				Status:    pam.GrantStatusActive,
				Requester: "user@example.com",
			}},
			expectCreate: true,
		},
		{
			name:    "GetGrant error fails closed so Pub/Sub retries",
			reader:  &stubGrantReader{err: errors.New("pam get grant: HTTP 403: permission denied")},
			wantErr: true,
		},
		{
			name:   "missing grant is treated as ended",
			reader: &stubGrantReader{err: pam.ErrNotFound},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockP := &mockProvider{}
			handler, _ := setupTestHandlerWithReader(t, mockP, tt.reader)
			grant := *scheduledAudit
			err := handler.Handle(context.Background(), &grant)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
			} else if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if tt.expectCreate != mockP.createCalled {
				t.Errorf("createCalled = %v, want %v", mockP.createCalled, tt.expectCreate)
			}
		})
	}
}

type providerFactoryFunc func() provider.Provider

func (f providerFactoryFunc) Create(context.Context, string, string) (provider.Provider, error) {
	return f(), nil
}

type cancelingProvider struct {
	*mockProvider
	cancel     context.CancelFunc
	cancelOn   int
	failCancel bool
	creates    int
	deleted    []string
}

func (p *cancelingProvider) CreateResource(ctx context.Context, resourceType string, config map[string]any) (*provider.ResourceState, error) {
	p.creates++
	if p.creates == p.cancelOn {
		p.cancel()
		if p.failCancel {
			return nil, ctx.Err()
		}
	}
	return &provider.ResourceState{ID: fmt.Sprintf("resource-%d", p.creates), Type: resourceType}, nil
}

func (p *cancelingProvider) ImportAndDeleteResource(ctx context.Context, resourceType string, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.deleted = append(p.deleted, id)
	return nil
}

type ctxCheckingStore struct {
	store.Store
}

func (s ctxCheckingStore) SaveGrantState(ctx context.Context, state *store.GrantState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.Store.SaveGrantState(ctx, state)
}

func TestGrantHandler_HandleGrantApproved_RequestCanceled(t *testing.T) {
	tests := []struct {
		name        string
		cancelOn    int
		failCancel  bool
		wantErr     bool
		wantDeleted []string
		wantState   bool
	}{
		{
			name:        "create aborted by cancellation still rolls back the earlier resource",
			cancelOn:    2,
			failCancel:  true,
			wantErr:     true,
			wantDeleted: []string{"resource-1"},
		},
		{
			name:      "cancellation after the last create still persists state",
			cancelOn:  2,
			wantState: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := mapper.New([]config.EntitlementConfig{{
				ID: "^two-resources$",
				Resources: []config.ResourceDefinition{
					{Type: "first_resource", Provider: "test", OnRevoke: config.OnRevokeConfig{Action: "delete"}},
					{Type: "second_resource", Provider: "test", OnRevoke: config.OnRevokeConfig{Action: "delete"}},
				},
			}})
			if err != nil {
				t.Fatalf("failed to create mapper: %v", err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			p := &cancelingProvider{mockProvider: &mockProvider{}, cancel: cancel, cancelOn: tt.cancelOn, failCancel: tt.failCancel}
			logger := logging.NewNullLogger()
			manager := provider.NewManager(providerFactoryFunc(func() provider.Provider { return p }), logger)
			manager.RegisterProvider(config.ProviderConfig{Name: "test", Source: "test/provider", Version: "1.0.0"})

			memory := store.NewMemoryStore()
			handler := NewGrantHandler(manager, m, ctxCheckingStore{memory}, logger, nil)

			grant := &pam.GrantEvent{
				GrantID:       "grant-123",
				Project:       "test-project",
				Location:      "global",
				EntitlementID: "two-resources",
				Requester:     "user@example.com",
				Status:        pam.GrantStatusApproved,
			}

			err = handler.HandleGrantApproved(ctx, grant)
			if (err != nil) != tt.wantErr {
				t.Fatalf("HandleGrantApproved() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !slices.Equal(p.deleted, tt.wantDeleted) {
				t.Errorf("deleted = %v, want %v", p.deleted, tt.wantDeleted)
			}

			key, err := store.StateKey(grant.Project, grant.Location, grant.EntitlementID, grant.GrantID)
			if err != nil {
				t.Fatalf("StateKey() error = %v", err)
			}
			state, err := memory.GetGrantState(context.Background(), key)
			if err != nil {
				t.Fatalf("GetGrantState() error = %v", err)
			}
			if (state != nil) != tt.wantState {
				t.Errorf("state stored = %v, want %v", state != nil, tt.wantState)
			}
		})
	}
}

type blockingProvider struct {
	*mockProvider
	release chan struct{}
	creates atomic.Int32
	deletes atomic.Int32
}

func (p *blockingProvider) CreateResource(ctx context.Context, resourceType string, config map[string]any) (*provider.ResourceState, error) {
	if p.creates.Add(1) == 1 {
		<-p.release
	}
	return &provider.ResourceState{ID: "resource-123", Type: resourceType}, nil
}

func (p *blockingProvider) ImportAndDeleteResource(ctx context.Context, resourceType string, id string) error {
	p.deletes.Add(1)
	return nil
}

type statusSequence struct {
	mu       sync.Mutex
	statuses []pam.GrantStatus
}

func (s *statusSequence) GetGrant(context.Context, string) (*pam.GrantEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.statuses[0]
	if len(s.statuses) > 1 {
		s.statuses = s.statuses[1:]
	}
	return &pam.GrantEvent{Status: status, Requester: "user@example.com"}, nil
}

func TestGrantHandler_Handle_SerializesSameGrant(t *testing.T) {
	tests := []struct {
		name        string
		liveStates  []pam.GrantStatus
		wantCreates int32
		wantDeletes int32
		wantState   bool
	}{
		{
			name:        "redelivered approval waits and then skips as already processed",
			liveStates:  []pam.GrantStatus{pam.GrantStatusActive},
			wantCreates: 1,
			wantState:   true,
		},
		{
			name:        "revoke during provisioning waits and then removes the resource",
			liveStates:  []pam.GrantStatus{pam.GrantStatusActive, pam.GrantStatusRevoked},
			wantCreates: 1,
			wantDeletes: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, err := mapper.New([]config.EntitlementConfig{{
					ID: "^test:admin$",
					Resources: []config.ResourceDefinition{
						{Type: "test_resource", Provider: "test", OnRevoke: config.OnRevokeConfig{Action: "delete"}},
					},
				}})
				if err != nil {
					t.Fatalf("failed to create mapper: %v", err)
				}

				p := &blockingProvider{mockProvider: &mockProvider{}, release: make(chan struct{})}
				logger := logging.NewNullLogger()
				manager := provider.NewManager(providerFactoryFunc(func() provider.Provider { return p }), logger)
				manager.RegisterProvider(config.ProviderConfig{Name: "test", Source: "test/provider", Version: "1.0.0"})

				grantStore := store.NewMemoryStore()
				handler := NewGrantHandler(manager, m, grantStore, logger, &statusSequence{statuses: tt.liveStates})

				event := pam.GrantEvent{
					GrantID:       "grant-123",
					Project:       "test-project",
					Location:      "global",
					EntitlementID: "test:admin",
				}

				errs := make(chan error, 2)
				deliver := func() {
					grant := event
					errs <- handler.Handle(t.Context(), &grant)
				}

				go deliver()
				synctest.Wait()
				if got := p.creates.Load(); got != 1 {
					t.Fatalf("creates = %d, want the first delivery to be provisioning", got)
				}

				go deliver()
				synctest.Wait()
				if creates, deletes := p.creates.Load(), p.deletes.Load(); creates != 1 || deletes != 0 {
					t.Fatalf("creates = %d, deletes = %d while the first delivery is in flight, want 1 and 0", creates, deletes)
				}

				close(p.release)
				for range 2 {
					if err := <-errs; err != nil {
						t.Errorf("Handle() error = %v", err)
					}
				}

				if got := p.creates.Load(); got != tt.wantCreates {
					t.Errorf("creates = %d, want %d", got, tt.wantCreates)
				}
				if got := p.deletes.Load(); got != tt.wantDeletes {
					t.Errorf("deletes = %d, want %d", got, tt.wantDeletes)
				}

				key, err := store.StateKey(event.Project, event.Location, event.EntitlementID, event.GrantID)
				if err != nil {
					t.Fatalf("StateKey() error = %v", err)
				}
				state, err := grantStore.GetGrantState(t.Context(), key)
				if err != nil {
					t.Fatalf("GetGrantState() error = %v", err)
				}
				if state == nil || (state.Phase != store.Completed) != tt.wantState {
					t.Errorf("saved state %+v, want active=%v", state, tt.wantState)
				}
			})
		})
	}
}

func TestGrantLocks_AcquireStopsWaitingWhenContextIsDone(t *testing.T) {
	var locks grantLocks

	release, err := locks.acquire(t.Context(), "grant")
	if err != nil {
		t.Fatalf("acquire() error = %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := locks.acquire(ctx, "grant"); !errors.Is(err, context.Canceled) {
		t.Errorf("acquire() on a held grant with a canceled context: error = %v, want context.Canceled", err)
	}

	release()
	if len(locks.locks) != 0 {
		t.Errorf("released locks should be forgotten, %d remain", len(locks.locks))
	}

	release, err = locks.acquire(t.Context(), "grant")
	if err != nil {
		t.Fatalf("acquire() after release error = %v", err)
	}
	release()
}

type contextProvider struct {
	*mockProvider
	reads []string
}

func (p *contextProvider) ReadDataSource(ctx context.Context, typ string, cfg map[string]any) (*provider.ResourceState, error) {
	p.reads = append(p.reads, typ)
	return &provider.ResourceState{Attributes: map[string]any{"id": cfg["name"].(string) + "-" + typ}}, nil
}

func TestContextChainResolvesOnlyRequiredDataSources(t *testing.T) {
	m, err := mapper.New([]config.EntitlementConfig{{ID: "^demo$", Resources: []config.ResourceDefinition{{
		Provider: "test", Type: "member",
		Contexts: []config.ContextDefinition{
			{ID: "role", Source: "role", Config: map[string]any{"name": "{{ .Context.team.id }}"}},
			{ID: "team", Source: "team", Config: map[string]any{"name": "{{.Grant.Project}}"}},
			{ID: "unused", Source: "unused"},
		},
		Config: map[string]any{"role": "{{.Context.role.id}}", "reason": "{{.Grant.Justification}}"},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	p := &contextProvider{mockProvider: &mockProvider{}}
	logger := logging.NewNullLogger()
	manager := provider.NewManager(providerFactoryFunc(func() provider.Provider { return p }), logger)
	manager.RegisterProvider(config.ProviderConfig{Name: "test"})
	h := NewGrantHandler(manager, m, store.NewMemoryStore(), logger, nil)
	g := &pam.GrantEvent{Project: "project", Location: "global", EntitlementID: "demo", GrantID: "abc", Justification: "{{.Grant.Project}}"}
	if err := h.HandleGrantApproved(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.reads, []string{"team", "role"}) || p.lastConfig["role"] != "project-team-role" || p.lastConfig["reason"] != g.Justification {
		t.Fatalf("reads %v, config %v", p.reads, p.lastConfig)
	}
}

func TestLiveGrantReplacesAuditFields(t *testing.T) {
	for _, tt := range []struct {
		name    string
		live    *pam.GrantEvent
		err     error
		wantErr bool
	}{
		{"empty justification", &pam.GrantEvent{Status: pam.GrantStatusActive, Requester: "person@example.com"}, nil, false},
		{"missing requester", &pam.GrantEvent{Status: pam.GrantStatusActive}, nil, true},
		{"deleted grant", nil, pam.ErrNotFound, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reader := &stubGrantReader{grant: tt.live, err: tt.err}
			h, _ := setupTestHandlerWithReader(t, &mockProvider{}, reader)
			g := &pam.GrantEvent{GrantID: "g", Project: "demo", Location: "global", EntitlementID: "example", Requester: "audit", Approver: "audit", Justification: "audit", RequestedDuration: 1, ExpiresAt: time.Now(), Name: "projects/other/locations/global/entitlements/example/grants/g"}
			err := h.refreshLiveGrant(t.Context(), g)
			if (err != nil) != tt.wantErr {
				t.Fatal(err)
			}
			if reader.gotName != "projects/demo/locations/global/entitlements/example/grants/g" {
				t.Fatal(reader.gotName)
			}
			if err == nil && (g.Requester == "audit" || g.Justification != "" || g.Approver != "" || g.RequestedDuration != 0 || !g.ExpiresAt.IsZero()) {
				t.Fatalf("retained audit fields: %+v", g)
			}
		})
	}
}

func TestConcurrentInstancesShareGrantClaim(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprintf("revoke=%t", terminal), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &blockingProvider{mockProvider: &mockProvider{}, release: make(chan struct{})}
				states := store.NewMemoryStore()
				newInstance := func(status pam.GrantStatus) *GrantHandler {
					h, _ := setupTestHandlerWithReader(t, p.mockProvider, &statusSequence{statuses: []pam.GrantStatus{status}})
					h.store = states
					h.providerManager = provider.NewManager(providerFactoryFunc(func() provider.Provider { return p }), h.logger)
					h.providerManager.RegisterProvider(config.ProviderConfig{Name: "test"})
					return h
				}
				a := newInstance(pam.GrantStatusActive)
				status := pam.GrantStatusActive
				if terminal {
					status = pam.GrantStatusEnded
				}
				b := newInstance(status)
				first := pam.GrantEvent{Project: "demo", Location: "global", GrantID: "grant", EntitlementID: "test:admin"}
				second := first
				done := make(chan error, 1)
				go func() { done <- a.Handle(t.Context(), &first) }()
				synctest.Wait()
				err := b.Handle(t.Context(), &second)
				close(p.release)
				if !errors.Is(err, store.ErrConflict) {
					t.Errorf("second delivery should retry, got %v", err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if err := b.Handle(t.Context(), &second); err != nil {
					t.Fatal(err)
				}
				key, _ := pam.ResourceName(&first)
				saved, err := states.GetGrantState(t.Context(), key)
				if err != nil || saved == nil {
					t.Fatalf("state %v: %v", saved, err)
				}
				if p.creates.Load() != 1 || (terminal && (p.deletes.Load() != 1 || len(saved.Resources) != 0 || saved.Phase != store.Completed)) || (!terminal && (p.deletes.Load() != 0 || len(saved.Resources) != 1)) {
					t.Fatalf("creates=%d deletes=%d state=%+v", p.creates.Load(), p.deletes.Load(), saved)
				}
			})
		})
	}
}

func TestExpiredClaimRecoversCheckpoint(t *testing.T) {
	p := &mockProvider{}
	h, states := setupTestHandler(t, p)
	g := &pam.GrantEvent{Project: "demo", Location: "global", GrantID: "grant", EntitlementID: "test:admin"}
	state := &store.GrantState{GrantID: g.GrantID, Project: g.Project, Location: g.Location, EntitlementID: g.EntitlementID, Phase: provisioning, LeaseUntil: time.Now().Add(-time.Second), Resources: []store.ResourceState{{Provider: "test", ResourceID: "partial"}}}
	if err := states.SaveGrantState(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if err := h.HandleGrantApproved(t.Context(), g); err == nil || !p.deleteCalled || p.createCalled {
		t.Fatalf("expected recovery and retry: %v", err)
	}
	if err := h.HandleGrantApproved(t.Context(), g); err != nil || !p.createCalled {
		t.Fatalf("expected fresh grant: %v", err)
	}
}

type lostCommitResponse struct{ store.Store }

func (s lostCommitResponse) SaveGrantState(ctx context.Context, state *store.GrantState) error {
	if err := s.Store.SaveGrantState(ctx, state); err != nil {
		return err
	}
	if state.Phase == "" {
		return context.DeadlineExceeded
	}
	return nil
}

func TestLostCommitResponseKeepsActiveGrant(t *testing.T) {
	p := &mockProvider{}
	h, states := setupTestHandler(t, p)
	h.store = lostCommitResponse{states}
	g := &pam.GrantEvent{Project: "demo", Location: "global", GrantID: "grant", EntitlementID: "test:admin"}
	if err := h.HandleGrantApproved(t.Context(), g); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := h.HandleGrantApproved(t.Context(), g); err != nil || p.deleteCalled {
		t.Fatalf("active grant rolled back: %v", err)
	}
}

func TestPostCreateRevocationRetainsFailedCleanup(t *testing.T) {
	p := &mockProvider{deleteErr: errors.New("unavailable")}
	h, states := setupTestHandlerWithReader(t, p, &statusSequence{statuses: []pam.GrantStatus{pam.GrantStatusActive, pam.GrantStatusEnded}})
	g := &pam.GrantEvent{Project: "demo", Location: "global", GrantID: "grant", EntitlementID: "test:admin"}
	if err := h.Handle(t.Context(), g); err == nil || !p.createCalled || !p.deleteCalled {
		t.Fatalf("expected cleanup attempt: %v", err)
	}
	key, _ := pam.ResourceName(g)
	saved, err := states.GetGrantState(t.Context(), key)
	if err != nil || saved == nil || !saved.RevokeRequested || len(saved.Resources) != 1 {
		t.Fatalf("missing recovery state: %+v %v", saved, err)
	}
	p.deleteErr = nil
	if err := h.Handle(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	saved, err = states.GetGrantState(t.Context(), key)
	if err != nil || saved == nil || saved.Phase != store.Completed || saved.Requester != "" || len(saved.Resources) != 0 {
		t.Fatalf("missing receipt: %+v %v", saved, err)
	}
}
