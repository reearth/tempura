// Package config provides configuration loading and validation for Tempura.
package config

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"
)

// Config represents the main configuration for Tempura.
type Config struct {
	Providers    []ProviderConfig    `yaml:"providers"`
	Entitlements []EntitlementConfig `yaml:"entitlements"`
	Store        StoreConfig         `yaml:"store"`
}

// StoreConfig defines the state store configuration.
type StoreConfig struct {
	// Type is "memory" or "gcs".
	Type string `yaml:"type"`
	// GCS configuration (required when Type is "gcs").
	GCS *GCSStoreConfig `yaml:"gcs,omitempty"`
}

// GCSStoreConfig defines GCS-specific store configuration.
type GCSStoreConfig struct {
	Bucket string `yaml:"bucket"`
	Prefix string `yaml:"prefix,omitempty"`
}

// ProviderConfig defines configuration for a Terraform provider.
type ProviderConfig struct {
	// Name is the provider name (e.g., "google", "mongodb").
	// Multiple providers can share the same name if they have different aliases.
	Name string `yaml:"name"`
	// Alias is an optional alias for the provider, enabling multiple configurations
	// of the same provider (e.g., "dev", "prod").
	// Resources reference aliased providers as "name.alias" (e.g., "google.dev").
	Alias string `yaml:"alias,omitempty"`
	// Source is the provider source address (e.g., "mongodb/mongodbatlas").
	Source  string         `yaml:"source"`
	Version string         `yaml:"version"`
	Config  map[string]any `yaml:"config"`
}

// Key returns the provider reference key used by resources.
// Returns "name" if no alias, or "name.alias" if alias is set.
func (p *ProviderConfig) Key() string {
	if p.Alias == "" {
		return p.Name
	}
	return p.Name + "." + p.Alias
}

// EntitlementConfig defines how a PAM entitlement maps to provider resources.
type EntitlementConfig struct {
	// ID is a regex pattern to match against GrantEvent.EntitlementID.
	// EntitlementID is extracted from the PAM resource name path.
	//
	// Example patterns:
	//   - "^storage-admin-access$"          (exact match)
	//   - "^prod-.*"                        (prefix match)
	//   - ".*-reader$"                      (suffix match)
	//   - "^mongodb-atlas-(?P<role>.+)$"    (capture groups)
	ID string `yaml:"id"`

	// Vars defines variables extracted from grant fields (typically justification).
	// Each key is the variable name, accessible in templates as {{.Vars.<name>}}.
	// This enables identity mapping when the PAM requester email doesn't match
	// the external service identifier (e.g., GitHub login).
	Vars map[string]VarConfig `yaml:"vars,omitempty"`

	// Conditions defines additional conditions that must be met for this entitlement to match.
	// Keys are field names (project, location, requester, etc.), values are condition rules.
	Conditions map[string]Condition `yaml:"conditions,omitempty"`

	// Resources defines resources to create for this entitlement.
	Resources []ResourceDefinition `yaml:"resources"`
}

// VarConfig defines how to extract a variable from grant fields.
type VarConfig struct {
	// Pattern is a regex applied to the source field to extract a value.
	// Must contain a named capture group "value" (e.g., "github_login:(?P<value>[a-zA-Z0-9_-]+)").
	Pattern string `yaml:"pattern"`
	// Source is the grant field to extract from. Defaults to "justification".
	// Supported: "justification", "requester", "approver", "project", "location".
	Source string `yaml:"source,omitempty"`
	// Required causes grant processing to fail if the pattern doesn't match.
	Required bool `yaml:"required,omitempty"`
}

// Condition defines a condition rule for matching grant event fields.
// Only one of the operators should be set.
type Condition struct {
	// Equals matches if the field value equals this value exactly.
	Equals string `yaml:"equals,omitempty"`
	// NotEquals matches if the field value does not equal this value.
	NotEquals string `yaml:"not_equals,omitempty"`
	// Regex matches if the field value matches this regular expression.
	Regex string `yaml:"regex,omitempty"`
	// In matches if the field value is in this list.
	In []string `yaml:"in,omitempty"`
	// NotIn matches if the field value is not in this list.
	NotIn []string `yaml:"not_in,omitempty"`
}

// ContextDefinition defines a data source to read before creating resources.
// The data from contexts is available in templates as {{.Context.<ID>.<field>}}.
type ContextDefinition struct {
	// ID is a unique identifier for this context within the resource.
	// Used to reference the context data in templates: {{.Context.<ID>.<field>}}
	ID string `yaml:"id"`
	// Source is the data source name (e.g., "google_project", "mongodbatlas_project").
	Source string `yaml:"source"`
	// Provider references a provider defined in the providers list.
	// Use "name" for default provider or "name.alias" for aliased providers.
	Provider string `yaml:"provider,omitempty"`
	// Config for the data source. Supports variable substitution: {{.Grant.Requester}}, {{.Captures.role}}, etc.
	Config map[string]any `yaml:"config"`
}

// ResourceDefinition defines a single resource to be created.
type ResourceDefinition struct {
	// ID is an optional identifier for this resource within the entitlement.
	// Used to reference the resource data in other resources: {{.Resource.<ID>.<field>}}
	// If not specified, the resource cannot be referenced by other resources.
	ID string `yaml:"id,omitempty"`
	// Type is the Terraform resource type (e.g., "mongodbatlas_project_invitation").
	Type string `yaml:"type"`
	// Provider references a provider defined in the providers list.
	// Use "name" for default provider or "name.alias" for aliased providers.
	// Examples: "google", "google.dev", "mongodb.prod"
	Provider string `yaml:"provider,omitempty"`
	// Contexts defines data sources to read before creating the resource.
	// The data from contexts is available in Config and ResourceID templates as {{.Context.<ID>.<field>}}.
	Contexts []ContextDefinition `yaml:"contexts,omitempty"`
	// Config supports variable substitution: {{.Grant.Requester}}, {{.Captures.role}}, {{.Resource.<ID>.<field>}} etc.
	Config map[string]any `yaml:"config"`
	// ResourceID is a template for constructing the resource ID for revocation.
	// Example: "{{.ResourceConfig.project}}/{{.ResourceConfig.role}}/{{.ResourceConfig.member}}"
	// If not specified, the store must persist the resource ID from grant creation.
	ResourceID string         `yaml:"resource_id,omitempty"`
	OnRevoke   OnRevokeConfig `yaml:"on_revoke"`
}

// OnRevokeConfig defines what happens when a grant is revoked.
type OnRevokeConfig struct {
	// Action is "delete" or "update".
	Action       string         `yaml:"action"`
	UpdateConfig map[string]any `yaml:"update_config,omitempty"`
}

func Load(ctx context.Context, path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	expanded := expandEnvPreservingSecrets(string(data))

	// Expand Secret Manager references (${secret:projects/.../secrets/.../versions/...})
	expanded, err = expandSecrets(ctx, expanded)
	if err != nil {
		return nil, fmt.Errorf("failed to expand secrets: %w", err)
	}

	var cfg Config
	decoder := yaml.NewDecoder(strings.NewReader(expanded))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	cfg.setDefaults()

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return &cfg, nil
}

// expandEnvPreservingSecrets expands env references but keeps the ${secret:...}
// wrapper intact (env vars nested inside its path are still expanded). os.ExpandEnv
// would treat the whole braced body as one unset var and blank the reference,
// injecting empty credentials before Secret Manager runs.
func expandEnvPreservingSecrets(s string) string {
	const marker = "${secret:"

	var b strings.Builder
	for {
		idx := strings.Index(s, marker)
		if idx < 0 {
			b.WriteString(expandEnv(s))
			return b.String()
		}

		b.WriteString(expandEnv(s[:idx]))

		rest := s[idx:]
		end := matchBraceEnd(rest)
		if end < 0 {
			b.WriteString(expandEnv(rest))
			return b.String()
		}

		inner := rest[len(marker) : end-1]
		b.WriteString(marker)
		b.WriteString(expandEnv(inner))
		b.WriteString("}")

		s = rest[end:]
	}
}

// expandEnv substitutes ${VAR} and $VAR when the variable is set. Unset
// references are left as written so values like Atlas "$external" survive;
// os.ExpandEnv would replace them with an empty string.
func expandEnv(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		dollar := strings.IndexByte(s[i:], '$')
		if dollar < 0 {
			b.WriteString(s[i:])
			return b.String()
		}
		dollar += i
		b.WriteString(s[i:dollar])
		if dollar+1 >= len(s) {
			b.WriteByte('$')
			return b.String()
		}

		if s[dollar+1] == '{' {
			end := matchBraceEnd(s[dollar:])
			if end < 0 {
				b.WriteByte('$')
				i = dollar + 1
				continue
			}
			token := s[dollar : dollar+end]
			if v, ok := os.LookupEnv(token[2 : len(token)-1]); ok {
				b.WriteString(v)
			} else {
				b.WriteString(token)
			}
			i = dollar + end
			continue
		}

		name, w := scanEnvIdent(s[dollar+1:])
		if w == 0 {
			b.WriteByte('$')
			i = dollar + 1
			continue
		}
		token := s[dollar : dollar+1+w]
		if v, ok := os.LookupEnv(name); ok {
			b.WriteString(v)
		} else {
			b.WriteString(token)
		}
		i = dollar + 1 + w
	}
	return b.String()
}

func scanEnvIdent(s string) (string, int) {
	if s == "" || !isEnvIdentStart(s[0]) {
		return "", 0
	}
	i := 1
	for i < len(s) && isEnvIdentCont(s[i]) {
		i++
	}
	return s[:i], i
}

func isEnvIdentStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func isEnvIdentCont(c byte) bool {
	return isEnvIdentStart(c) || (c >= '0' && c <= '9')
}

// matchBraceEnd returns the index just past the "}" closing the leading "${",
// accounting for nested braces, or -1 if unbalanced.
func matchBraceEnd(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func (c *Config) setDefaults() {
	if c.Store.Type == "" {
		c.Store.Type = "memory"
	}

	for i := range c.Entitlements {
		for j := range c.Entitlements[i].Resources {
			if c.Entitlements[i].Resources[j].OnRevoke.Action == "" {
				c.Entitlements[i].Resources[j].OnRevoke.Action = "delete"
			}
		}
	}
}

// ProviderMap returns a map of provider key to ProviderConfig for easy lookup.
// Keys are in the format "name" or "name.alias".
func (c *Config) ProviderMap() map[string]ProviderConfig {
	m := make(map[string]ProviderConfig)
	for _, p := range c.Providers {
		m[p.Key()] = p
	}
	return m
}

// GetProvider returns the provider config for the given key.
// Key format: "name" or "name.alias"
func (c *Config) GetProvider(key string) (ProviderConfig, bool) {
	for _, p := range c.Providers {
		if p.Key() == key {
			return p, true
		}
	}
	return ProviderConfig{}, false
}

func (c *Config) Validate() error {
	if len(c.Providers) == 0 {
		return fmt.Errorf("at least one provider must be configured")
	}

	// Check for duplicate provider keys
	seen := make(map[string]bool)
	for i, p := range c.Providers {
		if p.Name == "" {
			return fmt.Errorf("providers[%d]: name is required", i)
		}
		if p.Source == "" {
			return fmt.Errorf("providers[%d]: source is required", i)
		}
		key := p.Key()
		if seen[key] {
			return fmt.Errorf("providers[%d]: duplicate provider key %q", i, key)
		}
		seen[key] = true
	}

	if len(c.Entitlements) == 0 {
		return fmt.Errorf("at least one entitlement must be configured")
	}

	if c.Store.Type != "memory" && c.Store.Type != "gcs" {
		return fmt.Errorf("store.type must be 'memory' or 'gcs', got %q", c.Store.Type)
	}

	if c.Store.Type == "gcs" {
		if c.Store.GCS == nil || c.Store.GCS.Bucket == "" {
			return fmt.Errorf("store.gcs.bucket is required when store.type is 'gcs'")
		}
	}

	validVarSources := map[string]bool{
		"justification": true, "requester": true, "approver": true,
		"project": true, "location": true,
	}

	for i, e := range c.Entitlements {
		if e.ID == "" {
			return fmt.Errorf("entitlements[%d]: 'id' is required", i)
		}

		for field, condition := range e.Conditions {
			switch field {
			case "project", "location", "requester", "approver", "justification", "entitlement_id", "grant_id", "status":
			default:
				return fmt.Errorf("entitlements[%d]: unknown condition field %q", i, field)
			}
			if err := condition.validate(); err != nil {
				return fmt.Errorf("entitlements[%d].conditions.%s: %w", i, field, err)
			}
		}

		for name, v := range e.Vars {
			if v.Pattern == "" {
				return fmt.Errorf("entitlements[%d].vars[%s]: pattern is required", i, name)
			}
			re, err := regexp.Compile(v.Pattern)
			if err != nil {
				return fmt.Errorf("entitlements[%d].vars[%s]: invalid pattern: %w", i, name, err)
			}
			if !slices.Contains(re.SubexpNames(), "value") {
				return fmt.Errorf("entitlements[%d].vars[%s]: pattern must contain named capture group \"value\"", i, name)
			}
			if v.Source != "" && !validVarSources[v.Source] {
				return fmt.Errorf("entitlements[%d].vars[%s]: unsupported source %q", i, name, v.Source)
			}
		}

		if len(e.Resources) == 0 {
			return fmt.Errorf("entitlements[%d]: at least one resource must be defined", i)
		}

		for j, r := range e.Resources {
			if r.Type == "" {
				return fmt.Errorf("entitlements[%d].resources[%d]: type is required", i, j)
			}
			if r.Provider == "" {
				return fmt.Errorf("entitlements[%d].resources[%d]: provider is required", i, j)
			}
			if _, ok := c.GetProvider(r.Provider); !ok {
				return fmt.Errorf("entitlements[%d].resources[%d]: provider %q not found in providers", i, j, r.Provider)
			}

			if err := validateTemplates(r.Config); err != nil {
				return fmt.Errorf("entitlements[%d].resources[%d].config: %w", i, j, err)
			}
			if r.ResourceID != "" {
				if _, err := template.New("").Parse(r.ResourceID); err != nil {
					return fmt.Errorf("entitlements[%d].resources[%d].resource_id: invalid template: %w", i, j, err)
				}
			}
			if r.OnRevoke.Action == "update" && r.OnRevoke.UpdateConfig != nil {
				if err := validateTemplates(r.OnRevoke.UpdateConfig); err != nil {
					return fmt.Errorf("entitlements[%d].resources[%d].on_revoke.update_config: %w", i, j, err)
				}
			}
		}
	}

	return nil
}

func (c Condition) validate() error {
	if (c.In != nil && len(c.In) == 0) || (c.NotIn != nil && len(c.NotIn) == 0) {
		return fmt.Errorf("condition lists must not be empty")
	}
	operators := 0
	for _, set := range []bool{c.Equals != "", c.NotEquals != "", c.Regex != "", c.In != nil, c.NotIn != nil} {
		if set {
			operators++
		}
	}
	if operators != 1 {
		return fmt.Errorf("set exactly one non-empty operator")
	}
	if c.Regex != "" {
		if _, err := regexp.Compile(c.Regex); err != nil {
			return fmt.Errorf("invalid regex: %w", err)
		}
	}
	return nil
}

func validateTemplates(cfg map[string]any) error {
	for key, value := range cfg {
		if err := validateTemplateValue(key, value); err != nil {
			return err
		}
	}
	return nil
}

func validateTemplateValue(key string, value any) error {
	switch v := value.(type) {
	case string:
		if _, err := template.New("").Parse(v); err != nil {
			return fmt.Errorf("invalid template in field %q: %w", key, err)
		}
	case map[string]any:
		for k, val := range v {
			if err := validateTemplateValue(k, val); err != nil {
				return err
			}
		}
	case []any:
		for i, val := range v {
			if err := validateTemplateValue(fmt.Sprintf("%s[%d]", key, i), val); err != nil {
				return err
			}
		}
	}
	return nil
}
