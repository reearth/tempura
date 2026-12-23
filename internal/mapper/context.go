package mapper

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/reearth/tempura/internal/config"
)

var (
	contextDependencyPattern  = regexp.MustCompile(`\{\{\s*\.Context\.(\w+)`)
	resourceDependencyPattern = regexp.MustCompile(`\{\{\s*\.Resource\.(\w+)`)
)

// detectContextDependencies finds which contexts are referenced in a config value.
func detectContextDependencies(value any) []string {
	var deps []string
	depSet := make(map[string]bool)

	var scan func(v any)
	scan = func(v any) {
		switch val := v.(type) {
		case string:
			// Find all {{.Context.<id>...}} references
			matches := contextDependencyPattern.FindAllStringSubmatch(val, -1)
			for _, match := range matches {
				if len(match) > 1 {
					depSet[match[1]] = true
				}
			}
		case map[string]any:
			for _, v := range val {
				scan(v)
			}
		case []any:
			for _, v := range val {
				scan(v)
			}
		}
	}

	scan(value)

	for dep := range depSet {
		deps = append(deps, dep)
	}
	return deps
}

// topologicalSortContexts sorts contexts based on their dependencies using Kahn's algorithm.
// Returns error if there's a circular dependency.
func topologicalSortContexts(contexts []config.ContextDefinition) ([]config.ContextDefinition, error) {
	if len(contexts) == 0 {
		return nil, nil
	}

	// Build dependency graph
	contextMap := make(map[string]config.ContextDefinition)
	dependencies := make(map[string][]string) // id -> list of ids it depends on
	inDegree := make(map[string]int)

	// Initialize all contexts with 0 in-degree
	for _, ctx := range contexts {
		contextMap[ctx.ID] = ctx
		inDegree[ctx.ID] = 0
	}

	// Build dependency graph and calculate in-degrees
	for _, ctx := range contexts {
		deps := detectContextDependencies(ctx.Config)
		dependencies[ctx.ID] = deps
		// ctx depends on deps, so ctx has incoming edges from deps
		inDegree[ctx.ID] += len(deps)
	}

	// Validate that all dependencies exist
	for id, deps := range dependencies {
		for _, dep := range deps {
			if _, exists := contextMap[dep]; !exists {
				return nil, fmt.Errorf("context %q references unknown context %q", id, dep)
			}
		}
	}

	// Kahn's algorithm for topological sort
	// Initialize queue in original order for stable sorting
	var queue []string
	for _, ctx := range contexts {
		if inDegree[ctx.ID] == 0 {
			queue = append(queue, ctx.ID)
		}
	}

	var sorted []config.ContextDefinition
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		sorted = append(sorted, contextMap[current])

		// For each context that depends on 'current', reduce its in-degree
		for id, deps := range dependencies {
			if slices.Contains(deps, current) {
				inDegree[id]--
				if inDegree[id] == 0 {
					queue = append(queue, id)
				}
			}
		}
	}

	// Check for circular dependencies
	if len(sorted) != len(contexts) {
		// Find the circular dependency
		var remaining []string
		for id := range contextMap {
			found := false
			for _, ctx := range sorted {
				if ctx.ID == id {
					found = true
					break
				}
			}
			if !found {
				remaining = append(remaining, id)
			}
		}
		return nil, fmt.Errorf("circular dependency detected in contexts: %s", strings.Join(remaining, ", "))
	}

	return sorted, nil
}

func requiredContexts(res config.ResourceDefinition) ([]config.ContextDefinition, error) {
	sorted, err := topologicalSortContexts(res.Contexts)
	if err != nil {
		return nil, err
	}
	needed := make(map[string]bool)
	for _, id := range detectContextDependencies([]any{res.Config, res.OnRevoke.UpdateConfig}) {
		needed[id] = true
	}
	for _, c := range slices.Backward(sorted) {
		if needed[c.ID] {
			for _, dep := range detectContextDependencies(c.Config) {
				needed[dep] = true
			}
		}
	}
	return slices.DeleteFunc(sorted, func(c config.ContextDefinition) bool { return !needed[c.ID] }), nil
}

// detectResourceDependencies finds which resources are referenced in a config value or resource_id.
func detectResourceDependencies(value any) []string {
	var deps []string
	depSet := make(map[string]bool)

	var scan func(v any)
	scan = func(v any) {
		switch val := v.(type) {
		case string:
			// Find all {{.Resource.<id>...}} references
			matches := resourceDependencyPattern.FindAllStringSubmatch(val, -1)
			for _, match := range matches {
				if len(match) > 1 {
					depSet[match[1]] = true
				}
			}
		case map[string]any:
			for _, v := range val {
				scan(v)
			}
		case []any:
			for _, v := range val {
				scan(v)
			}
		}
	}

	scan(value)

	for dep := range depSet {
		deps = append(deps, dep)
	}
	return deps
}

// topologicalSortResources sorts resources based on their dependencies using Kahn's algorithm.
// Returns error if there's a circular dependency.
func topologicalSortResources(resources []config.ResourceDefinition) ([]config.ResourceDefinition, error) {
	if len(resources) == 0 {
		return nil, nil
	}

	// Build dependency graph
	resourceMap := make(map[string]config.ResourceDefinition)
	resourcesByIndex := make(map[int]config.ResourceDefinition) // Track resources without IDs by index
	dependencies := make(map[string][]string)                   // id -> list of ids it depends on
	inDegree := make(map[string]int)

	// Build maps and assign temporary IDs to resources without IDs
	for i, res := range resources {
		id := res.ID
		if id == "" {
			// Assign a temporary ID for resources without an ID
			id = fmt.Sprintf("__resource_%d", i)
			res.ID = id // Temporarily set ID for processing
		}
		resourceMap[id] = res
		resourcesByIndex[i] = res
		inDegree[id] = 0
	}

	// Build dependency graph and calculate in-degrees
	for _, res := range resourceMap {
		var allDeps []string

		// Check dependencies in config
		allDeps = append(allDeps, detectResourceDependencies(res.Config)...)

		// Check dependencies in resource_id
		if res.ResourceID != "" {
			allDeps = append(allDeps, detectResourceDependencies(res.ResourceID)...)
		}

		// Check dependencies in on_revoke update_config
		if res.OnRevoke.Action == "update" && res.OnRevoke.UpdateConfig != nil {
			allDeps = append(allDeps, detectResourceDependencies(res.OnRevoke.UpdateConfig)...)
		}

		slices.Sort(allDeps)
		allDeps = slices.Compact(allDeps)
		dependencies[res.ID] = allDeps
		inDegree[res.ID] += len(allDeps)
	}

	// Validate that all dependencies exist
	for id, deps := range dependencies {
		for _, dep := range deps {
			if _, exists := resourceMap[dep]; !exists {
				return nil, fmt.Errorf("resource %q references unknown resource %q", id, dep)
			}
		}
	}

	// Kahn's algorithm for topological sort
	// Initialize queue in original order for stable sorting
	var queue []string
	for i := range resources {
		res := resourcesByIndex[i]
		if inDegree[res.ID] == 0 {
			queue = append(queue, res.ID)
		}
	}

	var sorted []config.ResourceDefinition
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		sorted = append(sorted, resourceMap[current])

		// For each resource that depends on 'current', reduce its in-degree
		for id, deps := range dependencies {
			if slices.Contains(deps, current) {
				inDegree[id]--
				if inDegree[id] == 0 {
					queue = append(queue, id)
				}
			}
		}
	}

	// Check for circular dependencies
	if len(sorted) != len(resourceMap) {
		// Find the circular dependency
		var remaining []string
		for id := range resourceMap {
			found := false
			for _, res := range sorted {
				if res.ID == id {
					found = true
					break
				}
			}
			if !found {
				remaining = append(remaining, id)
			}
		}
		return nil, fmt.Errorf("circular dependency detected in resources: %s", strings.Join(remaining, ", "))
	}

	// Restore original IDs (remove temporary IDs)
	for i, res := range sorted {
		if strings.HasPrefix(res.ID, "__resource_") {
			res.ID = "" // Clear temporary ID
			sorted[i] = res
		}
	}

	return sorted, nil
}
