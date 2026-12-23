package pam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// ErrNotFound is returned when PAM has no grant at the requested name.
var ErrNotFound = errors.New("pam grant not found")

// GrantReader fetches the current grant from PAM. Audit logs are a point-in-time
// snapshot and can be redelivered after the grant has already ended.
type GrantReader interface {
	GetGrant(ctx context.Context, name string) (*GrantEvent, error)
}

// Client is a REST client for Privileged Access Manager GetGrant.
type Client struct {
	HTTP     *http.Client
	Endpoint string
}

const defaultEndpoint = "https://privilegedaccessmanager.googleapis.com/v1/"

const requestTimeout = 30 * time.Second

const nameSegment = `[A-Za-z0-9][A-Za-z0-9._:-]*`

var grantNamePattern = regexp.MustCompile(`^(?:projects|folders|organizations)/` + nameSegment +
	`/locations/` + nameSegment + `/entitlements/` + nameSegment + `/grants/` + nameSegment + `$`)

// NewClient uses Application Default Credentials.
func NewClient(ctx context.Context) (*Client, error) {
	ts, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return nil, fmt.Errorf("pam token source: %w", err)
	}
	httpClient := oauth2.NewClient(ctx, ts)
	httpClient.Timeout = requestTimeout
	return &Client{
		HTTP:     httpClient,
		Endpoint: defaultEndpoint,
	}, nil
}

// ResourceName is the PAM resource name for GetGrant.
// Format: projects/{project}/locations/{location}/entitlements/{entitlement}/grants/{grant}
func ResourceName(g *GrantEvent) (string, error) {
	if g == nil {
		return "", fmt.Errorf("grant is nil")
	}
	location := g.Location
	if location == "" {
		location = "global"
	}
	if g.Project == "" || g.EntitlementID == "" || g.GrantID == "" {
		return "", fmt.Errorf("grant is missing project, entitlement, or grant id")
	}
	parent := "projects/" + g.Project
	if strings.HasPrefix(g.Project, "folders/") || strings.HasPrefix(g.Project, "organizations/") {
		parent = g.Project
	}
	name := fmt.Sprintf("%s/locations/%s/entitlements/%s/grants/%s", parent, location, g.EntitlementID, g.GrantID)
	if !grantNamePattern.MatchString(name) {
		return "", fmt.Errorf("invalid PAM resource name")
	}
	return name, nil
}

func (c *Client) GetGrant(ctx context.Context, name string) (*GrantEvent, error) {
	if c == nil || c.HTTP == nil {
		return nil, fmt.Errorf("pam client is not configured")
	}
	if !grantNamePattern.MatchString(name) {
		return nil, fmt.Errorf("pam get grant: invalid grant name %q", name)
	}
	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	if !strings.HasSuffix(endpoint, "/") {
		endpoint += "/"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+name, nil)
	if err != nil {
		return nil, fmt.Errorf("pam get grant request: %w", err)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("pam get grant: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("pam get grant read: %w", err)
	}

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("pam get grant: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var grant GrantEvent
	if err := json.Unmarshal(body, &grant); err != nil {
		return nil, fmt.Errorf("pam get grant decode: %w", err)
	}
	if !grantNamePattern.MatchString(grant.Name) {
		return nil, fmt.Errorf("pam get grant: missing or invalid response name")
	}
	requested, returned := strings.Split(name, "/"), strings.Split(grant.Name, "/")
	// PAM may return a project number for a lookup by ID, or vice versa.
	projectAlias := requested[0] == "projects" && isNumber(requested[1]) != isNumber(returned[1])
	if requested[0] != returned[0] || (requested[1] != returned[1] && !projectAlias) || !slices.Equal(requested[2:], returned[2:]) {
		return nil, fmt.Errorf("pam get grant: response name mismatch")
	}
	return &grant, nil
}

func isNumber(s string) bool {
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}
