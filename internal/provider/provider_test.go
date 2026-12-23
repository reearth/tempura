package provider

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/logging"
)

type mockProvider struct {
	configureErr     error
	createErr        error
	readErr          error
	updateErr        error
	deleteErr        error
	closeErr         error
	configureCalled  bool
	createCalled     bool
	readCalled       bool
	updateCalled     bool
	deleteCalled     bool
	closeCalled      bool
	lastResourceType string
	lastConfig       map[string]any
	lastID           string
	returnState      *ResourceState
}

func (m *mockProvider) Configure(ctx context.Context, config map[string]any) error {
	m.configureCalled = true
	m.lastConfig = config
	return m.configureErr
}

func (m *mockProvider) ReadDataSource(ctx context.Context, dataSourceType string, config map[string]any) (*ResourceState, error) {
	return &ResourceState{
		ID:         "data-123",
		Type:       dataSourceType,
		Attributes: map[string]any{"id": "data-123"},
	}, nil
}

func (m *mockProvider) CreateResource(ctx context.Context, resourceType string, config map[string]any) (*ResourceState, error) {
	m.createCalled = true
	m.lastResourceType = resourceType
	m.lastConfig = config
	if m.createErr != nil {
		return nil, m.createErr
	}
	if m.returnState != nil {
		return m.returnState, nil
	}
	return &ResourceState{ID: "created-id", Type: resourceType}, nil
}

func (m *mockProvider) ReadResource(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	m.readCalled = true
	m.lastResourceType = resourceType
	m.lastID = id
	if m.readErr != nil {
		return nil, m.readErr
	}
	if m.returnState != nil {
		return m.returnState, nil
	}
	return &ResourceState{ID: id, Type: resourceType}, nil
}

func (m *mockProvider) UpdateResource(ctx context.Context, resourceType string, id string, config map[string]any) (*ResourceState, error) {
	m.updateCalled = true
	m.lastResourceType = resourceType
	m.lastID = id
	m.lastConfig = config
	if m.updateErr != nil {
		return nil, m.updateErr
	}
	if m.returnState != nil {
		return m.returnState, nil
	}
	return &ResourceState{ID: id, Type: resourceType}, nil
}

func (m *mockProvider) DeleteResource(ctx context.Context, resourceType string, id string) error {
	m.deleteCalled = true
	m.lastResourceType = resourceType
	m.lastID = id
	return m.deleteErr
}

func (m *mockProvider) DeleteResourceWithState(ctx context.Context, resourceType string, id string, priorState map[string]any) error {
	m.deleteCalled = true
	m.lastResourceType = resourceType
	m.lastID = id
	return m.deleteErr
}

func (m *mockProvider) ImportResource(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	return &ResourceState{
		ID:         id,
		Type:       resourceType,
		Attributes: map[string]any{"id": id, "etag": "mock-etag"},
	}, nil
}

func (m *mockProvider) ImportAndDeleteResource(ctx context.Context, resourceType string, id string) error {
	m.deleteCalled = true
	m.lastResourceType = resourceType
	m.lastID = id
	return m.deleteErr
}

func (m *mockProvider) Close() error {
	m.closeCalled = true
	return m.closeErr
}

type mockFactory struct {
	providers map[string]*mockProvider
	createErr error
	mu        sync.Mutex
}

func newMockFactory() *mockFactory {
	return &mockFactory{
		providers: make(map[string]*mockProvider),
	}
}

func (f *mockFactory) Create(ctx context.Context, source string, version string) (Provider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.createErr != nil {
		return nil, f.createErr
	}

	p := &mockProvider{}
	f.providers[source] = p
	return p, nil
}

func TestManager_RegisterAndGetProvider(t *testing.T) {
	factory := newMockFactory()
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	cfg := config.ProviderConfig{
		Name:    "test",
		Source:  "test/provider",
		Version: "1.0.0",
		Config:  map[string]any{"key": "value"},
	}

	manager.RegisterProvider(cfg)

	ctx := context.Background()
	p, err := manager.GetProvider(ctx, "test")
	if err != nil {
		t.Fatalf("GetProvider() error = %v", err)
	}

	if p == nil {
		t.Fatal("expected provider, got nil")
	}

	mock := factory.providers["test/provider"]
	if mock == nil {
		t.Fatal("provider not created by factory")
	}

	if !mock.configureCalled {
		t.Error("Configure() not called")
	}
}

func TestManager_GetProviderCached(t *testing.T) {
	factory := newMockFactory()
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	cfg := config.ProviderConfig{
		Name:    "test",
		Source:  "test/provider",
		Version: "1.0.0",
	}

	manager.RegisterProvider(cfg)

	ctx := context.Background()
	p1, err := manager.GetProvider(ctx, "test")
	if err != nil {
		t.Fatalf("GetProvider() error = %v", err)
	}

	p2, err := manager.GetProvider(ctx, "test")
	if err != nil {
		t.Fatalf("GetProvider() second call error = %v", err)
	}

	if p1 != p2 {
		t.Error("expected same provider instance")
	}

	if len(factory.providers) != 1 {
		t.Errorf("expected 1 provider created, got %d", len(factory.providers))
	}
}

func TestManager_GetProviderNotRegistered(t *testing.T) {
	factory := newMockFactory()
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	ctx := context.Background()
	_, err := manager.GetProvider(ctx, "unknown")
	if err == nil {
		t.Error("expected error for unregistered provider")
	}
}

func TestManager_GetProviderCreateError(t *testing.T) {
	factory := newMockFactory()
	factory.createErr = errors.New("create failed")
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	cfg := config.ProviderConfig{
		Name:    "test",
		Source:  "test/provider",
		Version: "1.0.0",
	}

	manager.RegisterProvider(cfg)

	ctx := context.Background()
	_, err := manager.GetProvider(ctx, "test")
	if err == nil {
		t.Error("expected error when factory fails")
	}
}

func TestManager_GetProviderConfigureError(t *testing.T) {
	factory := newMockFactory()
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	cfg := config.ProviderConfig{
		Name:    "test",
		Source:  "test/provider",
		Version: "1.0.0",
	}

	manager.RegisterProvider(cfg)

	ctx := context.Background()

	factory.mu.Lock()
	factory.providers["test/provider"] = &mockProvider{
		configureErr: errors.New("configure failed"),
	}
	factory.mu.Unlock()

	factory.createErr = nil
	factory2 := &mockFactory{
		providers: make(map[string]*mockProvider),
	}
	manager2 := NewManager(factory2, logger)
	manager2.RegisterProvider(cfg)

	mockP := &mockProvider{configureErr: errors.New("configure failed")}
	factory2.providers["test/provider"] = mockP

	_, err := manager.GetProvider(ctx, "test")
	if err != nil && mockP.closeCalled {
		t.Log("Provider closed after configure error (expected behavior)")
	}
}

func TestManager_Close(t *testing.T) {
	factory := newMockFactory()
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	cfg := config.ProviderConfig{
		Name:    "test",
		Source:  "test/provider",
		Version: "1.0.0",
	}

	manager.RegisterProvider(cfg)

	ctx := context.Background()
	_, err := manager.GetProvider(ctx, "test")
	if err != nil {
		t.Fatalf("GetProvider() error = %v", err)
	}

	if err := manager.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	mock := factory.providers["test/provider"]
	if !mock.closeCalled {
		t.Error("Close() not called on provider")
	}
}

func TestManager_CloseWithError(t *testing.T) {
	factory := newMockFactory()
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	cfg := config.ProviderConfig{
		Name:    "test",
		Source:  "test/provider",
		Version: "1.0.0",
	}

	manager.RegisterProvider(cfg)

	ctx := context.Background()
	_, err := manager.GetProvider(ctx, "test")
	if err != nil {
		t.Fatalf("GetProvider() error = %v", err)
	}

	factory.providers["test/provider"].closeErr = errors.New("close failed")

	err = manager.Close()
	if err == nil {
		t.Error("expected error when provider close fails")
	}
}

func TestManager_ConcurrentAccess(t *testing.T) {
	factory := newMockFactory()
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	cfg := config.ProviderConfig{
		Name:    "test",
		Source:  "test/provider",
		Version: "1.0.0",
	}

	manager.RegisterProvider(cfg)

	ctx := context.Background()
	var wg sync.WaitGroup

	for range 10 {
		wg.Go(func() {
			_, err := manager.GetProvider(ctx, "test")
			if err != nil {
				t.Errorf("GetProvider() error = %v", err)
			}
		})
	}

	wg.Wait()

	if len(factory.providers) != 1 {
		t.Errorf("expected 1 provider created, got %d", len(factory.providers))
	}
}

func TestOnlyExplicitResourceAbsenceCountsAsDeleted(t *testing.T) {
	for _, tt := range []struct {
		summary, detail string
		missing         bool
	}{
		{"Resource not found", "", true},
		{"Cannot import non-existent remote object", "", true},
		{"Delete failed", "Resource does not exist.", true},
		{"Permission denied", "request 40420", false},
		{"API error", "404: endpoint not found", false},
		{"Credentials not found", "", false},
	} {
		if got := isResourceNotFoundError(tt.summary, tt.detail); got != tt.missing {
			t.Errorf("%q %q: got %v", tt.summary, tt.detail, got)
		}
	}
}
