package provider

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/logging"
)

func providerArchive(t *testing.T, name string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("terraform-provider-" + name + "_v1.0.0_x5")
	if err != nil {
		t.Fatalf("zip Create() error = %v", err)
	}
	if _, err := w.Write([]byte("binary of " + name)); err != nil {
		t.Fatalf("zip Write() error = %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close() error = %v", err)
	}
	return buf.Bytes()
}

// Each download waits until every archive is requested, so sequential installs would hang.
func blockingRegistry(t *testing.T, names []string) *httptest.Server {
	t.Helper()

	archives := make(map[string][]byte, len(names))
	for _, name := range names {
		archives[name] = providerArchive(t, name)
	}

	var (
		mu         sync.Mutex
		started    int
		allStarted = make(chan struct{})
	)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/providers/acme/{name}/versions", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"versions":[{"version":"1.0.0","platforms":[{"os":%q,"arch":%q}]}]}`, runtime.GOOS, runtime.GOARCH)
	})
	mux.HandleFunc("GET /v1/providers/acme/{name}/{version}/download/{os}/{arch}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		sum := sha256.Sum256(archives[name])
		base := "https://" + r.Host
		_ = json.NewEncoder(w).Encode(registryDownloadResponse{
			Filename:    name + ".zip",
			DownloadURL: base + "/archives/" + name,
			ShasumsURL:  base + "/shasums/" + name,
			Shasum:      hex.EncodeToString(sum[:]),
		})
	})
	mux.HandleFunc("GET /shasums/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		sum := sha256.Sum256(archives[name])
		fmt.Fprintf(w, "%s  %s.zip\n", hex.EncodeToString(sum[:]), name)
	})
	mux.HandleFunc("GET /archives/{name}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		started++
		if started == len(names) {
			close(allStarted)
		}
		mu.Unlock()

		select {
		case <-allStarted:
			_, _ = w.Write(archives[r.PathValue("name")])
		case <-time.After(10 * time.Second):
			http.Error(w, "the other downloads never started", http.StatusServiceUnavailable)
		}
	})

	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestInstaller_EnsurePlugins_InstallsInParallel(t *testing.T) {
	names := []string{"alpha", "beta", "gamma"}
	srv := blockingRegistry(t, names)
	host := strings.TrimPrefix(srv.URL, "https://")

	pluginDir := t.TempDir()
	i := NewInstaller(pluginDir, logging.NewNullLogger())
	i.httpClient = srv.Client()

	providers := make([]config.ProviderConfig, 0, len(names)+1)
	for _, name := range names {
		providers = append(providers, config.ProviderConfig{Name: name, Source: host + "/acme/" + name, Version: "1.0.0"})
	}
	// An alias of an already listed provider must not be installed twice.
	providers = append(providers, config.ProviderConfig{Name: "alpha", Alias: "second", Source: host + "/acme/alpha", Version: "1.0.0"})

	if err := i.EnsurePlugins(t.Context(), providers); err != nil {
		t.Fatalf("EnsurePlugins() error = %v", err)
	}

	for _, name := range names {
		got, err := os.ReadFile(filepath.Join(pluginDir, pluginBinaryName(host+"/acme/"+name, "1.0.0")))
		if err != nil {
			t.Errorf("plugin %s not installed: %v", name, err)
			continue
		}
		if want := "binary of " + name; string(got) != want {
			t.Errorf("plugin %s content = %q, want %q", name, got, want)
		}
	}

	entries, err := os.ReadDir(pluginDir)
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != len(names) {
		t.Errorf("plugin dir has %d entries, want %d", len(entries), len(names))
	}
}

func TestInstaller_EnsurePlugins_ReportsFailedInstall(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "https://")

	i := NewInstaller(t.TempDir(), logging.NewNullLogger())
	i.httpClient = srv.Client()

	err := i.EnsurePlugins(t.Context(), []config.ProviderConfig{
		{Name: "alpha", Source: host + "/acme/alpha", Version: "1.0.0"},
		{Name: "beta", Source: host + "/acme/beta", Version: "1.0.0"},
	})
	if err == nil {
		t.Fatal("EnsurePlugins() should fail when the registry has no such provider")
	}
}
