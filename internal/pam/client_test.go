package pam

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResourceName(t *testing.T) {
	tests := []struct {
		name    string
		grant   *GrantEvent
		want    string
		wantErr bool
	}{
		{
			name: "full path",
			grant: &GrantEvent{
				Project:       "tempura-prod",
				Location:      "global",
				EntitlementID: "mongodbatlas-read",
				GrantID:       "grant-123",
			},
			want: "projects/tempura-prod/locations/global/entitlements/mongodbatlas-read/grants/grant-123",
		},
		{
			name: "defaults location to global",
			grant: &GrantEvent{
				Project:       "tempura-prod",
				EntitlementID: "mongodbatlas-read",
				GrantID:       "grant-123",
			},
			want: "projects/tempura-prod/locations/global/entitlements/mongodbatlas-read/grants/grant-123",
		},
		{
			name:    "missing grant id",
			grant:   &GrantEvent{Project: "p", EntitlementID: "e"},
			wantErr: true,
		},
		{
			name: "uses the project from the lookup key",
			grant: &GrantEvent{
				Name:          "projects/tempura-prod/locations/global/entitlements/e/grants/g",
				Project:       "123456789012",
				Location:      "global",
				EntitlementID: "e",
				GrantID:       "g",
			},
			want: "projects/123456789012/locations/global/entitlements/e/grants/g",
		},
		{
			name: "ignores a name for a different entitlement",
			grant: &GrantEvent{
				Name:          "projects/p/locations/global/entitlements/other/grants/g",
				Project:       "p",
				Location:      "global",
				EntitlementID: "e",
				GrantID:       "g",
			},
			want: "projects/p/locations/global/entitlements/e/grants/g",
		},
		{
			name: "ignores a name for a different grant",
			grant: &GrantEvent{
				Name:          "projects/p/locations/global/entitlements/e/grants/other",
				Project:       "p",
				Location:      "global",
				EntitlementID: "e",
				GrantID:       "g",
			},
			want: "projects/p/locations/global/entitlements/e/grants/g",
		},
		{
			name: "ignores a name for a different location",
			grant: &GrantEvent{
				Name:          "projects/p/locations/us-central1/entitlements/e/grants/g",
				Project:       "p",
				Location:      "global",
				EntitlementID: "e",
				GrantID:       "g",
			},
			want: "projects/p/locations/global/entitlements/e/grants/g",
		},
		{
			name: "ignores a longer name that only ends with the grant path",
			grant: &GrantEvent{
				Name:          "projects/p/locations/global/entitlements/other/grants/x/locations/global/entitlements/e/grants/g",
				Project:       "p",
				Location:      "global",
				EntitlementID: "e",
				GrantID:       "g",
			},
			want: "projects/p/locations/global/entitlements/e/grants/g",
		},
		{
			name: "name alone is not enough without path fields",
			grant: &GrantEvent{
				Name: "projects/p/locations/global/entitlements/e/grants/g",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResourceName(tt.grant)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ResourceName: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClient_GetGrant(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantStatus GrantStatus
		wantErr    error
	}{
		{
			name:       "active",
			status:     http.StatusOK,
			body:       `{"name":"projects/p/locations/global/entitlements/e/grants/g","requester":"user@example.com","state":"ACTIVE","justification":{"unstructuredJustification":"Test"}}`,
			wantStatus: GrantStatusActive,
		},
		{
			name:       "ended",
			status:     http.StatusOK,
			body:       `{"name":"projects/123/locations/global/entitlements/e/grants/g","state":"ENDED"}`,
			wantStatus: GrantStatusEnded,
		},
		{
			name: "different parent", status: http.StatusOK,
			body: `{"name":"projects/other/locations/global/entitlements/e/grants/g","state":"ACTIVE"}`, wantErr: errors.New("mismatched project"),
		}, {
			name: "missing name", status: http.StatusOK, body: `{"state":"ENDED"}`, wantErr: errors.New("missing name"),
		}, {
			name:    "not found",
			status:  http.StatusNotFound,
			body:    `{"error":{"code":404}}`,
			wantErr: ErrNotFound,
		},
		{
			name:    "forbidden is not treated as ended",
			status:  http.StatusForbidden,
			body:    `{"error":{"code":403,"message":"permission denied"}}`,
			wantErr: errors.New("HTTP 403"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/projects/p/locations/global/entitlements/e/grants/g" {
					t.Errorf("path = %s", r.URL.Path)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(srv.Close)

			c := &Client{HTTP: srv.Client(), Endpoint: srv.URL + "/"}
			got, err := c.GetGrant(t.Context(), "projects/p/locations/global/entitlements/e/grants/g")
			if tt.wantErr != nil {
				if err == nil {
					t.Fatal("expected error")
				}
				if errors.Is(tt.wantErr, ErrNotFound) && !errors.Is(err, ErrNotFound) {
					t.Errorf("err = %v, want ErrNotFound", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetGrant: %v", err)
			}
			if got.Status != tt.wantStatus {
				t.Errorf("Status = %q, want %q", got.Status, tt.wantStatus)
			}
		})
	}
}

func TestClient_GetGrant_RejectsInvalidName(t *testing.T) {
	tests := []struct {
		name      string
		grantName string
	}{
		{name: "empty", grantName: ""},
		{name: "not a grant", grantName: "projects/p/locations/global/entitlements/e"},
		{name: "extra segments", grantName: "projects/p/locations/global/entitlements/e/grants/g/extra"},
		{name: "parent traversal", grantName: "projects/p/locations/global/entitlements/e/grants/.."},
		{name: "query string", grantName: "projects/p/locations/global/entitlements/e/grants/g?fields=name"},
		{name: "fragment", grantName: "projects/p/locations/global/entitlements/e/grants/g#x"},
		{name: "escaped slash", grantName: "projects/p/locations/global/entitlements/e/grants/g%2Fx"},
		{name: "unknown parent", grantName: "billingAccounts/p/locations/global/entitlements/e/grants/g"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				_, _ = w.Write([]byte(`{"state":"ACTIVE"}`))
			}))
			t.Cleanup(srv.Close)

			c := &Client{HTTP: srv.Client(), Endpoint: srv.URL + "/"}
			if _, err := c.GetGrant(t.Context(), tt.grantName); err == nil {
				t.Error("expected error for invalid grant name")
			}
			if called {
				t.Error("an invalid grant name must not reach the PAM API")
			}
		})
	}
}

func TestClient_GetGrant_UsesContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := &Client{HTTP: http.DefaultClient, Endpoint: "http://127.0.0.1:1/"}
	_, err := c.GetGrant(ctx, "projects/p/locations/global/entitlements/e/grants/g")
	if err == nil {
		t.Fatal("expected error from canceled context")
	}
}
