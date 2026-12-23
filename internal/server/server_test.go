package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/reearth/tempura/internal/handler"
	"github.com/reearth/tempura/internal/logging"
	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/store"
)

func TestServer_DefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Port != 8080 {
		t.Errorf("Port = %d, want 8080", cfg.Port)
	}
	if cfg.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", cfg.ReadTimeout)
	}
	if cfg.WriteTimeout != 5*time.Minute {
		t.Errorf("WriteTimeout = %v, want 5m", cfg.WriteTimeout)
	}
}

func TestServer_handleHealth(t *testing.T) {
	logger := logging.NewNullLogger()
	srv := New(nil, nil, DefaultConfig(), logger)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	w := httptest.NewRecorder()

	srv.handleHealth(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if w.Body.String() != "OK" {
		t.Errorf("body = %q, want OK", w.Body.String())
	}
}

func TestServer_handleReady(t *testing.T) {
	logger := logging.NewNullLogger()
	srv := New(nil, nil, DefaultConfig(), logger)

	t.Run("not ready", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ready", nil)
		w := httptest.NewRecorder()

		srv.handleReady(w, req)

		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
		if w.Body.String() != "NOT READY" {
			t.Errorf("body = %q, want NOT READY", w.Body.String())
		}
	})

	t.Run("ready", func(t *testing.T) {
		srv.SetReady(true)

		req := httptest.NewRequest(http.MethodGet, "/ready", nil)
		w := httptest.NewRecorder()

		srv.handleReady(w, req)

		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
		}
		if w.Body.String() != "OK" {
			t.Errorf("body = %q, want OK", w.Body.String())
		}
	})
}

func TestServer_handlePubSub_MethodNotAllowed(t *testing.T) {
	logger := logging.NewNullLogger()
	srv := New(nil, nil, DefaultConfig(), logger)

	req := httptest.NewRequest(http.MethodGet, "/api/pubsub", nil)
	w := httptest.NewRecorder()

	srv.handlePubSub(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
}

func TestServer_handlePubSub_BadRequest(t *testing.T) {
	logger := logging.NewNullLogger()
	srv := New(nil, nil, DefaultConfig(), logger)

	req := httptest.NewRequest(http.MethodPost, "/api/pubsub", bytes.NewReader([]byte("invalid json")))
	w := httptest.NewRecorder()

	srv.handlePubSub(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestGrantRequest_JSONSerialization(t *testing.T) {
	req := GrantRequest{
		Grant: pam.GrantEvent{
			GrantID:       "grant-123",
			EntitlementID: "test-admin",
			Requester:     "user@example.com",
			Status:        pam.GrantStatusApproved,
		},
	}

	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var decoded GrantRequest
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if decoded.Grant.GrantID != req.Grant.GrantID {
		t.Errorf("GrantID = %q, want %q", decoded.Grant.GrantID, req.Grant.GrantID)
	}
}

func TestServer_Shutdown(t *testing.T) {
	logger := logging.NewNullLogger()
	cfg := DefaultConfig()
	cfg.Port = 0 // Use random available port
	srv := New(nil, nil, cfg, logger)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := srv.Shutdown(ctx)
	if err != nil {
		t.Errorf("Shutdown() error = %v", err)
	}
}

func TestServer_Routes(t *testing.T) {
	logger := logging.NewNullLogger()
	cfg := DefaultConfig()
	srv := New(nil, nil, cfg, logger)
	srv.SetReady(true)

	tests := []struct {
		path   string
		method string
		want   int
	}{
		{"/health", http.MethodGet, http.StatusOK},
		{"/ready", http.MethodGet, http.StatusOK},
		{"/api/grant", http.MethodPost, http.StatusNotFound},
		{"/api/revoke", http.MethodPost, http.StatusNotFound},
		{"/api/pubsub", http.MethodGet, http.StatusMethodNotAllowed},
		{"/api/reconcile", http.MethodGet, http.StatusMethodNotAllowed},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			w := httptest.NewRecorder()

			srv.httpServer.Handler.ServeHTTP(w, req)

			if w.Code != tt.want {
				t.Errorf("status = %d, want %d", w.Code, tt.want)
			}
		})
	}
}

func TestAPINotReadyDuringPluginInstallation(t *testing.T) {
	s := New(nil, nil, DefaultConfig(), logging.NewNullLogger())
	for _, path := range []string{"/api/pubsub", "/api/grant", "/api/revoke", "/api/reconcile"} {
		w := httptest.NewRecorder()
		s.httpServer.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s status %d", path, w.Code)
		}
	}
}

type pendingReader struct{ name string }

func (r *pendingReader) GetGrant(_ context.Context, name string) (*pam.GrantEvent, error) {
	r.name = name
	return &pam.GrantEvent{Status: pam.GrantStatusApprovalAwaited, Name: name}, nil
}

func TestDirectEndpointsUseLivePAM(t *testing.T) {
	for _, path := range []string{"/api/grant", "/api/revoke"} {
		t.Run(path, func(t *testing.T) {
			logger := logging.NewNullLogger()
			reader := &pendingReader{}
			h := handler.NewGrantHandler(nil, nil, nil, logger, reader)
			srv := New(h, nil, Config{DirectAPI: true}, logger)
			srv.SetReady(true)
			for _, tt := range []struct {
				method, body string
				want         int
			}{
				{http.MethodGet, "", 405},
				{http.MethodPost, "invalid", 400},
				{http.MethodPost, "{}", 400},
				{http.MethodPost, `{"grant":{"project":"demo","location":"global","entitlementId":"role","grantId":"abc","state":"ACTIVE"}}`, 200},
			} {
				w := httptest.NewRecorder()
				srv.httpServer.Handler.ServeHTTP(w, httptest.NewRequest(tt.method, path, bytes.NewBufferString(tt.body)))
				if w.Code != tt.want {
					t.Errorf("status %d, want %d", w.Code, tt.want)
				}
			}
			if reader.name != "projects/demo/locations/global/entitlements/role/grants/abc" {
				t.Errorf("PAM read %q", reader.name)
			}
		})
	}
}

func TestRunDrainsInFlightRequest(t *testing.T) {
	s := New(nil, nil, DefaultConfig(), logging.NewNullLogger())
	s.httpServer.Addr = "127.0.0.1:0"
	listening := make(chan string, 1)
	s.httpServer.BaseContext = func(l net.Listener) context.Context {
		listening <- l.Addr().String()
		return context.Background()
	}
	started, release, draining := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.httpServer.RegisterOnShutdown(func() { close(draining) })
	s.httpServer.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	var addr string
	select {
	case addr = <-listening:
	case err := <-done:
		t.Fatal(err)
	}
	request := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + addr)
		if err == nil {
			resp.Body.Close()
		}
		request <- err
	}()
	select {
	case <-started:
	case err := <-request:
		t.Fatal(err)
	}
	cancel()
	<-draining
	select {
	case err := <-done:
		close(release)
		t.Fatalf("server exited before request completed: %v", err)
	default:
	}
	close(release)
	if err := <-request; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestReconcileUsesStoredGrantsOnly(t *testing.T) {
	logger := logging.NewNullLogger()
	reader := &pendingReader{}
	h := handler.NewGrantHandler(nil, nil, store.NewMemoryStore(), logger, reader)
	srv := New(h, nil, DefaultConfig(), logger)
	srv.SetReady(true)
	for _, tt := range []struct {
		busy bool
		want int
	}{{true, http.StatusServiceUnavailable}, {false, http.StatusOK}} {
		srv.reconciling.Store(tt.busy)
		req := httptest.NewRequest(http.MethodPost, "/api/reconcile", bytes.NewBufferString(`{"grant":{"project":"demo","location":"global","entitlementId":"role","grantId":"abc"}}`))
		w := httptest.NewRecorder()
		srv.httpServer.Handler.ServeHTTP(w, req)
		if w.Code != tt.want || reader.name != "" {
			t.Fatalf("status=%d lookup=%q", w.Code, reader.name)
		}
	}
}

func TestReconcileHidesFailureDetails(t *testing.T) {
	logger := logging.NewNullLogger()
	h := handler.NewGrantHandler(nil, nil, store.NewMemoryStore(), logger, nil)
	srv := New(h, nil, DefaultConfig(), logger)
	srv.SetReady(true)
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/reconcile", nil))
	if w.Code != http.StatusInternalServerError || bytes.Contains(w.Body.Bytes(), []byte("PAM")) {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
}
