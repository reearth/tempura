// Package server provides the HTTP server for Cloud Run.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/reearth/tempura/internal/handler"
	"github.com/reearth/tempura/internal/pam"
)

type Server struct {
	grantHandler  *handler.GrantHandler
	pubsubHandler *handler.PubSubHandler
	logger        *slog.Logger
	httpServer    *http.Server
	ready         atomic.Bool
	reconciling   atomic.Bool
}

// maxRequestBodySize limits the size of incoming request bodies to 1MB.
const maxRequestBodySize = 1 << 20

type Middleware func(http.Handler) http.Handler

type Config struct {
	DirectAPI    bool
	Port         int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

func DefaultConfig() Config {
	return Config{
		Port:        8080,
		ReadTimeout: 30 * time.Second,
		// Caps handler time: a response dropped here makes Pub/Sub redeliver an event that succeeded.
		WriteTimeout: 5 * time.Minute,
	}
}

func New(grantHandler *handler.GrantHandler, pubsubHandler *handler.PubSubHandler, cfg Config, logger *slog.Logger) *Server {
	s := &Server{
		grantHandler:  grantHandler,
		pubsubHandler: pubsubHandler,
		logger:        logger,
	}

	mux := http.NewServeMux()
	api := http.NewServeMux()
	if cfg.DirectAPI {
		api.HandleFunc("/api/grant", s.handleDirect)
		api.HandleFunc("/api/revoke", s.handleDirect)
	}
	api.HandleFunc("/api/pubsub", s.handlePubSub)
	api.HandleFunc("/api/reconcile", s.handleReconcile)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if !s.ready.Load() {
			http.Error(w, "Service unavailable", http.StatusServiceUnavailable)
			return
		}
		api.ServeHTTP(w, r)
	})
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/ready", s.handleReady)

	handler := s.chainMiddleware(mux,
		s.maxBytesMiddleware,
		s.jsonErrorMiddleware,
	)

	s.httpServer = &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.Port),
		Handler:      handler,
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
	}

	return s
}

func (s *Server) Run(ctx context.Context) error {
	s.logger.Info("starting server", "addr", s.httpServer.Addr)
	done := make(chan error, 1)
	go func() { done <- s.httpServer.ListenAndServe() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		s.SetReady(false)
		// Cloud Run allows ten seconds, including provider cleanup.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return s.Shutdown(shutdownCtx)
	}
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.Info("shutting down server")
	return s.httpServer.Shutdown(ctx)
}

type GrantRequest struct {
	Grant pam.GrantEvent `json:"grant"`
}

func (s *Server) handleDirect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req GrantRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	g := req.Grant
	grant := &pam.GrantEvent{Project: g.Project, Location: g.Location, EntitlementID: g.EntitlementID, GrantID: g.GrantID}
	if _, err := pam.ResourceName(grant); err != nil || grant.Location == "" {
		http.Error(w, "Invalid grant", http.StatusBadRequest)
		return
	}
	if err := s.grantHandler.Handle(r.Context(), grant); err != nil {
		s.logger.Error("failed to reconcile grant", "error", err, "grant_id", g.GrantID)
		http.Error(w, "Failed to process grant", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "success", "grant_id": g.GrantID})
}

func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.reconciling.CompareAndSwap(false, true) {
		http.Error(w, "Reconciliation in progress", http.StatusServiceUnavailable)
		return
	}
	defer s.reconciling.Store(false)
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	if err := s.grantHandler.Reconcile(ctx); err != nil {
		s.logger.Error("grant reconciliation failed", "error", err)
		http.Error(w, "Reconciliation failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handlePubSub(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var msg handler.PubSubMessage
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		s.logger.Error("failed to decode pubsub message", "error", err)
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	if err := s.pubsubHandler.HandlePush(ctx, &msg); err != nil {
		s.logger.Error("failed to handle pubsub message", "error", err, "message_id", msg.Message.MessageID)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if !s.ready.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("NOT READY"))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))
}

func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
	if ready {
		s.logger.Info("server is ready to accept requests")
	}
}

func (s *Server) chainMiddleware(handler http.Handler, middlewares ...Middleware) http.Handler {
	for _, middleware := range slices.Backward(middlewares) {
		handler = middleware(handler)
	}
	return handler
}

type errorResponseWriter struct {
	http.ResponseWriter
	statusCode   int
	headerCalled bool
	body         []byte
}

func (w *errorResponseWriter) WriteHeader(statusCode int) {
	w.statusCode = statusCode
	w.headerCalled = true
}

func (w *errorResponseWriter) Write(b []byte) (int, error) {
	if !w.headerCalled {
		w.statusCode = http.StatusOK
		w.headerCalled = true
	}

	if w.statusCode >= 400 {
		w.body = append(w.body, b...)
		return len(b), nil
	}

	return w.ResponseWriter.Write(b)
}

func (s *Server) maxBytesMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) jsonErrorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrapper := &errorResponseWriter{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}

		next.ServeHTTP(wrapper, r)

		if wrapper.statusCode >= 400 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(wrapper.statusCode)

			errorMsg := string(wrapper.body)
			if errorMsg == "" {
				errorMsg = http.StatusText(wrapper.statusCode)
			}

			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":  errorMsg,
				"status": wrapper.statusCode,
			})
		}
	})
}
