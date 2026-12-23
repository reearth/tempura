package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/reearth/tempura/internal/config"
)

const (
	demoBinaryName = "terraform-provider-demo_v1.0.0"
	demoBinary     = "provider-binary"
	// Computed independently of dirhash: base64(sha256("<sha256 of demoBinary>  <demoBinaryName>\n")).
	demoDirHash = "h1:LDzfdAUmQYZyDCHdxAi68A96CoOkEidnhydrh414a14="
)

func writeLockFile(t *testing.T, content string) string {
	t.Helper()
	// Not named *.hcl: a mounted lock file can have any name.
	path := filepath.Join(t.TempDir(), "lock")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	return path
}

func lockEntry(address, version string, hashes ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "provider %q {\n  version     = %q\n  constraints = %q\n  hashes = [\n", address, version, version)
	for _, h := range hashes {
		fmt.Fprintf(&b, "    %q,\n", h)
	}
	b.WriteString("  ]\n}\n")
	return b.String()
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestLoadLockFile(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    map[string]string
		wantErr string
	}{
		{
			name: "terraform generated file",
			content: "# This file is maintained automatically by \"terraform init\".\n\n" +
				lockEntry("registry.terraform.io/hashicorp/null", "3.2.4", "h1:abc=", "zh:00ff") +
				lockEntry("registry.terraform.io/mongodb/mongodbatlas", "2.12.0", "zh:11ee"),
			want: map[string]string{
				"registry.terraform.io/hashicorp/null":       "3.2.4",
				"registry.terraform.io/mongodb/mongodbatlas": "2.12.0",
			},
		},
		{
			name:    "entry without hashes",
			content: "provider \"registry.terraform.io/hashicorp/null\" {\n  version = \"3.2.4\"\n}\n",
			want:    map[string]string{"registry.terraform.io/hashicorp/null": "3.2.4"},
		},
		{
			name:    "no providers",
			content: "# empty\n",
			want:    map[string]string{},
		},
		{
			name:    "malformed HCL",
			content: "provider \"registry.terraform.io/hashicorp/null\" {\n  version = \n",
			wantErr: "failed to parse lock file",
		},
		{
			name:    "missing version",
			content: "provider \"registry.terraform.io/hashicorp/null\" {\n  hashes = []\n}\n",
			wantErr: "failed to parse lock file",
		},
		{
			name:    "invalid version",
			content: lockEntry("registry.terraform.io/hashicorp/null", "latest"),
			wantErr: "invalid version",
		},
		{
			name: "provider listed twice",
			content: lockEntry("registry.terraform.io/hashicorp/null", "3.2.4") +
				lockEntry("registry.terraform.io/hashicorp/null", "3.2.3"),
			wantErr: "listed more than once",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lock, err := LoadLockFile(writeLockFile(t, tt.content))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("LoadLockFile() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadLockFile() error = %v", err)
			}
			if len(lock.providers) != len(tt.want) {
				t.Fatalf("got %d providers, want %d", len(lock.providers), len(tt.want))
			}
			for address, version := range tt.want {
				if got := lock.providers[address].version; got != version {
					t.Errorf("provider %s version = %q, want %q", address, got, version)
				}
			}
		})
	}
}

func TestLoadLockFile_MissingFile(t *testing.T) {
	_, err := LoadLockFile(filepath.Join(t.TempDir(), "absent"))
	if err == nil || !strings.Contains(err.Error(), "failed to read lock file") {
		t.Fatalf("LoadLockFile() error = %v, want a read error", err)
	}
}

func TestLockFile_Pin(t *testing.T) {
	lock, err := LoadLockFile(writeLockFile(t,
		lockEntry("registry.terraform.io/mongodb/mongodbatlas", "2.12.0", "zh:00")+
			lockEntry("registry.example.com/acme/demo", "1.4.2", "zh:00"),
	))
	if err != nil {
		t.Fatalf("LoadLockFile() error = %v", err)
	}

	tests := []struct {
		name     string
		provider config.ProviderConfig
		want     string
		wantErr  string
	}{
		{
			name:     "version omitted in the configuration",
			provider: config.ProviderConfig{Name: "atlas", Source: "mongodb/mongodbatlas"},
			want:     "2.12.0",
		},
		{
			name:     "exact version equal to the locked one",
			provider: config.ProviderConfig{Name: "atlas", Source: "mongodb/mongodbatlas", Version: "2.12.0"},
			want:     "2.12.0",
		},
		{
			name:     "constraint satisfied by the locked version",
			provider: config.ProviderConfig{Name: "atlas", Source: "mongodb/mongodbatlas", Version: "~> 2.10"},
			want:     "2.12.0",
		},
		{
			name:     "source with an explicit default registry host",
			provider: config.ProviderConfig{Name: "atlas", Source: "registry.terraform.io/MongoDB/mongodbatlas"},
			want:     "2.12.0",
		},
		{
			name:     "provider from another registry",
			provider: config.ProviderConfig{Name: "demo", Source: "registry.example.com/acme/demo", Version: ">= 1.0"},
			want:     "1.4.2",
		},
		{
			name:     "exact version different from the locked one",
			provider: config.ProviderConfig{Name: "atlas", Source: "mongodb/mongodbatlas", Version: "2.11.0"},
			wantErr:  "does not satisfy version \"2.11.0\"",
		},
		{
			name:     "constraint not satisfied by the locked version",
			provider: config.ProviderConfig{Name: "atlas", Source: "mongodb/mongodbatlas", Version: "~> 3.0"},
			wantErr:  "does not satisfy version \"~> 3.0\"",
		},
		{
			name:     "provider missing from the lock file",
			provider: config.ProviderConfig{Name: "github", Source: "integrations/github", Version: "6.9.0"},
			wantErr:  "registry.terraform.io/integrations/github is not in the lock file",
		},
		{
			name:     "same name on another registry is a different provider",
			provider: config.ProviderConfig{Name: "demo", Source: "acme/demo"},
			wantErr:  "registry.terraform.io/acme/demo is not in the lock file",
		},
		{
			name:     "invalid constraint",
			provider: config.ProviderConfig{Name: "atlas", Source: "mongodb/mongodbatlas", Version: "not-a-version"},
			wantErr:  "invalid version constraint",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			original := tt.provider
			pinned, err := lock.Pin([]config.ProviderConfig{tt.provider})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Pin() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Pin() error = %v", err)
			}
			if pinned[0].Version != tt.want {
				t.Errorf("pinned version = %q, want %q", pinned[0].Version, tt.want)
			}
			if tt.provider.Version != original.Version {
				t.Errorf("Pin() changed its input: version = %q, want %q", tt.provider.Version, original.Version)
			}
		})
	}
}

func TestLockFile_VerifyArchive(t *testing.T) {
	archive := writeProviderZip(t, demoBinaryName, []byte(demoBinary))
	archiveSum := fileSHA256(t, archive)
	otherSum := strings.Repeat("0", 64)
	const address = "registry.terraform.io/acme/demo"

	tests := []struct {
		name    string
		hashes  []string
		version string
		wantErr string
	}{
		{name: "archive hash matches", hashes: []string{"zh:" + otherSum, "zh:" + archiveSum}},
		{name: "archive hash matches in upper case", hashes: []string{"zh:" + strings.ToUpper(archiveSum)}},
		{name: "content hash matches", hashes: []string{"zh:" + otherSum, demoDirHash}},
		{name: "only a content hash is locked", hashes: []string{demoDirHash}},
		{
			name:    "no hash matches",
			hashes:  []string{"zh:" + otherSum, "h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},
			wantErr: "matches none of the 2 hashes",
		},
		{
			name:    "no hashes are locked",
			wantErr: "no zh: or h1: hash",
		},
		{
			name:    "only hashes of an unknown scheme are locked",
			hashes:  []string{"h9:" + archiveSum},
			wantErr: "no zh: or h1: hash",
		},
		{
			name:    "version is not the locked one",
			hashes:  []string{"zh:" + archiveSum},
			version: "1.0.1",
			wantErr: "is not the locked version 1.0.0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lock, err := LoadLockFile(writeLockFile(t, lockEntry(address, "1.0.0", tt.hashes...)))
			if err != nil {
				t.Fatalf("LoadLockFile() error = %v", err)
			}
			version := tt.version
			if version == "" {
				version = "1.0.0"
			}

			err = lock.verifyArchive("acme/demo", version, archive, archiveSum)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("verifyArchive() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("verifyArchive() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func fakeRegistry(t *testing.T) (host string, archiveSum string, client *http.Client, url string) {
	t.Helper()
	archive, err := os.ReadFile(writeProviderZip(t, demoBinaryName, []byte(demoBinary)))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	sum := sha256.Sum256(archive)
	archiveSum = hex.EncodeToString(sum[:])
	const filename = "terraform-provider-demo_1.0.0.zip"

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/providers/acme/demo/versions":
			_ = json.NewEncoder(w).Encode(map[string]any{"versions": []map[string]any{{
				"version":   "1.0.0",
				"platforms": []map[string]string{{"os": runtime.GOOS, "arch": runtime.GOARCH}},
			}}})
		case fmt.Sprintf("/v1/providers/acme/demo/1.0.0/download/%s/%s", runtime.GOOS, runtime.GOARCH):
			_ = json.NewEncoder(w).Encode(map[string]string{
				"filename":     filename,
				"download_url": srv.URL + "/archive",
				"shasums_url":  srv.URL + "/shasums",
				"shasum":       archiveSum,
			})
		case "/archive":
			_, _ = w.Write(archive)
		case "/shasums":
			fmt.Fprintf(w, "%s  %s\n", archiveSum, filename)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return "registry.test", archiveSum, srv.Client(), srv.URL
}

func TestInstaller_EnsurePlugins_LockFile(t *testing.T) {
	host, archiveSum, client, registryURL := fakeRegistry(t)
	source := host + "/acme/demo"
	address := host + "/acme/demo"
	providers := []config.ProviderConfig{{Name: "demo", Source: source, Version: "1.0.0"}}

	tests := []struct {
		name         string
		lock         string
		preinstalled string
		wantBinary   string
		wantErr      string
	}{
		{
			name:       "archive matches the lock file",
			lock:       lockEntry(address, "1.0.0", "zh:"+archiveSum),
			wantBinary: demoBinary,
		},
		{
			name:    "archive does not match the lock file",
			lock:    lockEntry(address, "1.0.0", "zh:"+strings.Repeat("0", 64)),
			wantErr: "lock file verification failed",
		},
		{
			name:         "binary already on disk is replaced by a verified one",
			lock:         lockEntry(address, "1.0.0", "zh:"+archiveSum),
			preinstalled: "unverified",
			wantBinary:   demoBinary,
		},
		{
			name:         "binary already on disk is removed when verification fails",
			lock:         lockEntry(address, "1.0.0", "zh:"+strings.Repeat("0", 64)),
			preinstalled: "unverified",
			wantErr:      "lock file verification failed",
		},
		{
			name:         "binary already on disk is kept without a lock file",
			preinstalled: "unverified",
			wantBinary:   "unverified",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pluginDir := t.TempDir()
			binaryPath := filepath.Join(pluginDir, pluginBinaryName(source, "1.0.0"))
			if tt.preinstalled != "" {
				if err := os.WriteFile(binaryPath, []byte(tt.preinstalled), 0o755); err != nil {
					t.Fatalf("WriteFile() error = %v", err)
				}
			}

			installer := NewInstaller(pluginDir, slog.New(slog.NewTextHandler(io.Discard, nil)))
			installer.httpClient = client
			installer.storeRegistryURL(host, registryURL)
			if tt.lock != "" {
				lock, err := LoadLockFile(writeLockFile(t, tt.lock))
				if err != nil {
					t.Fatalf("LoadLockFile() error = %v", err)
				}
				installer.SetLockFile(lock)
			}

			err := installer.EnsurePlugins(t.Context(), providers)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("EnsurePlugins() error = %v, want it to contain %q", err, tt.wantErr)
				}
				if _, statErr := os.Stat(binaryPath); !os.IsNotExist(statErr) {
					t.Errorf("plugin binary exists after failed verification (stat error = %v)", statErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("EnsurePlugins() error = %v", err)
			}
			got, err := os.ReadFile(binaryPath)
			if err != nil {
				t.Fatalf("ReadFile() error = %v", err)
			}
			if string(got) != tt.wantBinary {
				t.Errorf("plugin binary = %q, want %q", got, tt.wantBinary)
			}
		})
	}
}

func TestPluginSourceIsolation(t *testing.T) {
	dir := t.TempDir()
	factory := NewGRPCProviderFactory(dir, slog.Default())
	for _, name := range []string{"terraform-provider-demo", pluginBinaryName("other/demo", "1.0.0"), pluginBinaryName("registry.test/acme/demo", "1.0.0")} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := factory.findPlugin("acme/demo", "1.0.0"); err == nil {
		t.Fatal("accepted a plugin from a different source")
	}
	if pluginKey("acme/demo", "1.0.0") != pluginKey("registry.terraform.io/acme/demo", "1.0.0") {
		t.Fatal("default registry aliases must share a plugin")
	}
}

func TestLockedInstallSkipsVersionListAndRedundantHash(t *testing.T) {
	lock, err := LoadLockFile(writeLockFile(t, lockEntry("registry.test/acme/demo", "1.0.0", demoDirHash, "zh:"+strings.Repeat("a", 64))))
	if err != nil {
		t.Fatal(err)
	}
	i := NewInstaller(t.TempDir(), slog.Default())
	i.SetLockFile(lock)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	const source = "registry.test/acme/demo"
	if got, err := i.resolveVersion(ctx, source, "1.0.0"); err != nil || got != "1.0.0" {
		t.Fatalf("resolve pinned version: %q, %v", got, err)
	}
	if err := lock.verifyArchive(source, "1.0.0", "", strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
}
