package store

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testGCS(t testing.TB, transport transportFunc) *GCSStore {
	t.Helper()
	client, err := storage.NewClient(t.Context(), option.WithHTTPClient(&http.Client{Transport: transport}), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return &GCSStore{client: client, bucket: "test-bucket"}
}

func BenchmarkSaveSmallGrant(b *testing.B) {
	s := testGCS(b, func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"generation":"1"}`)), Request: r}, nil
	})
	state := testState("one")
	state.Resources = []ResourceState{{ResourceID: "demo", Attributes: map[string]any{"data": strings.Repeat("a", 700)}}}
	b.ReportAllocs()
	for b.Loop() {
		if err := s.SaveGrantState(b.Context(), state); err != nil {
			b.Fatal(err)
		}
	}
}

func TestSmallStateUsesRetryableUpload(t *testing.T) {
	var attempts int
	s := testGCS(t, func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(string(data), "retry-grant") {
			t.Error("missing grant data")
		}
		attempts++
		code := http.StatusOK
		if attempts == 1 {
			code = http.StatusServiceUnavailable
		}
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"generation":"2"}`)), Request: r}, nil
	})
	if err := s.SaveGrantState(t.Context(), testState("retry-grant")); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d", attempts)
	}
}

func TestGenerationConflictNeverAdoptsAnotherWriter(t *testing.T) {
	var conditions []string
	s := testGCS(t, func(r *http.Request) (*http.Response, error) {
		conditions = append(conditions, r.URL.Query().Get("ifGenerationMatch"))
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, r.Body)
			r.Body.Close()
		}
		return &http.Response{StatusCode: http.StatusPreconditionFailed, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":{"code":412,"message":"conflict"}}`)), Request: r}, nil
	})
	state := testState("one")
	for _, gen := range []int64{0, 42} {
		state.Generation = gen
		if err := s.SaveGrantState(t.Context(), state); !errors.Is(err, ErrConflict) {
			t.Fatalf("save: %v", err)
		}
	}
	if err := s.DeleteGrantState(t.Context(), testKey(t, "one"), 42); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete: %v", err)
	}
	if got := strings.Join(conditions, ","); got != "0,42,42" {
		t.Fatalf("conditions = %s", got)
	}
}

func TestRecoveryLockUsesConditionalCreateAndRelease(t *testing.T) {
	var calls []string
	s := testGCS(t, func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, r.Body)
			r.Body.Close()
		}
		calls = append(calls, r.Method+":"+r.URL.Query().Get("ifGenerationMatch"))
		code, body := http.StatusOK, `{"generation":"42"}`
		if r.Method == http.MethodGet {
			code, body = http.StatusNotFound, `{"error":{"code":404}}`
		}
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	release, err := s.LockRecovery(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, ","); got != "GET:,POST:0,DELETE:42" {
		t.Fatal(got)
	}
}

func TestListGrantsSkipsReceiptsAndUnrelatedObjects(t *testing.T) {
	s := testGCS(t, func(r *http.Request) (*http.Response, error) {
		body := `{"items":[{"name":"test/projects/p/locations/global/entitlements/e/grants/done.json","metadata":{"phase":"revoked"}},{"name":"test/.recovery.json"},{"name":"test/projects/p/locations/global/entitlements/e/grants/open.json"}]}`
		if r.URL.Query().Get("prefix") == "test/" {
			fields := r.URL.Query().Get("fields")
			if !strings.Contains(fields, "name") || !strings.Contains(fields, "metadata") {
				t.Errorf("list fields=%q", fields)
			}
		} else {
			if !strings.HasSuffix(r.URL.Path, "/grants/open.json") {
				t.Errorf("unexpected request: %s", r.URL)
			}
			body = `{"GrantID":"open","EntitlementID":"e","Location":"global","Project":"p"}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Goog-Generation": {"72"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	s.prefix = "test"
	got, err := s.ListGrants(t.Context())
	if err != nil || len(got) != 1 || got[0].GrantID != "open" || got[0].Generation != 72 {
		t.Fatalf("got %+v: %v", got, err)
	}
}

func TestListGrantsReturnsReadableStatesAlongsideError(t *testing.T) {
	s := testGCS(t, func(r *http.Request) (*http.Response, error) {
		body := `{"items":[{"name":"projects/p/locations/global/entitlements/e/grants/invalid.json"},{"name":"projects/p/locations/global/entitlements/e/grants/valid.json"}]}`
		if strings.HasSuffix(r.URL.Path, ".json") {
			body = `{"GrantID":"valid","EntitlementID":"e","Location":"global","Project":"p"}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Goog-Generation": {"1"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	got, err := s.ListGrants(t.Context())
	if err == nil || len(got) != 1 || got[0].GrantID != "valid" {
		t.Fatalf("got %+v: %v", got, err)
	}
}
