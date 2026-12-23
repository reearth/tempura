package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-plugin"
	"github.com/reearth/tempura/internal/gen/tfplugin5"
	"github.com/reearth/tempura/internal/gen/tfplugin6"
	"github.com/reearth/tempura/internal/logging"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/msgpack"
	"google.golang.org/grpc"
)

const (
	tfPluginMagicCookieKey   = "TF_PLUGIN_MAGIC_COOKIE"
	tfPluginMagicCookieValue = "d602bf8f470bc67ca7faa0386276bbdd4330efaf76d1a219cb4d6991ca9872b2"
)

type GRPCProviderFactory struct {
	PluginDir string
	Logger    *slog.Logger
}

func NewGRPCProviderFactory(pluginDir string, logger *slog.Logger) *GRPCProviderFactory {
	return &GRPCProviderFactory{
		PluginDir: pluginDir,
		Logger:    logger,
	}
}

func (f *GRPCProviderFactory) Create(ctx context.Context, source string, version string) (Provider, error) {
	pluginPath, err := f.findPlugin(source, version)
	if err != nil {
		return nil, fmt.Errorf("failed to find plugin: %w", err)
	}

	return NewGRPCProvider(ctx, pluginPath, f.Logger)
}

func (f *GRPCProviderFactory) findPlugin(source string, version string) (string, error) {
	path := filepath.Join(f.PluginDir, pluginBinaryName(source, version))
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("locate provider %s %s: %w", source, version, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("provider %s %s is not a regular file", source, version)
	}
	return path, nil
}

// TerraformProviderPlugin5 implements go-plugin for protocol version 5
type TerraformProviderPlugin5 struct {
	plugin.NetRPCUnsupportedPlugin
}

func (p *TerraformProviderPlugin5) GRPCClient(ctx context.Context, broker *plugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return tfplugin5.NewProviderClient(c), nil
}

func (p *TerraformProviderPlugin5) GRPCServer(broker *plugin.GRPCBroker, s *grpc.Server) error {
	return fmt.Errorf("server not implemented")
}

// TerraformProviderPlugin6 implements go-plugin for protocol version 6
type TerraformProviderPlugin6 struct {
	plugin.NetRPCUnsupportedPlugin
}

func (p *TerraformProviderPlugin6) GRPCClient(ctx context.Context, broker *plugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return tfplugin6.NewProviderClient(c), nil
}

func (p *TerraformProviderPlugin6) GRPCServer(broker *plugin.GRPCBroker, s *grpc.Server) error {
	return fmt.Errorf("server not implemented")
}

type GRPCProvider struct {
	// mu guards the subprocess against teardown during an in-flight RPC: RPCs take
	// RLock, Close takes the write lock.
	mu     sync.RWMutex
	closed bool

	client              *plugin.Client
	protocolVersion     int
	grpcClient5         tfplugin5.ProviderClient
	grpcClient6         tfplugin6.ProviderClient
	providerSchema5     *tfplugin5.Schema
	providerSchema6     *tfplugin6.Schema
	resourceMetaJson5   map[string]*tfplugin5.Schema
	resourceMetaJson6   map[string]*tfplugin6.Schema
	dataSourceMetaJson5 map[string]*tfplugin5.Schema
	dataSourceMetaJson6 map[string]*tfplugin6.Schema
	logger              *slog.Logger
}

func NewGRPCProvider(ctx context.Context, pluginPath string, logger *slog.Logger) (*GRPCProvider, error) {
	hclogLogger := logging.NewHclogAdapter(logger)

	// Bound the schema fetch so a stuck subprocess can't hang the request indefinitely.
	schemaCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	client := plugin.NewClient(&plugin.ClientConfig{
		MagicCookieKey:   tfPluginMagicCookieKey,
		MagicCookieValue: tfPluginMagicCookieValue,
		VersionedPlugins: map[int]plugin.PluginSet{
			5: {"provider": &TerraformProviderPlugin5{}},
			6: {"provider": &TerraformProviderPlugin6{}},
		},
		Cmd:              exec.Command(pluginPath),
		AllowedProtocols: []plugin.Protocol{plugin.ProtocolGRPC},
		Logger:           hclogLogger,
		Managed:          true,
	})

	rpcClient, err := client.Client()
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("failed to connect to plugin: %w", err)
	}

	raw, err := rpcClient.Dispense("provider")
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("failed to dispense provider: %w", err)
	}

	negotiatedVersion := client.NegotiatedVersion()
	logger.Info("negotiated protocol version", "version", negotiatedVersion)

	p := &GRPCProvider{
		client:              client,
		protocolVersion:     negotiatedVersion,
		resourceMetaJson5:   make(map[string]*tfplugin5.Schema),
		resourceMetaJson6:   make(map[string]*tfplugin6.Schema),
		dataSourceMetaJson5: make(map[string]*tfplugin5.Schema),
		dataSourceMetaJson6: make(map[string]*tfplugin6.Schema),
		logger:              logger,
	}

	switch negotiatedVersion {
	case 5:
		grpcClient5, ok := raw.(tfplugin5.ProviderClient)
		if !ok {
			client.Kill()
			return nil, fmt.Errorf("unexpected provider type for v5: %T", raw)
		}
		p.grpcClient5 = grpcClient5

		schema, err := grpcClient5.GetSchema(schemaCtx, &tfplugin5.GetProviderSchema_Request{})
		if err != nil {
			client.Kill()
			return nil, fmt.Errorf("failed to get provider schema: %w", err)
		}
		p.providerSchema5 = schema.Provider
		maps.Copy(p.resourceMetaJson5, schema.ResourceSchemas)
		maps.Copy(p.dataSourceMetaJson5, schema.DataSourceSchemas)

	case 6:
		grpcClient6, ok := raw.(tfplugin6.ProviderClient)
		if !ok {
			client.Kill()
			return nil, fmt.Errorf("unexpected provider type for v6: %T", raw)
		}
		p.grpcClient6 = grpcClient6

		schema, err := grpcClient6.GetProviderSchema(schemaCtx, &tfplugin6.GetProviderSchema_Request{})
		if err != nil {
			client.Kill()
			return nil, fmt.Errorf("failed to get provider schema: %w", err)
		}
		p.providerSchema6 = schema.Provider
		maps.Copy(p.resourceMetaJson6, schema.ResourceSchemas)
		maps.Copy(p.dataSourceMetaJson6, schema.DataSourceSchemas)

	default:
		client.Kill()
		return nil, fmt.Errorf("unsupported protocol version: %d", negotiatedVersion)
	}

	return p, nil
}

func (p *GRPCProvider) Configure(ctx context.Context, config map[string]any) error {
	release, err := p.acquire()
	if err != nil {
		return err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.configureV5(ctx, config)
	case 6:
		return p.configureV6(ctx, config)
	default:
		return fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) configureV5(ctx context.Context, config map[string]any) error {
	// Log field names only: values contain expanded secrets.
	p.logger.Debug("configuring provider v5", "config_fields", mapKeys(config))

	configDynamic, err := p.mapToDynamicValueWithSchemaV5(config, p.providerSchema5)
	if err != nil {
		return fmt.Errorf("failed to convert config: %w", err)
	}

	prepareResp, err := p.grpcClient5.PrepareProviderConfig(ctx, &tfplugin5.PrepareProviderConfig_Request{
		Config: configDynamic,
	})
	if err != nil {
		return fmt.Errorf("failed to prepare provider config: %w", err)
	}

	if diags := prepareResp.Diagnostics; len(diags) > 0 {
		p.logDiagnostics5("prepare provider config", diags)
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return fmt.Errorf("provider config preparation error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	preparedConfig := prepareResp.PreparedConfig
	if preparedConfig == nil {
		preparedConfig = configDynamic
	}

	p.logger.Debug("sending configure request", "config_bytes", len(preparedConfig.Json))

	resp, err := p.grpcClient5.Configure(ctx, &tfplugin5.Configure_Request{
		TerraformVersion: "1.0.0",
		Config:           preparedConfig,
	})
	if err != nil {
		return fmt.Errorf("failed to configure provider: %w", err)
	}

	p.logger.Debug("configure response received", "diagnostics_count", len(resp.Diagnostics))

	if diags := resp.Diagnostics; len(diags) > 0 {
		p.logDiagnostics5("configure provider", diags)
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return fmt.Errorf("provider configuration error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return nil
}

func (p *GRPCProvider) configureV6(ctx context.Context, config map[string]any) error {
	// Log field names only: values contain expanded secrets.
	p.logger.Debug("configuring provider v6", "config_fields", mapKeys(config))

	configDynamic, err := p.mapToDynamicValueWithSchemaV6(config, p.providerSchema6)
	if err != nil {
		return fmt.Errorf("failed to convert config: %w", err)
	}

	validateResp, err := p.grpcClient6.ValidateProviderConfig(ctx, &tfplugin6.ValidateProviderConfig_Request{
		Config: configDynamic,
	})
	if err != nil {
		return fmt.Errorf("failed to validate provider config: %w", err)
	}

	if diags := validateResp.Diagnostics; len(diags) > 0 {
		p.logDiagnostics6("validate provider config", diags)
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return fmt.Errorf("provider config validation error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	p.logger.Debug("sending configure request", "config_bytes", len(configDynamic.Json))

	resp, err := p.grpcClient6.ConfigureProvider(ctx, &tfplugin6.ConfigureProvider_Request{
		TerraformVersion: "1.0.0",
		Config:           configDynamic,
	})
	if err != nil {
		return fmt.Errorf("failed to configure provider: %w", err)
	}

	p.logger.Debug("configure response received", "diagnostics_count", len(resp.Diagnostics))

	if diags := resp.Diagnostics; len(diags) > 0 {
		p.logDiagnostics6("configure provider", diags)
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return fmt.Errorf("provider configuration error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return nil
}

func (p *GRPCProvider) ReadDataSource(ctx context.Context, dataSourceType string, config map[string]any) (*ResourceState, error) {
	release, err := p.acquire()
	if err != nil {
		return nil, err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.readDataSourceV5(ctx, dataSourceType, config)
	case 6:
		return p.readDataSourceV6(ctx, dataSourceType, config)
	default:
		return nil, fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) readDataSourceV5(ctx context.Context, dataSourceType string, config map[string]any) (*ResourceState, error) {
	schema, ok := p.dataSourceMetaJson5[dataSourceType]
	if !ok {
		return nil, fmt.Errorf("unknown data source type: %s", dataSourceType)
	}

	configDynamic, err := p.mapToDynamicValueWithSchemaV5(config, schema)
	if err != nil {
		return nil, fmt.Errorf("failed to convert config: %w", err)
	}

	resp, err := p.grpcClient5.ReadDataSource(ctx, &tfplugin5.ReadDataSource_Request{
		TypeName: dataSourceType,
		Config:   configDynamic,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read data source: %w", err)
	}

	if diags := resp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return nil, fmt.Errorf("read data source error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return dynamicValueToStateV5(dataSourceType, resp.State, schema)
}

func (p *GRPCProvider) readDataSourceV6(ctx context.Context, dataSourceType string, config map[string]any) (*ResourceState, error) {
	schema, ok := p.dataSourceMetaJson6[dataSourceType]
	if !ok {
		return nil, fmt.Errorf("unknown data source type: %s", dataSourceType)
	}

	configDynamic, err := p.mapToDynamicValueWithSchemaV6(config, schema)
	if err != nil {
		return nil, fmt.Errorf("failed to convert config: %w", err)
	}

	resp, err := p.grpcClient6.ReadDataSource(ctx, &tfplugin6.ReadDataSource_Request{
		TypeName: dataSourceType,
		Config:   configDynamic,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read data source: %w", err)
	}

	if diags := resp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return nil, fmt.Errorf("read data source error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return dynamicValueToStateV6(dataSourceType, resp.State, schema)
}

func (p *GRPCProvider) CreateResource(ctx context.Context, resourceType string, config map[string]any) (*ResourceState, error) {
	release, err := p.acquire()
	if err != nil {
		return nil, err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.createResourceV5(ctx, resourceType, config)
	case 6:
		return p.createResourceV6(ctx, resourceType, config)
	default:
		return nil, fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) createResourceV5(ctx context.Context, resourceType string, config map[string]any) (*ResourceState, error) {
	schema, ok := p.resourceMetaJson5[resourceType]
	if !ok {
		return nil, fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Debug("creating resource",
		"resource_type", resourceType,
		"config_fields", mapKeys(config),
	)
	p.logSchemaV5(resourceType, schema)

	configDynamic, err := p.mapToDynamicValueWithSchemaV5(config, schema)
	if err != nil {
		return nil, fmt.Errorf("failed to convert config: %w", err)
	}

	nullDynamic, err := p.nullDynamicValueWithSchemaV5(schema)
	if err != nil {
		return nil, fmt.Errorf("failed to create null state: %w", err)
	}

	planResp, err := p.grpcClient5.PlanResourceChange(ctx, &tfplugin5.PlanResourceChange_Request{
		TypeName:         resourceType,
		PriorState:       nullDynamic,
		ProposedNewState: configDynamic,
		Config:           configDynamic,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to plan resource: %w", err)
	}

	if diags := planResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return nil, fmt.Errorf("plan error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	applyResp, err := p.grpcClient5.ApplyResourceChange(ctx, &tfplugin5.ApplyResourceChange_Request{
		TypeName:       resourceType,
		PriorState:     nullDynamic,
		PlannedState:   planResp.PlannedState,
		Config:         configDynamic,
		PlannedPrivate: planResp.PlannedPrivate,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to apply resource: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return nil, fmt.Errorf("apply error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	state, err := dynamicValueToStateV5(resourceType, applyResp.NewState, schema)
	if err != nil {
		p.logger.Warn("failed to decode apply response, will try to get ID and read state",
			"error", err,
			"resource_type", resourceType,
		)

		// Try to extract ID from JSON response
		var resourceID string
		if applyResp.NewState != nil && len(applyResp.NewState.Json) > 0 {
			var attrs map[string]any
			if jsonErr := json.Unmarshal(applyResp.NewState.Json, &attrs); jsonErr == nil {
				if idVal, ok := attrs["id"]; ok {
					if idStr, ok := idVal.(string); ok {
						resourceID = idStr
					}
				}
			}
		}

		// If no ID from response, try to construct from config
		if resourceID == "" {
			// For cloudflare_account_member, ID is typically "account_id/email"
			if accountID, ok := config["account_id"].(string); ok {
				if email, ok := config["email"].(string); ok {
					resourceID = fmt.Sprintf("%s/%s", accountID, email)
					p.logger.Debug("constructed resource ID from config", "id", resourceID)
				}
			}
		}

		if resourceID != "" {
			p.logger.Debug("reading resource after create to get full state", "id", resourceID)
			// Create a state with ID and required attributes from config
			currentState := map[string]any{"id": resourceID}
			// Add account_id if present in config
			if accountID, ok := config["account_id"].(string); ok {
				currentState["account_id"] = accountID
			}
			readState, readErr := p.readResourceWithStateV5(ctx, resourceType, resourceID, currentState)
			if readErr != nil {
				p.logger.Warn("failed to read resource after create, returning minimal state", "error", readErr)
				// Return a minimal state with what we know
				return &ResourceState{
					ID:         resourceID,
					Type:       resourceType,
					Attributes: currentState,
				}, nil
			}
			if readState == nil {
				p.logger.Warn("read returned nil state, returning minimal state")
				return &ResourceState{
					ID:         resourceID,
					Type:       resourceType,
					Attributes: currentState,
				}, nil
			}
			return readState, nil
		}

		return nil, fmt.Errorf("failed to decode apply response and cannot determine resource ID: %w", err)
	}

	return state, nil
}

func (p *GRPCProvider) createResourceV6(ctx context.Context, resourceType string, config map[string]any) (*ResourceState, error) {
	schema, ok := p.resourceMetaJson6[resourceType]
	if !ok {
		return nil, fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Debug("creating resource",
		"resource_type", resourceType,
		"config_fields", mapKeys(config),
	)
	p.logSchemaV6(resourceType, schema)

	configDynamic, err := p.mapToDynamicValueWithSchemaV6(config, schema)
	if err != nil {
		return nil, fmt.Errorf("failed to convert config: %w", err)
	}

	nullDynamic, err := p.nullDynamicValueWithSchemaV6(schema)
	if err != nil {
		return nil, fmt.Errorf("failed to create null state: %w", err)
	}

	planResp, err := p.grpcClient6.PlanResourceChange(ctx, &tfplugin6.PlanResourceChange_Request{
		TypeName:         resourceType,
		PriorState:       nullDynamic,
		ProposedNewState: configDynamic,
		Config:           configDynamic,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to plan resource: %w", err)
	}

	if diags := planResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return nil, fmt.Errorf("plan error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	applyResp, err := p.grpcClient6.ApplyResourceChange(ctx, &tfplugin6.ApplyResourceChange_Request{
		TypeName:       resourceType,
		PriorState:     nullDynamic,
		PlannedState:   planResp.PlannedState,
		Config:         configDynamic,
		PlannedPrivate: planResp.PlannedPrivate,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to apply resource: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return nil, fmt.Errorf("apply error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	state, err := dynamicValueToStateV6(resourceType, applyResp.NewState, schema)
	if err != nil {
		p.logger.Warn("failed to decode apply response, will try to get ID and read state",
			"error", err,
			"resource_type", resourceType,
		)

		// Try to extract ID from JSON response
		var resourceID string
		if applyResp.NewState != nil && len(applyResp.NewState.Json) > 0 {
			var attrs map[string]any
			if jsonErr := json.Unmarshal(applyResp.NewState.Json, &attrs); jsonErr == nil {
				if idVal, ok := attrs["id"]; ok {
					if idStr, ok := idVal.(string); ok {
						resourceID = idStr
					}
				}
			}
		}

		// If no ID from response, try to construct from config
		if resourceID == "" {
			// For cloudflare_account_member, ID is typically "account_id/email"
			if accountID, ok := config["account_id"].(string); ok {
				if email, ok := config["email"].(string); ok {
					resourceID = fmt.Sprintf("%s/%s", accountID, email)
					p.logger.Debug("constructed resource ID from config", "id", resourceID)
				}
			}
		}

		if resourceID != "" {
			p.logger.Debug("reading resource after create to get full state", "id", resourceID)
			// Create a state with ID and required attributes from config
			currentState := map[string]any{"id": resourceID}
			// Add account_id if present in config
			if accountID, ok := config["account_id"].(string); ok {
				currentState["account_id"] = accountID
			}
			readState, readErr := p.readResourceWithStateV6(ctx, resourceType, resourceID, currentState)
			if readErr != nil {
				p.logger.Warn("failed to read resource after create, returning minimal state", "error", readErr)
				// Return a minimal state with what we know
				return &ResourceState{
					ID:         resourceID,
					Type:       resourceType,
					Attributes: currentState,
				}, nil
			}
			if readState == nil {
				p.logger.Warn("read returned nil state, returning minimal state")
				return &ResourceState{
					ID:         resourceID,
					Type:       resourceType,
					Attributes: currentState,
				}, nil
			}
			return readState, nil
		}

		return nil, fmt.Errorf("failed to decode apply response and cannot determine resource ID: %w", err)
	}

	return state, nil
}

func (p *GRPCProvider) ReadResource(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	release, err := p.acquire()
	if err != nil {
		return nil, err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.readResourceV5(ctx, resourceType, id)
	case 6:
		return p.readResourceV6(ctx, resourceType, id)
	default:
		return nil, fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) readResourceV5(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	currentState := map[string]any{"id": id}
	return p.readResourceWithStateV5(ctx, resourceType, id, currentState)
}

func (p *GRPCProvider) readResourceWithStateV5(ctx context.Context, resourceType string, id string, currentState map[string]any) (*ResourceState, error) {
	schema, ok := p.resourceMetaJson5[resourceType]
	if !ok {
		return nil, fmt.Errorf("unknown resource type: %s", resourceType)
	}

	stateDynamic, err := mapToDynamicValueV5(currentState)
	if err != nil {
		return nil, fmt.Errorf("failed to convert state: %w", err)
	}

	resp, err := p.grpcClient5.ReadResource(ctx, &tfplugin5.ReadResource_Request{
		TypeName:     resourceType,
		CurrentState: stateDynamic,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read resource: %w", err)
	}

	if diags := resp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return nil, fmt.Errorf("read error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return dynamicValueToStateV5(resourceType, resp.NewState, schema)
}

func (p *GRPCProvider) readResourceV6(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	currentState := map[string]any{"id": id}
	return p.readResourceWithStateV6(ctx, resourceType, id, currentState)
}

func (p *GRPCProvider) readResourceWithStateV6(ctx context.Context, resourceType string, id string, currentState map[string]any) (*ResourceState, error) {
	schema, ok := p.resourceMetaJson6[resourceType]
	if !ok {
		return nil, fmt.Errorf("unknown resource type: %s", resourceType)
	}

	stateDynamic, err := mapToDynamicValueV6(currentState)
	if err != nil {
		return nil, fmt.Errorf("failed to convert state: %w", err)
	}

	resp, err := p.grpcClient6.ReadResource(ctx, &tfplugin6.ReadResource_Request{
		TypeName:     resourceType,
		CurrentState: stateDynamic,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read resource: %w", err)
	}

	if diags := resp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return nil, fmt.Errorf("read error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return dynamicValueToStateV6(resourceType, resp.NewState, schema)
}

func (p *GRPCProvider) UpdateResource(ctx context.Context, resourceType string, id string, config map[string]any) (*ResourceState, error) {
	release, err := p.acquire()
	if err != nil {
		return nil, err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.updateResourceV5(ctx, resourceType, id, config)
	case 6:
		return p.updateResourceV6(ctx, resourceType, id, config)
	default:
		return nil, fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) updateResourceV5(ctx context.Context, resourceType string, id string, config map[string]any) (*ResourceState, error) {
	schema, ok := p.resourceMetaJson5[resourceType]
	if !ok {
		return nil, fmt.Errorf("unknown resource type: %s", resourceType)
	}

	currentState, err := p.readResourceV5(ctx, resourceType, id)
	if err != nil {
		return nil, fmt.Errorf("failed to read current state: %w", err)
	}

	newConfig := make(map[string]any)
	maps.Copy(newConfig, currentState.Attributes)
	maps.Copy(newConfig, config)

	priorStateDynamic, err := mapToDynamicValueV5(currentState.Attributes)
	if err != nil {
		return nil, fmt.Errorf("failed to convert prior state: %w", err)
	}

	newConfigDynamic, err := mapToDynamicValueV5(newConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to convert new config: %w", err)
	}

	planResp, err := p.grpcClient5.PlanResourceChange(ctx, &tfplugin5.PlanResourceChange_Request{
		TypeName:         resourceType,
		PriorState:       priorStateDynamic,
		ProposedNewState: newConfigDynamic,
		Config:           newConfigDynamic,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to plan update: %w", err)
	}

	if diags := planResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return nil, fmt.Errorf("plan error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	applyResp, err := p.grpcClient5.ApplyResourceChange(ctx, &tfplugin5.ApplyResourceChange_Request{
		TypeName:       resourceType,
		PriorState:     priorStateDynamic,
		PlannedState:   planResp.PlannedState,
		Config:         newConfigDynamic,
		PlannedPrivate: planResp.PlannedPrivate,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to apply update: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return nil, fmt.Errorf("apply error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return dynamicValueToStateV5(resourceType, applyResp.NewState, schema)
}

func (p *GRPCProvider) updateResourceV6(ctx context.Context, resourceType string, id string, config map[string]any) (*ResourceState, error) {
	schema, ok := p.resourceMetaJson6[resourceType]
	if !ok {
		return nil, fmt.Errorf("unknown resource type: %s", resourceType)
	}

	currentState, err := p.readResourceV6(ctx, resourceType, id)
	if err != nil {
		return nil, fmt.Errorf("failed to read current state: %w", err)
	}

	newConfig := make(map[string]any)
	maps.Copy(newConfig, currentState.Attributes)
	maps.Copy(newConfig, config)

	priorStateDynamic, err := mapToDynamicValueV6(currentState.Attributes)
	if err != nil {
		return nil, fmt.Errorf("failed to convert prior state: %w", err)
	}

	newConfigDynamic, err := mapToDynamicValueV6(newConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to convert new config: %w", err)
	}

	planResp, err := p.grpcClient6.PlanResourceChange(ctx, &tfplugin6.PlanResourceChange_Request{
		TypeName:         resourceType,
		PriorState:       priorStateDynamic,
		ProposedNewState: newConfigDynamic,
		Config:           newConfigDynamic,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to plan update: %w", err)
	}

	if diags := planResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return nil, fmt.Errorf("plan error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	applyResp, err := p.grpcClient6.ApplyResourceChange(ctx, &tfplugin6.ApplyResourceChange_Request{
		TypeName:       resourceType,
		PriorState:     priorStateDynamic,
		PlannedState:   planResp.PlannedState,
		Config:         newConfigDynamic,
		PlannedPrivate: planResp.PlannedPrivate,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to apply update: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return nil, fmt.Errorf("apply error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return dynamicValueToStateV6(resourceType, applyResp.NewState, schema)
}

func (p *GRPCProvider) DeleteResource(ctx context.Context, resourceType string, id string) error {
	release, err := p.acquire()
	if err != nil {
		return err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.deleteResourceV5(ctx, resourceType, id)
	case 6:
		return p.deleteResourceV6(ctx, resourceType, id)
	default:
		return fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) DeleteResourceWithState(ctx context.Context, resourceType string, id string, priorState map[string]any) error {
	release, err := p.acquire()
	if err != nil {
		return err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.deleteResourceWithStateV5(ctx, resourceType, id, priorState)
	case 6:
		return p.deleteResourceWithStateV6(ctx, resourceType, id, priorState)
	default:
		return fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) deleteResourceV5(ctx context.Context, resourceType string, id string) error {
	_, ok := p.resourceMetaJson5[resourceType]
	if !ok {
		return fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Info("deleting resource with minimal state (no prior state available)",
		"resource_type", resourceType,
		"id", id,
	)

	minimalState := map[string]any{"id": id}
	priorStateDynamic, err := mapToDynamicValueV5(minimalState)
	if err != nil {
		return fmt.Errorf("failed to convert prior state: %w", err)
	}

	nullDynamic := nullDynamicValueV5()

	// Skip PlanResourceChange for delete - many providers don't support destroy plans
	// Go directly to ApplyResourceChange with null PlannedState
	applyResp, err := p.grpcClient5.ApplyResourceChange(ctx, &tfplugin5.ApplyResourceChange_Request{
		TypeName:     resourceType,
		PriorState:   priorStateDynamic,
		PlannedState: nullDynamic,
	})
	if err != nil {
		return fmt.Errorf("failed to apply deletion: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found, skipping delete", "resource_type", resourceType, "id", id)
					return nil
				}
				return fmt.Errorf("apply error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return nil
}

func (p *GRPCProvider) deleteResourceV6(ctx context.Context, resourceType string, id string) error {
	_, ok := p.resourceMetaJson6[resourceType]
	if !ok {
		return fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Info("deleting resource with minimal state (no prior state available)",
		"resource_type", resourceType,
		"id", id,
	)

	minimalState := map[string]any{"id": id}
	priorStateDynamic, err := mapToDynamicValueV6(minimalState)
	if err != nil {
		return fmt.Errorf("failed to convert prior state: %w", err)
	}

	nullDynamic := nullDynamicValueV6()

	// Skip PlanResourceChange for delete - many providers don't support destroy plans
	// Go directly to ApplyResourceChange with null PlannedState
	applyResp, err := p.grpcClient6.ApplyResourceChange(ctx, &tfplugin6.ApplyResourceChange_Request{
		TypeName:     resourceType,
		PriorState:   priorStateDynamic,
		PlannedState: nullDynamic,
	})
	if err != nil {
		return fmt.Errorf("failed to apply deletion: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found, skipping delete", "resource_type", resourceType, "id", id)
					return nil
				}
				return fmt.Errorf("apply error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return nil
}

func (p *GRPCProvider) deleteResourceWithStateV5(ctx context.Context, resourceType string, id string, priorState map[string]any) error {
	schema, ok := p.resourceMetaJson5[resourceType]
	if !ok {
		return fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Info("deleting resource with saved state (skipping read)",
		"resource_type", resourceType,
		"id", id,
	)

	cleanedState := cleanStateForDeletion(priorState)

	// Use schema-aware encoding for proper type conversion
	priorStateDynamic, err := p.mapToDynamicValueWithSchemaV5(cleanedState, schema)
	if err != nil {
		// Fallback to JSON encoding if schema encoding fails
		p.logger.Warn("failed to encode with schema, falling back to JSON", "error", err)
		priorStateDynamic, err = mapToDynamicValueV5(cleanedState)
		if err != nil {
			return fmt.Errorf("failed to convert prior state: %w", err)
		}
	}

	nullDynamic, err := p.nullDynamicValueWithSchemaV5(schema)
	if err != nil {
		nullDynamic = nullDynamicValueV5()
	}

	// Skip PlanResourceChange for delete - many providers don't support destroy plans
	// Go directly to ApplyResourceChange with null PlannedState
	applyResp, err := p.grpcClient5.ApplyResourceChange(ctx, &tfplugin5.ApplyResourceChange_Request{
		TypeName:     resourceType,
		PriorState:   priorStateDynamic,
		PlannedState: nullDynamic,
	})
	if err != nil {
		return fmt.Errorf("failed to apply deletion: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found, skipping delete", "resource_type", resourceType, "id", id)
					return nil
				}
				return fmt.Errorf("apply error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return nil
}

func (p *GRPCProvider) deleteResourceWithStateV6(ctx context.Context, resourceType string, id string, priorState map[string]any) error {
	schema, ok := p.resourceMetaJson6[resourceType]
	if !ok {
		return fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Info("deleting resource with saved state (skipping read)",
		"resource_type", resourceType,
		"id", id,
	)

	cleanedState := cleanStateForDeletion(priorState)

	// Use schema-aware encoding for proper type conversion
	priorStateDynamic, err := p.mapToDynamicValueWithSchemaV6(cleanedState, schema)
	if err != nil {
		// Fallback to JSON encoding if schema encoding fails
		p.logger.Warn("failed to encode with schema, falling back to JSON", "error", err)
		priorStateDynamic, err = mapToDynamicValueV6(cleanedState)
		if err != nil {
			return fmt.Errorf("failed to convert prior state: %w", err)
		}
	}

	nullDynamic, err := p.nullDynamicValueWithSchemaV6(schema)
	if err != nil {
		nullDynamic = nullDynamicValueV6()
	}

	// Skip PlanResourceChange for delete - many providers don't support destroy plans
	// Go directly to ApplyResourceChange with null PlannedState
	applyResp, err := p.grpcClient6.ApplyResourceChange(ctx, &tfplugin6.ApplyResourceChange_Request{
		TypeName:     resourceType,
		PriorState:   priorStateDynamic,
		PlannedState: nullDynamic,
	})
	if err != nil {
		return fmt.Errorf("failed to apply deletion: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found, skipping delete", "resource_type", resourceType, "id", id)
					return nil
				}
				return fmt.Errorf("apply error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	return nil
}

func cleanStateForDeletion(state map[string]any) map[string]any {
	cleaned := make(map[string]any)
	for k, v := range state {
		if v == nil {
			continue
		}
		if arr, ok := v.([]any); ok && len(arr) == 0 {
			continue
		}
		cleaned[k] = v
	}
	return cleaned
}

func isResourceNotFoundError(summary, detail string) bool {
	for _, message := range []string{summary, detail} {
		switch strings.ToLower(strings.Trim(strings.TrimSpace(message), ".")) {
		case "resource not found", "resource does not exist", "resource no longer exists", "cannot import non-existent remote object":
			return true
		}
	}
	return false
}

func (p *GRPCProvider) ImportResource(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	release, err := p.acquire()
	if err != nil {
		return nil, err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.importResourceV5(ctx, resourceType, id)
	case 6:
		return p.importResourceV6(ctx, resourceType, id)
	default:
		return nil, fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) importResourceV5(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	schema, ok := p.resourceMetaJson5[resourceType]
	if !ok {
		return nil, fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Info("importing resource to get current state",
		"resource_type", resourceType,
		"id", id,
	)

	resp, err := p.grpcClient5.ImportResourceState(ctx, &tfplugin5.ImportResourceState_Request{
		TypeName: resourceType,
		Id:       id,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to import resource: %w", err)
	}

	if diags := resp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				return nil, fmt.Errorf("import error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	if len(resp.ImportedResources) == 0 {
		return nil, fmt.Errorf("no resources imported for id: %s", id)
	}

	imported := resp.ImportedResources[0]
	state, err := dynamicValueToStateV5(resourceType, imported.State, schema)
	if err != nil {
		return nil, fmt.Errorf("failed to decode imported state: %w", err)
	}

	p.logger.Info("successfully imported resource state",
		"resource_type", resourceType,
		"id", state.ID,
	)

	return state, nil
}

func (p *GRPCProvider) importResourceV6(ctx context.Context, resourceType string, id string) (*ResourceState, error) {
	schema, ok := p.resourceMetaJson6[resourceType]
	if !ok {
		return nil, fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Info("importing resource to get current state",
		"resource_type", resourceType,
		"id", id,
	)

	resp, err := p.grpcClient6.ImportResourceState(ctx, &tfplugin6.ImportResourceState_Request{
		TypeName: resourceType,
		Id:       id,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to import resource: %w", err)
	}

	if diags := resp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				return nil, fmt.Errorf("import error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	if len(resp.ImportedResources) == 0 {
		return nil, fmt.Errorf("no resources imported for id: %s", id)
	}

	imported := resp.ImportedResources[0]
	state, err := dynamicValueToStateV6(resourceType, imported.State, schema)
	if err != nil {
		return nil, fmt.Errorf("failed to decode imported state: %w", err)
	}

	p.logger.Info("successfully imported resource state",
		"resource_type", resourceType,
		"id", state.ID,
	)

	return state, nil
}

func (p *GRPCProvider) ImportAndDeleteResource(ctx context.Context, resourceType string, id string) error {
	release, err := p.acquire()
	if err != nil {
		return err
	}
	defer release()

	switch p.protocolVersion {
	case 5:
		return p.importAndDeleteResourceV5(ctx, resourceType, id)
	case 6:
		return p.importAndDeleteResourceV6(ctx, resourceType, id)
	default:
		return fmt.Errorf("unsupported protocol version: %d", p.protocolVersion)
	}
}

func (p *GRPCProvider) importAndDeleteResourceV5(ctx context.Context, resourceType string, id string) error {
	schema, ok := p.resourceMetaJson5[resourceType]
	if !ok {
		return fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Info("importing resource for deletion",
		"resource_type", resourceType,
		"id", id,
	)

	// Step 1: Import to get initial state
	importResp, err := p.grpcClient5.ImportResourceState(ctx, &tfplugin5.ImportResourceState_Request{
		TypeName: resourceType,
		Id:       id,
	})
	if err != nil {
		return fmt.Errorf("failed to import resource: %w", err)
	}

	if diags := importResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found during import, assuming already deleted", "id", id)
					return nil
				}
				return fmt.Errorf("import error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	if len(importResp.ImportedResources) == 0 {
		p.logger.Info("no resources imported, assuming already deleted", "id", id)
		return nil
	}

	importedState := importResp.ImportedResources[0].State
	p.logger.Debug("imported state", "state_len", len(importedState.Msgpack)+len(importedState.Json))

	// Step 2: Read to get full current state (keeping raw DynamicValue)
	readResp, err := p.grpcClient5.ReadResource(ctx, &tfplugin5.ReadResource_Request{
		TypeName:     resourceType,
		CurrentState: importedState,
	})
	if err != nil {
		return fmt.Errorf("failed to read resource: %w", err)
	}

	if diags := readResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found during read, assuming already deleted", "id", id)
					return nil
				}
				return fmt.Errorf("read error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	currentState := readResp.NewState
	if isNullState(currentState.GetMsgpack(), currentState.GetJson()) {
		p.logger.Info("resource state is null, assuming already deleted", "id", id)
		return nil
	}

	p.logger.Info("read current state, proceeding with deletion",
		"resource_type", resourceType,
		"id", id,
		"state_msgpack_len", len(currentState.Msgpack),
		"state_json_len", len(currentState.Json),
	)

	// Step 3: Delete using the raw state directly (no conversion)
	nullDynamic, err := p.nullDynamicValueWithSchemaV5(schema)
	if err != nil {
		p.logger.Debug("failed to create schema-typed null, using JSON null", "error", err)
		nullDynamic = nullDynamicValueV5()
	}

	// Step 3a: Try PlanResourceChange first - some SDK-based providers require it
	// Even if it fails with "destroy plans not enabled", we try it to set up internal state
	var plannedState *tfplugin5.DynamicValue
	var plannedPrivate []byte

	planResp, planErr := p.grpcClient5.PlanResourceChange(ctx, &tfplugin5.PlanResourceChange_Request{
		TypeName:         resourceType,
		PriorState:       currentState,
		ProposedNewState: nullDynamic,
		Config:           nullDynamic,
	})
	if planErr != nil {
		// If planning fails (e.g., "destroy plans not enabled"), proceed without it
		p.logger.Debug("plan for delete failed, proceeding without plan",
			"error", planErr,
		)
		plannedState = nullDynamic
	} else {
		// Check for errors in plan diagnostics
		planOk := true
		if diags := planResp.Diagnostics; len(diags) > 0 {
			for _, d := range diags {
				if d.Severity == tfplugin5.Diagnostic_ERROR {
					p.logger.Debug("plan diagnostic error, proceeding without plan",
						"summary", d.Summary,
						"detail", d.Detail,
					)
					planOk = false
					break
				}
			}
		}
		if planOk && planResp.PlannedState != nil {
			plannedState = planResp.PlannedState
			plannedPrivate = planResp.PlannedPrivate
			p.logger.Debug("using planned state from PlanResourceChange")
		} else {
			plannedState = nullDynamic
		}
	}

	p.logger.Debug("applying delete operation",
		"planned_msgpack_len", len(plannedState.Msgpack),
		"planned_json_len", len(plannedState.Json),
	)

	// Step 3b: Apply the deletion
	applyResp, err := p.grpcClient5.ApplyResourceChange(ctx, &tfplugin5.ApplyResourceChange_Request{
		TypeName:       resourceType,
		PriorState:     currentState,
		PlannedState:   plannedState,
		Config:         nullDynamic,
		PlannedPrivate: plannedPrivate,
	})
	if err != nil {
		return fmt.Errorf("failed to apply deletion: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin5.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found during delete, assuming already deleted", "id", id)
					return nil
				}
				return fmt.Errorf("delete error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	p.logger.Info("successfully deleted resource", "resource_type", resourceType, "id", id)
	return nil
}

func (p *GRPCProvider) importAndDeleteResourceV6(ctx context.Context, resourceType string, id string) error {
	schema, ok := p.resourceMetaJson6[resourceType]
	if !ok {
		return fmt.Errorf("unknown resource type: %s", resourceType)
	}

	p.logger.Info("importing resource for deletion",
		"resource_type", resourceType,
		"id", id,
	)

	// Step 1: Import to get initial state
	importResp, err := p.grpcClient6.ImportResourceState(ctx, &tfplugin6.ImportResourceState_Request{
		TypeName: resourceType,
		Id:       id,
	})
	if err != nil {
		return fmt.Errorf("failed to import resource: %w", err)
	}

	if diags := importResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found during import, assuming already deleted", "id", id)
					return nil
				}
				return fmt.Errorf("import error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	if len(importResp.ImportedResources) == 0 {
		p.logger.Info("no resources imported, assuming already deleted", "id", id)
		return nil
	}

	importedState := importResp.ImportedResources[0].State
	p.logger.Debug("imported state", "state_len", len(importedState.Msgpack)+len(importedState.Json))

	// Step 2: Read to get full current state (keeping raw DynamicValue)
	readResp, err := p.grpcClient6.ReadResource(ctx, &tfplugin6.ReadResource_Request{
		TypeName:     resourceType,
		CurrentState: importedState,
	})
	if err != nil {
		return fmt.Errorf("failed to read resource: %w", err)
	}

	if diags := readResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found during read, assuming already deleted", "id", id)
					return nil
				}
				return fmt.Errorf("read error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	currentState := readResp.NewState
	if isNullState(currentState.GetMsgpack(), currentState.GetJson()) {
		p.logger.Info("resource state is null, assuming already deleted", "id", id)
		return nil
	}

	p.logger.Info("read current state, proceeding with deletion",
		"resource_type", resourceType,
		"id", id,
		"state_msgpack_len", len(currentState.Msgpack),
		"state_json_len", len(currentState.Json),
	)

	// Step 3: Delete using the raw state directly (no conversion)
	nullDynamic, err := p.nullDynamicValueWithSchemaV6(schema)
	if err != nil {
		p.logger.Debug("failed to create schema-typed null, using JSON null", "error", err)
		nullDynamic = nullDynamicValueV6()
	}

	// Step 3a: Try PlanResourceChange first - some SDK-based providers require it
	var plannedState *tfplugin6.DynamicValue
	var plannedPrivate []byte

	planResp, planErr := p.grpcClient6.PlanResourceChange(ctx, &tfplugin6.PlanResourceChange_Request{
		TypeName:         resourceType,
		PriorState:       currentState,
		ProposedNewState: nullDynamic,
		Config:           nullDynamic,
	})
	if planErr != nil {
		p.logger.Debug("plan for delete failed, proceeding without plan",
			"error", planErr,
		)
		plannedState = nullDynamic
	} else {
		planOk := true
		if diags := planResp.Diagnostics; len(diags) > 0 {
			for _, d := range diags {
				if d.Severity == tfplugin6.Diagnostic_ERROR {
					p.logger.Debug("plan diagnostic error, proceeding without plan",
						"summary", d.Summary,
						"detail", d.Detail,
					)
					planOk = false
					break
				}
			}
		}
		if planOk && planResp.PlannedState != nil {
			plannedState = planResp.PlannedState
			plannedPrivate = planResp.PlannedPrivate
			p.logger.Debug("using planned state from PlanResourceChange")
		} else {
			plannedState = nullDynamic
		}
	}

	p.logger.Debug("applying delete operation",
		"planned_msgpack_len", len(plannedState.Msgpack),
		"planned_json_len", len(plannedState.Json),
	)

	// Step 3b: Apply the deletion
	applyResp, err := p.grpcClient6.ApplyResourceChange(ctx, &tfplugin6.ApplyResourceChange_Request{
		TypeName:       resourceType,
		PriorState:     currentState,
		PlannedState:   plannedState,
		Config:         nullDynamic,
		PlannedPrivate: plannedPrivate,
	})
	if err != nil {
		return fmt.Errorf("failed to apply deletion: %w", err)
	}

	if diags := applyResp.Diagnostics; len(diags) > 0 {
		for _, d := range diags {
			if d.Severity == tfplugin6.Diagnostic_ERROR {
				if isResourceNotFoundError(d.Summary, d.Detail) {
					p.logger.Info("resource not found during delete, assuming already deleted", "id", id)
					return nil
				}
				return fmt.Errorf("delete error: %s: %s", d.Summary, d.Detail)
			}
		}
	}

	p.logger.Info("successfully deleted resource", "resource_type", resourceType, "id", id)
	return nil
}

func (p *GRPCProvider) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	if p.client != nil {
		p.client.Kill()
	}
	return nil
}

var errProviderClosed = fmt.Errorf("provider is closed")

// acquire takes the in-flight read lock; callers must defer the returned release.
func (p *GRPCProvider) acquire() (func(), error) {
	p.mu.RLock()
	if p.closed {
		p.mu.RUnlock()
		return nil, errProviderClosed
	}
	return p.mu.RUnlock, nil
}

// mapKeys returns sorted field names, which are safe to log (values may be secrets).
func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// logDiagnostics5 logs non-ERROR diagnostics that would otherwise be discarded.
func (p *GRPCProvider) logDiagnostics5(op string, diags []*tfplugin5.Diagnostic) {
	for _, d := range diags {
		if d.Severity != tfplugin5.Diagnostic_ERROR {
			p.logger.Warn("provider diagnostic",
				"operation", op, "severity", d.Severity.String(),
				"summary", d.Summary, "detail", d.Detail)
		}
	}
}

func (p *GRPCProvider) logDiagnostics6(op string, diags []*tfplugin6.Diagnostic) {
	for _, d := range diags {
		if d.Severity != tfplugin6.Diagnostic_ERROR {
			p.logger.Warn("provider diagnostic",
				"operation", op, "severity", d.Severity.String(),
				"summary", d.Summary, "detail", d.Detail)
		}
	}
}

func mapToDynamicValueV5(m map[string]any) (*tfplugin5.DynamicValue, error) {
	jsonBytes, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}
	return &tfplugin5.DynamicValue{Json: jsonBytes}, nil
}

func mapToDynamicValueV6(m map[string]any) (*tfplugin6.DynamicValue, error) {
	jsonBytes, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}
	return &tfplugin6.DynamicValue{Json: jsonBytes}, nil
}

func (p *GRPCProvider) mapToDynamicValueWithSchemaV5(m map[string]any, schema *tfplugin5.Schema) (*tfplugin5.DynamicValue, error) {
	if schema == nil || schema.Block == nil {
		return mapToDynamicValueV5(m)
	}

	schemaType := schemaBlockToCtyTypeV5(schema.Block)
	ctyVal, err := mapToCtyValue(m, schemaType)
	if err != nil {
		return nil, fmt.Errorf("failed to convert config: %w", err)
	}

	msgpackBytes, err := msgpack.Marshal(ctyVal, schemaType)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config to msgpack: %w", err)
	}

	p.logger.Debug("encoded config with msgpack", "msgpack_len", len(msgpackBytes))
	return &tfplugin5.DynamicValue{Msgpack: msgpackBytes}, nil
}

func (p *GRPCProvider) logSchemaV5(resourceType string, schema *tfplugin5.Schema) {
	if schema == nil || schema.Block == nil {
		p.logger.Debug("no schema block available", "resource_type", resourceType)
		return
	}

	schemaType := schemaBlockToCtyTypeV5(schema.Block)
	attrTypes := schemaType.AttributeTypes()

	p.logger.Debug("resource schema attributes",
		"resource_type", resourceType,
		"attribute_count", len(attrTypes),
	)

	for name, attrType := range attrTypes {
		p.logger.Debug("schema attribute",
			"resource_type", resourceType,
			"attribute", name,
			"type", attrType.FriendlyName(),
		)
	}
}

func (p *GRPCProvider) logSchemaV6(resourceType string, schema *tfplugin6.Schema) {
	if schema == nil || schema.Block == nil {
		p.logger.Debug("no schema block available", "resource_type", resourceType)
		return
	}

	schemaType := schemaBlockToCtyTypeV6(schema.Block)
	attrTypes := schemaType.AttributeTypes()

	p.logger.Debug("resource schema attributes",
		"resource_type", resourceType,
		"attribute_count", len(attrTypes),
	)

	for name, attrType := range attrTypes {
		p.logger.Debug("schema attribute",
			"resource_type", resourceType,
			"attribute", name,
			"type", attrType.FriendlyName(),
		)
	}
}

func (p *GRPCProvider) mapToDynamicValueWithSchemaV6(m map[string]any, schema *tfplugin6.Schema) (*tfplugin6.DynamicValue, error) {
	if schema == nil || schema.Block == nil {
		return mapToDynamicValueV6(m)
	}

	schemaType := schemaBlockToCtyTypeV6(schema.Block)
	ctyVal, err := mapToCtyValue(m, schemaType)
	if err != nil {
		return nil, fmt.Errorf("failed to convert config: %w", err)
	}

	msgpackBytes, err := msgpack.Marshal(ctyVal, schemaType)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config to msgpack: %w", err)
	}

	p.logger.Debug("encoded config with msgpack", "msgpack_len", len(msgpackBytes))
	return &tfplugin6.DynamicValue{Msgpack: msgpackBytes}, nil
}

// Providers report a missing resource as an encoded null, not as an empty value.
func isNullState(msgpackValue, jsonValue []byte) bool {
	if len(msgpackValue) > 0 {
		return bytes.Equal(msgpackValue, []byte{0xc0})
	}
	return len(jsonValue) == 0 || bytes.Equal(bytes.TrimSpace(jsonValue), []byte("null"))
}

func nullDynamicValueV5() *tfplugin5.DynamicValue {
	return &tfplugin5.DynamicValue{Json: []byte("null")}
}

func nullDynamicValueV6() *tfplugin6.DynamicValue {
	return &tfplugin6.DynamicValue{Json: []byte("null")}
}

func (p *GRPCProvider) nullDynamicValueWithSchemaV5(schema *tfplugin5.Schema) (*tfplugin5.DynamicValue, error) {
	if schema == nil || schema.Block == nil {
		return nullDynamicValueV5(), nil
	}

	schemaType := schemaBlockToCtyTypeV5(schema.Block)
	nullVal := cty.NullVal(schemaType)

	msgpackBytes, err := msgpack.Marshal(nullVal, schemaType)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal null value to msgpack: %w", err)
	}

	return &tfplugin5.DynamicValue{Msgpack: msgpackBytes}, nil
}

func (p *GRPCProvider) nullDynamicValueWithSchemaV6(schema *tfplugin6.Schema) (*tfplugin6.DynamicValue, error) {
	if schema == nil || schema.Block == nil {
		return nullDynamicValueV6(), nil
	}

	schemaType := schemaBlockToCtyTypeV6(schema.Block)
	nullVal := cty.NullVal(schemaType)

	msgpackBytes, err := msgpack.Marshal(nullVal, schemaType)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal null value to msgpack: %w", err)
	}

	return &tfplugin6.DynamicValue{Msgpack: msgpackBytes}, nil
}

func dynamicValueToStateV5(resourceType string, dv *tfplugin5.DynamicValue, schema *tfplugin5.Schema) (*ResourceState, error) {
	if dv == nil {
		return nil, nil
	}

	// Try JSON first (preferred)
	if len(dv.Json) > 0 {
		var attrs map[string]any
		if err := json.Unmarshal(dv.Json, &attrs); err != nil {
			return nil, fmt.Errorf("failed to unmarshal dynamic value: %w", err)
		}

		if attrs == nil {
			return nil, nil
		}

		id := ""
		if idVal, ok := attrs["id"]; ok {
			if idStr, ok := idVal.(string); ok {
				id = idStr
			}
		}

		return &ResourceState{
			ID:         id,
			Type:       resourceType,
			Attributes: attrs,
		}, nil
	}

	// Fallback to msgpack if no JSON available
	if len(dv.Msgpack) > 0 {
		schemaType := cty.DynamicPseudoType
		if schema != nil && schema.Block != nil {
			schemaType = schemaBlockToCtyTypeV5(schema.Block)
		}

		ctyVal, err := msgpack.Unmarshal(dv.Msgpack, schemaType)
		if err != nil {
			return nil, fmt.Errorf("failed to unmarshal msgpack: %w", err)
		}

		if ctyVal.IsNull() {
			return nil, nil
		}

		attrs := ctyValueToMap(ctyVal)
		if attrs == nil {
			return nil, nil
		}

		id := ""
		if idVal, ok := attrs["id"]; ok {
			if idStr, ok := idVal.(string); ok {
				id = idStr
			}
		}

		return &ResourceState{
			ID:         id,
			Type:       resourceType,
			Attributes: attrs,
		}, nil
	}

	return nil, nil
}

func dynamicValueToStateV6(resourceType string, dv *tfplugin6.DynamicValue, schema *tfplugin6.Schema) (*ResourceState, error) {
	if dv == nil {
		return nil, nil
	}

	// Try JSON first (preferred)
	if len(dv.Json) > 0 {
		var attrs map[string]any
		if err := json.Unmarshal(dv.Json, &attrs); err != nil {
			return nil, fmt.Errorf("failed to unmarshal dynamic value: %w", err)
		}

		if attrs == nil {
			return nil, nil
		}

		id := ""
		if idVal, ok := attrs["id"]; ok {
			if idStr, ok := idVal.(string); ok {
				id = idStr
			}
		}

		return &ResourceState{
			ID:         id,
			Type:       resourceType,
			Attributes: attrs,
		}, nil
	}

	// Fallback to msgpack if no JSON available
	if len(dv.Msgpack) > 0 {
		schemaType := cty.DynamicPseudoType
		if schema != nil && schema.Block != nil {
			schemaType = schemaBlockToCtyTypeV6(schema.Block)
		}

		ctyVal, err := msgpack.Unmarshal(dv.Msgpack, schemaType)
		if err != nil {
			return nil, fmt.Errorf("failed to unmarshal msgpack: %w", err)
		}

		if ctyVal.IsNull() {
			return nil, nil
		}

		attrs := ctyValueToMap(ctyVal)
		if attrs == nil {
			return nil, nil
		}

		id := ""
		if idVal, ok := attrs["id"]; ok {
			if idStr, ok := idVal.(string); ok {
				id = idStr
			}
		}

		return &ResourceState{
			ID:         id,
			Type:       resourceType,
			Attributes: attrs,
		}, nil
	}

	return nil, nil
}

var _ ProviderFactory = (*GRPCProviderFactory)(nil)
var _ Provider = (*GRPCProvider)(nil)
