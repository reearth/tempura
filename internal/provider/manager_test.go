package provider

import (
	"context"
	"sync"
	"testing"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/logging"
)

type managerTestProvider struct {
	configuredWith map[string]any
}

func (m *managerTestProvider) Configure(ctx context.Context, cfg map[string]any) error {
	m.configuredWith = cfg
	return nil
}

func (m *managerTestProvider) ReadDataSource(ctx context.Context, dataSourceType string, cfg map[string]any) (*ResourceState, error) {
	return &ResourceState{
		ID:         "data-123",
		Type:       dataSourceType,
		Attributes: map[string]any{"id": "data-123"},
	}, nil
}

func (m *managerTestProvider) CreateResource(ctx context.Context, resourceType string, cfg map[string]any) (*ResourceState, error) {
	return &ResourceState{ID: "test-id", Type: resourceType}, nil
}

func (m *managerTestProvider) ReadResource(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	return &ResourceState{ID: id, Type: resourceType}, nil
}

func (m *managerTestProvider) UpdateResource(ctx context.Context, resourceType string, id string, cfg map[string]any) (*ResourceState, error) {
	return &ResourceState{ID: id, Type: resourceType}, nil
}

func (m *managerTestProvider) DeleteResource(ctx context.Context, resourceType string, id string) error {
	return nil
}

func (m *managerTestProvider) DeleteResourceWithState(ctx context.Context, resourceType string, id string, priorState map[string]any) error {
	return nil
}

func (m *managerTestProvider) ImportResource(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	return &ResourceState{ID: id, Type: resourceType}, nil
}

func (m *managerTestProvider) ImportAndDeleteResource(ctx context.Context, resourceType string, id string) error {
	return nil
}

func (m *managerTestProvider) Close() error {
	return nil
}

type managerTestFactory struct {
	mu               sync.Mutex
	createdProviders []*managerTestProvider
}

func (f *managerTestFactory) Create(ctx context.Context, source string, version string) (Provider, error) {
	p := &managerTestProvider{}
	f.mu.Lock()
	f.createdProviders = append(f.createdProviders, p)
	f.mu.Unlock()
	return p, nil
}

func TestManager_GetProvider(t *testing.T) {
	factory := &managerTestFactory{}
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	manager.RegisterProvider(config.ProviderConfig{
		Name:    "mongodb",
		Source:  "mongodb/mongodbatlas",
		Version: "1.0.0",
		Config: map[string]any{
			"public_key": "base-key",
			"api_url":    "https://api.mongodb.com",
		},
	})

	ctx := context.Background()

	// First call - should create provider
	p1, err := manager.GetProvider(ctx, "mongodb")
	if err != nil {
		t.Fatalf("GetProvider() error = %v", err)
	}
	if p1 == nil {
		t.Fatal("expected provider, got nil")
	}
	if len(factory.createdProviders) != 1 {
		t.Errorf("expected 1 provider, got %d", len(factory.createdProviders))
	}

	mp1 := factory.createdProviders[0]
	if mp1.configuredWith["public_key"] != "base-key" {
		t.Errorf("public_key = %v, want base-key", mp1.configuredWith["public_key"])
	}

	// Second call - should return cached provider
	p2, err := manager.GetProvider(ctx, "mongodb")
	if err != nil {
		t.Fatalf("GetProvider() error = %v", err)
	}
	if len(factory.createdProviders) != 1 {
		t.Errorf("expected 1 provider (cached), got %d", len(factory.createdProviders))
	}
	if p1 != p2 {
		t.Error("expected same cached provider")
	}
}

func TestManager_GetProvider_WithAlias(t *testing.T) {
	factory := &managerTestFactory{}
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	// Register default provider (no alias)
	manager.RegisterProvider(config.ProviderConfig{
		Name:    "mongodb",
		Source:  "mongodb/mongodbatlas",
		Version: "1.0.0",
		Config: map[string]any{
			"public_key": "default-key",
			"project_id": "default-project",
		},
	})

	// Register dev alias
	manager.RegisterProvider(config.ProviderConfig{
		Name:    "mongodb",
		Alias:   "dev",
		Source:  "mongodb/mongodbatlas",
		Version: "1.0.0",
		Config: map[string]any{
			"public_key": "dev-key",
			"project_id": "dev-project",
		},
	})

	// Register prod alias
	manager.RegisterProvider(config.ProviderConfig{
		Name:    "mongodb",
		Alias:   "prod",
		Source:  "mongodb/mongodbatlas",
		Version: "1.0.0",
		Config: map[string]any{
			"public_key": "prod-key",
			"project_id": "prod-project",
		},
	})

	ctx := context.Background()

	// Get default provider
	p1, err := manager.GetProvider(ctx, "mongodb")
	if err != nil {
		t.Fatalf("GetProvider(mongodb) error = %v", err)
	}
	if factory.createdProviders[0].configuredWith["project_id"] != "default-project" {
		t.Errorf("default project_id = %v, want default-project", factory.createdProviders[0].configuredWith["project_id"])
	}

	// Get dev alias provider
	p2, err := manager.GetProvider(ctx, "mongodb.dev")
	if err != nil {
		t.Fatalf("GetProvider(mongodb.dev) error = %v", err)
	}
	if p1 == p2 {
		t.Error("aliased provider should be different from default")
	}
	if factory.createdProviders[1].configuredWith["project_id"] != "dev-project" {
		t.Errorf("dev project_id = %v, want dev-project", factory.createdProviders[1].configuredWith["project_id"])
	}

	// Get prod alias provider
	p3, err := manager.GetProvider(ctx, "mongodb.prod")
	if err != nil {
		t.Fatalf("GetProvider(mongodb.prod) error = %v", err)
	}
	if p1 == p3 || p2 == p3 {
		t.Error("each aliased provider should be unique")
	}
	if factory.createdProviders[2].configuredWith["project_id"] != "prod-project" {
		t.Errorf("prod project_id = %v, want prod-project", factory.createdProviders[2].configuredWith["project_id"])
	}

	// Verify 3 different providers were created
	if len(factory.createdProviders) != 3 {
		t.Errorf("expected 3 providers, got %d", len(factory.createdProviders))
	}

	// Verify caching - get dev again
	p4, err := manager.GetProvider(ctx, "mongodb.dev")
	if err != nil {
		t.Fatalf("GetProvider(mongodb.dev) second call error = %v", err)
	}
	if p2 != p4 {
		t.Error("expected same cached provider for mongodb.dev")
	}
	if len(factory.createdProviders) != 3 {
		t.Errorf("expected 3 providers (cached), got %d", len(factory.createdProviders))
	}
}

func TestManager_GetProvider_NotFound(t *testing.T) {
	factory := &managerTestFactory{}
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	ctx := context.Background()

	_, err := manager.GetProvider(ctx, "nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent provider")
	}
}

func TestManager_ResetProvider(t *testing.T) {
	factory := &managerTestFactory{}
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)

	manager.RegisterProvider(config.ProviderConfig{
		Name:    "mongodb",
		Source:  "mongodb/mongodbatlas",
		Version: "1.0.0",
		Config:  map[string]any{"key": "value"},
	})

	ctx := context.Background()

	// Create provider
	p1, _ := manager.GetProvider(ctx, "mongodb")
	if len(factory.createdProviders) != 1 {
		t.Fatalf("expected 1 provider, got %d", len(factory.createdProviders))
	}

	// Reset provider
	manager.ResetProvider("mongodb")

	// Get provider again - should create new one
	p2, _ := manager.GetProvider(ctx, "mongodb")
	if len(factory.createdProviders) != 2 {
		t.Errorf("expected 2 providers after reset, got %d", len(factory.createdProviders))
	}
	if p1 == p2 {
		t.Error("expected new provider after reset")
	}
}

// TestManager_ConcurrentGetAndReset exercises the manager under concurrent
// GetProvider/RPC/ResetProvider access. Run with -race it guards against data races
// and deadlocks in the per-key lazy-init and reset paths.
func TestManager_ConcurrentGetAndReset(t *testing.T) {
	factory := &managerTestFactory{}
	logger := logging.NewNullLogger()
	manager := NewManager(factory, logger)
	manager.RegisterProvider(config.ProviderConfig{
		Name:    "p",
		Source:  "x/p",
		Version: "1.0.0",
	})

	ctx := context.Background()
	var wg sync.WaitGroup

	for range 50 {
		wg.Go(func() {
			p, err := manager.GetProvider(ctx, "p")
			if err == nil && p != nil {
				_, _ = p.CreateResource(ctx, "t", nil)
			}
		})
	}
	for range 10 {
		wg.Go(func() {
			manager.ResetProvider("p")
		})
	}

	wg.Wait()

	if err := manager.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestProviderConfig_Key(t *testing.T) {
	tests := []struct {
		name     string
		config   config.ProviderConfig
		expected string
	}{
		{
			name:     "no alias",
			config:   config.ProviderConfig{Name: "mongodb"},
			expected: "mongodb",
		},
		{
			name:     "with alias",
			config:   config.ProviderConfig{Name: "mongodb", Alias: "dev"},
			expected: "mongodb.dev",
		},
		{
			name:     "different provider with alias",
			config:   config.ProviderConfig{Name: "google", Alias: "prod"},
			expected: "google.prod",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.config.Key(); got != tt.expected {
				t.Errorf("Key() = %v, want %v", got, tt.expected)
			}
		})
	}
}
