// Package mapper provides mapping from PAM entitlements to Terraform resources.
package mapper

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/pam"
)

// Compiled once: these run for every string of every resource on each grant event.
var (
	missingKeyPattern   = regexp.MustCompile(`map has no entry for key "(\w+)"`)
	nilReferencePattern = regexp.MustCompile(`nil pointer|can't evaluate field`)
)

type Mapper struct {
	entitlements []compiledEntitlement
	templates    map[string]*template.Template
}

type ErrNoEntitlementFound struct {
	EntitlementID string
}

func (e *ErrNoEntitlementFound) Error() string {
	return fmt.Sprintf("no entitlement config found for: %s", e.EntitlementID)
}

type compiledEntitlement struct {
	config             config.EntitlementConfig
	idPattern          *regexp.Regexp // matches against EntitlementID
	compiledConditions map[string]*compiledCondition
	compiledVars       map[string]*compiledVar
}

type compiledVar struct {
	config  config.VarConfig
	pattern *regexp.Regexp
}

type compiledCondition struct {
	condition config.Condition
	regex     *regexp.Regexp
}

// ResourceMapping represents the result of mapping an entitlement.
type ResourceMapping struct {
	Provider     string
	ResourceType string
	ResourceID   string // Resource ID for referencing from other resources
	Contexts     []config.ContextDefinition
	Config       map[string]any
	OnRevoke     config.OnRevokeConfig
	Captures     map[string]string
	Vars         map[string]string
	original     config.ResourceDefinition
	idTemplate   *template.Template
}

func New(entitlements []config.EntitlementConfig) (*Mapper, error) {
	m := &Mapper{entitlements: make([]compiledEntitlement, len(entitlements)), templates: make(map[string]*template.Template)}
	for i, e := range entitlements {
		idPattern, err := regexp.Compile(e.ID)
		if err != nil {
			return nil, fmt.Errorf("invalid id pattern %q: %w", e.ID, err)
		}

		compiledConds := make(map[string]*compiledCondition)
		for field, cond := range e.Conditions {
			cc := &compiledCondition{condition: cond}
			if cond.Regex != "" {
				re, err := regexp.Compile(cond.Regex)
				if err != nil {
					return nil, fmt.Errorf("invalid condition regex for field %q: %w", field, err)
				}
				cc.regex = re
			}
			compiledConds[field] = cc
		}

		compiledVs := make(map[string]*compiledVar)
		for name, v := range e.Vars {
			re, err := regexp.Compile(v.Pattern)
			if err != nil {
				return nil, fmt.Errorf("invalid var pattern for %q: %w", name, err)
			}
			compiledVs[name] = &compiledVar{config: v, pattern: re}
		}

		e.Resources, err = topologicalSortResources(e.Resources)
		if err != nil {
			return nil, fmt.Errorf("entitlement %q: %w", e.ID, err)
		}
		for j := range e.Resources {
			res := &e.Resources[j]
			res.Contexts, err = requiredContexts(*res)
			if err != nil {
				return nil, fmt.Errorf("resource %q: %w", res.Type, err)
			}
			values := []any{res.Config, res.ResourceID, res.OnRevoke.UpdateConfig}
			for _, c := range res.Contexts {
				values = append(values, c.Config)
			}
			if err := m.compile(values); err != nil {
				return nil, fmt.Errorf("resource %q: %w", res.Type, err)
			}
		}
		m.entitlements[i] = compiledEntitlement{
			config:             e,
			idPattern:          idPattern,
			compiledConditions: compiledConds,
			compiledVars:       compiledVs,
		}
	}
	return m, nil
}

func (m *Mapper) compile(value any) error {
	switch v := value.(type) {
	case string:
		if v == "" || m.templates[v] != nil {
			return nil
		}
		t, err := template.New("").Option("missingkey=error").Parse(v)
		if err != nil {
			return fmt.Errorf("invalid template: %w", err)
		}
		m.templates[v] = t
	case map[string]any:
		for _, item := range v {
			if err := m.compile(item); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := m.compile(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// Map finds the matching entitlement config and resolves the resource configuration.
// Returns multiple ResourceMappings when an entitlement defines multiple resources.
//
// Matching logic:
//   - ID pattern must match against grant.EntitlementID
//   - Named capture groups from the regex are available as template variables
//   - Conditions are evaluated after pattern matching
func (m *Mapper) Map(grant *pam.GrantEvent) ([]*ResourceMapping, error) {
	for _, ent := range m.entitlements {
		captures := make(map[string]string)

		idMatches := ent.idPattern.FindStringSubmatch(grant.EntitlementID)
		if idMatches == nil {
			continue
		}
		extractCaptures(ent.idPattern, idMatches, captures, "")

		if !m.evaluateConditions(ent.compiledConditions, grant) {
			continue
		}

		vars, err := m.extractVars(ent, grant)
		if err != nil {
			return nil, err
		}

		result := make([]*ResourceMapping, 0, len(ent.config.Resources))
		for _, res := range ent.config.Resources {
			resolvedConfig, err := m.resolveConfig(res.Config, grant, captures, vars)
			if err != nil {
				return nil, fmt.Errorf("failed to resolve config for entitlement: %w", err)
			}

			resolvedOnRevoke := res.OnRevoke
			if resolvedOnRevoke.Action == "update" && resolvedOnRevoke.UpdateConfig != nil {
				resolvedUpdateConfig, err := m.resolveConfig(resolvedOnRevoke.UpdateConfig, grant, captures, vars)
				if err != nil {
					return nil, fmt.Errorf("failed to resolve on_revoke config: %w", err)
				}
				resolvedOnRevoke.UpdateConfig = resolvedUpdateConfig
			}

			result = append(result, &ResourceMapping{
				Provider:     res.Provider,
				ResourceType: res.Type,
				ResourceID:   res.ID,
				Contexts:     res.Contexts,
				original:     res,
				idTemplate:   m.templates[res.ResourceID],
				Config:       resolvedConfig,
				OnRevoke:     resolvedOnRevoke,
				Captures:     captures,
				Vars:         vars,
			})
		}

		return result, nil
	}

	return nil, &ErrNoEntitlementFound{EntitlementID: grant.EntitlementID}
}

// extractCaptures extracts named and positional captures from regex matches.
// Named captures are stored as-is, positional captures are prefixed.
func extractCaptures(pattern *regexp.Regexp, matches []string, captures map[string]string, prefix string) {
	for i, name := range pattern.SubexpNames() {
		if i > 0 && name != "" && i < len(matches) {
			captures[name] = matches[i]
		}
	}
	for i, match := range matches {
		if i > 0 {
			captures[fmt.Sprintf("%s_%d", prefix, i)] = match
		}
	}
}

func (m *Mapper) ResolveContext(grant *pam.GrantEvent, mapping *ResourceMapping, ctx config.ContextDefinition, contexts map[string]map[string]any) (map[string]any, error) {
	return m.render(ctx.Config, &templateData{Grant: grant, Captures: mapping.Captures, Vars: mapping.Vars, Context: contexts})
}

func (m *Mapper) ResolveResource(grant *pam.GrantEvent, mapping *ResourceMapping, contexts, resources map[string]map[string]any) (map[string]any, error) {
	data := &templateData{Grant: grant, Captures: mapping.Captures, Vars: mapping.Vars, Context: contexts, Resource: resources}
	if update := mapping.original.OnRevoke.UpdateConfig; update != nil {
		resolved, err := m.render(update, data)
		if err != nil {
			return nil, fmt.Errorf("on_revoke: %w", err)
		}
		mapping.OnRevoke.UpdateConfig = resolved
	}
	return m.render(mapping.original.Config, data)
}

// extractVars extracts variables from grant fields using compiled patterns.
func (m *Mapper) extractVars(ent compiledEntitlement, grant *pam.GrantEvent) (map[string]string, error) {
	if len(ent.compiledVars) == 0 {
		return nil, nil
	}

	vars := make(map[string]string)
	for name, cv := range ent.compiledVars {
		source := cv.config.Source
		if source == "" {
			source = "justification"
		}

		fieldValue := getFieldValue(grant, source)
		matches := cv.pattern.FindStringSubmatch(fieldValue)
		if matches == nil {
			if cv.config.Required {
				return nil, fmt.Errorf("required var %q not found in %s (pattern: %s)", name, source, cv.config.Pattern)
			}
			continue
		}

		for i, gname := range cv.pattern.SubexpNames() {
			if gname == "value" && i < len(matches) {
				vars[name] = matches[i]
				break
			}
		}
	}

	return vars, nil
}

func (m *Mapper) resolveConfig(cfg map[string]any, grant *pam.GrantEvent, captures map[string]string, vars map[string]string) (map[string]any, error) {
	data := &templateData{
		Grant:    grant,
		Captures: captures,
		Vars:     vars,
		Context:  nil, // Context is not available at this stage
		Resource: nil, // Resource is not available at this stage
	}

	return m.render(cfg, data)
}

func (m *Mapper) render(cfg map[string]any, data *templateData) (map[string]any, error) {
	result := make(map[string]any, len(cfg))
	for key, value := range cfg {
		resolved, err := m.resolveValue(value, data)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve %q: %w", key, err)
		}
		result[key] = resolved
	}

	return result, nil
}

type templateData struct {
	Grant    *pam.GrantEvent
	Captures map[string]string
	Vars     map[string]string
	Context  map[string]map[string]any
	Resource map[string]map[string]any
}

func (m *Mapper) resolveValue(v any, data *templateData) (any, error) {
	switch val := v.(type) {
	case string:
		return m.resolveString(val, data)
	case map[string]any:
		result := make(map[string]any)
		for k, v := range val {
			resolved, err := m.resolveValue(v, data)
			if err != nil {
				return nil, err
			}
			result[k] = resolved
		}
		return result, nil
	case []any:
		result := make([]any, len(val))
		for i, v := range val {
			resolved, err := m.resolveValue(v, data)
			if err != nil {
				return nil, err
			}
			result[i] = resolved
		}
		return result, nil
	default:
		return v, nil
	}
}

func (m *Mapper) resolveString(s string, data *templateData) (string, error) {
	if !strings.Contains(s, "{{") {
		return s, nil
	}
	// Context and Resource are filled in after data sources / sibling resources
	// are read. Leave those templates intact during Map() so entitlements like
	// Atlas (project_id: "{{.Context.project.project_id}}") can match.
	if data.Context == nil && strings.Contains(s, ".Context.") {
		return s, nil
	}
	if data.Resource == nil && strings.Contains(s, ".Resource.") {
		return s, nil
	}

	tmpl := m.templates[s]
	if tmpl == nil {
		return "", fmt.Errorf("template was not compiled")
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		// Enhance error message for missing context/resource references
		enhancedErr := m.enhanceTemplateError(err, s, data)
		return "", enhancedErr
	}

	return buf.String(), nil
}

// enhanceTemplateError provides better error messages for template execution failures,
// especially for missing context or resource references.
func (m *Mapper) enhanceTemplateError(err error, template string, data *templateData) error {
	errMsg := err.Error()

	// Check if error is about missing Context field
	if matches := missingKeyPattern.FindStringSubmatch(errMsg); matches != nil {
		if len(matches) > 1 {
			missingKey := matches[1]

			// Check if it's a Context reference
			if strings.Contains(template, "{{.Context."+missingKey) {
				availableContexts := make([]string, 0, len(data.Context))
				for k := range data.Context {
					availableContexts = append(availableContexts, k)
				}
				if len(availableContexts) == 0 {
					return fmt.Errorf("template references context %q but no contexts are available: %s", missingKey, template)
				}
				return fmt.Errorf("template references unknown context %q, available contexts: %v, template: %s", missingKey, availableContexts, template)
			}

			// Check if it's a Resource reference
			if strings.Contains(template, "{{.Resource."+missingKey) {
				availableResources := make([]string, 0, len(data.Resource))
				for k := range data.Resource {
					availableResources = append(availableResources, k)
				}
				if len(availableResources) == 0 {
					return fmt.Errorf("template references resource %q but no resources are available: %s", missingKey, template)
				}
				return fmt.Errorf("template references unknown resource %q, available resources: %v, template: %s", missingKey, availableResources, template)
			}
		}
	}

	// Check for nil pointer dereference or field access on nil
	if nilReferencePattern.MatchString(errMsg) {
		return fmt.Errorf("template execution error (possible nil reference or missing field): %w, template: %s", err, template)
	}

	// Return original error with template context
	return fmt.Errorf("failed to execute template %q: %w", template, err)
}

// resourceIDTemplateData is the data structure available in resource_id templates.
type resourceIDTemplateData struct {
	ResourceConfig map[string]any
	Grant          *pam.GrantEvent
	Captures       map[string]string
	Vars           map[string]string
	Context        map[string]map[string]any
}

// ResolveResourceID evaluates the ResourceIDTemplate and returns the resource ID.
// Returns empty string if no template is defined.
func (rm *ResourceMapping) ResolveResourceID(grant *pam.GrantEvent) (string, error) {
	return rm.ResolveResourceIDWithContexts(grant, nil)
}

// ResolveResourceIDWithContexts evaluates the ResourceIDTemplate with context data and returns the resource ID.
// Returns empty string if no template is defined.
func (rm *ResourceMapping) ResolveResourceIDWithContexts(grant *pam.GrantEvent, contextData map[string]map[string]any) (string, error) {
	if rm.idTemplate == nil {
		return "", nil
	}

	data := &resourceIDTemplateData{
		ResourceConfig: rm.Config,
		Grant:          grant,
		Captures:       rm.Captures,
		Vars:           rm.Vars,
		Context:        contextData,
	}

	var buf bytes.Buffer
	if err := rm.idTemplate.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("failed to execute resource_id template: %w", err)
	}

	return buf.String(), nil
}

func (m *Mapper) evaluateConditions(conditions map[string]*compiledCondition, grant *pam.GrantEvent) bool {
	for field, cc := range conditions {
		value := getFieldValue(grant, field)
		if !evaluateCondition(cc, value) {
			return false
		}
	}
	return true
}

func getFieldValue(grant *pam.GrantEvent, field string) string {
	switch field {
	case "project":
		return grant.Project
	case "location":
		return grant.Location
	case "requester":
		return grant.Requester
	case "approver":
		return grant.Approver
	case "justification":
		return grant.Justification
	case "entitlement_id":
		return grant.EntitlementID
	case "grant_id":
		return grant.GrantID
	case "status":
		return string(grant.Status)
	default:
		return ""
	}
}

func evaluateCondition(cc *compiledCondition, value string) bool {
	cond := cc.condition

	if cond.Equals != "" {
		return value == cond.Equals
	}
	if cond.NotEquals != "" {
		return value != cond.NotEquals
	}
	if cc.regex != nil {
		return cc.regex.MatchString(value)
	}
	if len(cond.In) > 0 {
		return slices.Contains(cond.In, value)
	}
	if len(cond.NotIn) > 0 {
		return !slices.Contains(cond.NotIn, value)
	}

	return false
}
