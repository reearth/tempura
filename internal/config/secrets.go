package config

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	secretmanager "cloud.google.com/go/secretmanager/apiv1"
	"cloud.google.com/go/secretmanager/apiv1/secretmanagerpb"
	"golang.org/x/sync/errgroup"
	"google.golang.org/api/option"
)

var (
	// secretPattern matches both global and regional secrets:
	// Global: ${secret:projects/PROJECT_ID/secrets/SECRET_NAME/versions/VERSION}
	// Regional: ${secret:projects/PROJECT_ID/locations/LOCATION/secrets/SECRET_NAME/versions/VERSION}
	secretPattern = regexp.MustCompile(`\$\{secret:(projects/[^/]+/(?:locations/[^/]+/)?secrets/[^/]+/versions/[^}]+)\}`)

	// regionalSecretPattern extracts the location from a regional secret path
	regionalSecretPattern = regexp.MustCompile(`^projects/[^/]+/locations/([^/]+)/secrets/`)
)

const secretConcurrency = 8

// expandSecrets expands ${secret:...} references in the input string.
// It replaces secret references with actual values from Google Cloud Secret Manager.
// Supports both global and regional secrets:
//   - Global: ${secret:projects/PROJECT_ID/secrets/SECRET_NAME/versions/VERSION}
//   - Regional: ${secret:projects/PROJECT_ID/locations/LOCATION/secrets/SECRET_NAME/versions/VERSION}
func expandSecrets(ctx context.Context, input string) (string, error) {
	clients := &secretClients{ctx: ctx}
	defer clients.Close()

	return expandSecretsWith(ctx, input, clients.access)
}

func expandSecretsWith(ctx context.Context, input string, access func(ctx context.Context, name string) (string, error)) (string, error) {
	var names []string
	seen := make(map[string]bool)
	for _, match := range secretPattern.FindAllStringSubmatch(input, -1) {
		if name := match[1]; !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return input, nil
	}

	values := make([]string, len(names))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(secretConcurrency)
	for i, name := range names {
		g.Go(func() error {
			value, err := access(gctx, name)
			if err != nil {
				return err
			}
			values[i] = value
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return "", err
	}

	byName := make(map[string]string, len(names))
	for i, name := range names {
		byName[name] = values[i]
	}

	return secretPattern.ReplaceAllStringFunc(input, func(match string) string {
		return byName[extractSecretName(match)]
	}), nil
}

type secretClients struct {
	// Not a per-read context: a client must outlive the read that created it.
	ctx context.Context

	mu sync.Mutex
	// "" is the global endpoint.
	byLocation map[string]*secretmanager.Client
}

func (c *secretClients) client(location string) (*secretmanager.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if client, ok := c.byLocation[location]; ok {
		return client, nil
	}

	var (
		client *secretmanager.Client
		err    error
	)
	if location != "" {
		endpoint := fmt.Sprintf("secretmanager.%s.rep.googleapis.com:443", location)
		client, err = secretmanager.NewClient(c.ctx, option.WithEndpoint(endpoint))
		if err != nil {
			return nil, fmt.Errorf("failed to create regional Secret Manager client for location %s: %w", location, err)
		}
	} else {
		client, err = secretmanager.NewClient(c.ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to create Secret Manager client: %w", err)
		}
	}

	if c.byLocation == nil {
		c.byLocation = make(map[string]*secretmanager.Client)
	}
	c.byLocation[location] = client
	return client, nil
}

func (c *secretClients) access(ctx context.Context, secretName string) (string, error) {
	client, err := c.client(extractLocation(secretName))
	if err != nil {
		return "", err
	}

	resp, err := client.AccessSecretVersion(ctx, &secretmanagerpb.AccessSecretVersionRequest{
		Name: secretName,
	})
	if err != nil {
		return "", fmt.Errorf("failed to access secret %s: %w", secretName, err)
	}

	return string(resp.Payload.Data), nil
}

func (c *secretClients) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, client := range c.byLocation {
		client.Close()
	}
}

// extractSecretName extracts the secret resource name from a ${secret:...} reference.
// Example: ${secret:projects/my-project/secrets/my-secret/versions/latest} -> projects/my-project/secrets/my-secret/versions/latest
func extractSecretName(ref string) string {
	ref = strings.TrimPrefix(ref, "${secret:")
	ref = strings.TrimSuffix(ref, "}")
	return ref
}

// extractLocation extracts the location from a regional secret path.
// Returns empty string if this is a global secret.
// Example: projects/my-project/locations/us-central1/secrets/my-secret/versions/latest -> us-central1
func extractLocation(secretName string) string {
	matches := regionalSecretPattern.FindStringSubmatch(secretName)
	if len(matches) >= 2 {
		return matches[1]
	}
	return ""
}
