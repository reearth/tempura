// Package provider manages Terraform provider lifecycle and execution.
package provider

import (
	"context"
)

// Provider is the interface for interacting with Terraform providers.
type Provider interface {
	Configure(ctx context.Context, config map[string]any) error
	ReadDataSource(ctx context.Context, dataSourceType string, config map[string]any) (*ResourceState, error)
	CreateResource(ctx context.Context, resourceType string, config map[string]any) (*ResourceState, error)
	ReadResource(ctx context.Context, resourceType string, id string) (*ResourceState, error)
	UpdateResource(ctx context.Context, resourceType string, id string, config map[string]any) (*ResourceState, error)
	DeleteResource(ctx context.Context, resourceType string, id string) error
	DeleteResourceWithState(ctx context.Context, resourceType string, id string, priorState map[string]any) error
	// ImportResource imports a resource by ID and returns its current state.
	// This is useful for stateless revocation where we need the full state for deletion.
	ImportResource(ctx context.Context, resourceType string, id string) (*ResourceState, error)
	// ImportAndDeleteResource imports a resource and deletes it in one operation.
	// This preserves the raw state format without intermediate conversions.
	ImportAndDeleteResource(ctx context.Context, resourceType string, id string) error
	Close() error
}

// ResourceState represents the state of a Terraform resource.
type ResourceState struct {
	ID         string
	Type       string
	Attributes map[string]any
}

// ProviderFactory creates Provider instances.
type ProviderFactory interface {
	Create(ctx context.Context, source string, version string) (Provider, error)
}
