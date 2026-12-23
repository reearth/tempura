package provider

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"golang.org/x/sync/singleflight"

	"github.com/reearth/tempura/internal/config"
)

// Manager manages multiple Terraform providers.
type Manager struct {
	factory   ProviderFactory
	providers map[string]Provider
	configs   map[string]config.ProviderConfig
	mu        sync.RWMutex
	// sf collapses concurrent same-key inits so the manager lock is never held across
	// the slow Create/Configure.
	sf     singleflight.Group
	logger *slog.Logger
}

func NewManager(factory ProviderFactory, logger *slog.Logger) *Manager {
	return &Manager{
		factory:   factory,
		providers: make(map[string]Provider),
		configs:   make(map[string]config.ProviderConfig),
		logger:    logger,
	}
}

// RegisterProvider registers a provider configuration.
// The provider is keyed by its Key() which is "name" or "name.alias".
func (m *Manager) RegisterProvider(cfg config.ProviderConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configs[cfg.Key()] = cfg
}

// GetProvider returns a configured provider instance, initializing it lazily if needed.
// The key format is "name" or "name.alias" (e.g., "google", "google.dev").
func (m *Manager) GetProvider(ctx context.Context, key string) (Provider, error) {
	m.mu.RLock()
	p, ok := m.providers[key]
	m.mu.RUnlock()
	if ok {
		return p, nil
	}

	v, err, _ := m.sf.Do(key, func() (any, error) {
		m.mu.RLock()
		p, ok := m.providers[key]
		cfg, cfgOK := m.configs[key]
		m.mu.RUnlock()
		if ok {
			return p, nil
		}
		if !cfgOK {
			return nil, fmt.Errorf("provider %q not registered", key)
		}

		p, err := m.initProvider(ctx, key, cfg)
		if err != nil {
			return nil, err
		}

		m.mu.Lock()
		m.providers[key] = p
		m.mu.Unlock()
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(Provider), nil
}

// ResetProvider closes and removes a provider, forcing reinitialization on next use.
// Close runs outside the lock and drains in-flight RPCs via the provider's own guard.
func (m *Manager) ResetProvider(key string) {
	m.mu.Lock()
	p, ok := m.providers[key]
	if ok {
		delete(m.providers, key)
	}
	m.mu.Unlock()

	if ok && p != nil {
		p.Close()
		m.logger.Info("reset provider", "key", key)
	}
}

func (m *Manager) initProvider(ctx context.Context, key string, cfg config.ProviderConfig) (Provider, error) {
	m.logger.Info("initializing provider",
		"key", key,
		"name", cfg.Name,
		"alias", cfg.Alias,
		"source", cfg.Source,
	)

	p, err := m.factory.Create(ctx, cfg.Source, cfg.Version)
	if err != nil {
		return nil, fmt.Errorf("failed to create provider %q: %w", key, err)
	}

	if err := p.Configure(ctx, cfg.Config); err != nil {
		p.Close()
		return nil, fmt.Errorf("failed to configure provider %q: %w", key, err)
	}

	m.logger.Info("initialized provider", "key", key)
	return p, nil
}

func (m *Manager) Close() error {
	m.mu.Lock()
	providers := m.providers
	m.providers = make(map[string]Provider)
	m.mu.Unlock()

	var errs []error
	for key, p := range providers {
		if err := p.Close(); err != nil {
			errs = append(errs, fmt.Errorf("failed to close provider %q: %w", key, err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("errors closing providers: %v", errs)
	}
	return nil
}
