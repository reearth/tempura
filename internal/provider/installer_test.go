package provider

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reearth/tempura/internal/logging"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
)

func TestRequireHTTPS(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{name: "https ok", url: "https://registry.terraform.io/foo", wantErr: false},
		{name: "http rejected", url: "http://evil.example.com/foo", wantErr: true},
		{name: "ftp rejected", url: "ftp://example.com/foo", wantErr: true},
		{name: "garbage rejected", url: "://not a url", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := requireHTTPS(tt.url)
			if (err != nil) != tt.wantErr {
				t.Errorf("requireHTTPS(%q) error = %v, wantErr %v", tt.url, err, tt.wantErr)
			}
		})
	}
}

func TestShasumListed(t *testing.T) {
	doc := []byte(
		"aaaa1111  terraform-provider-foo_1.0.0_darwin_amd64.zip\n" +
			"bbbb2222  terraform-provider-foo_1.0.0_linux_amd64.zip\n")

	tests := []struct {
		name     string
		filename string
		shasum   string
		want     bool
	}{
		{name: "match", filename: "terraform-provider-foo_1.0.0_linux_amd64.zip", shasum: "bbbb2222", want: true},
		{name: "match case-insensitive", filename: "terraform-provider-foo_1.0.0_linux_amd64.zip", shasum: "BBBB2222", want: true},
		{name: "wrong sum for file", filename: "terraform-provider-foo_1.0.0_linux_amd64.zip", shasum: "aaaa1111", want: false},
		{name: "unknown file", filename: "terraform-provider-foo_1.0.0_windows_amd64.zip", shasum: "bbbb2222", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shasumListed(doc, tt.filename, tt.shasum); got != tt.want {
				t.Errorf("shasumListed() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestVerifyDetachedSignature(t *testing.T) {
	entity, err := openpgp.NewEntity("tempura test", "supply-chain test key", "test@example.com", nil)
	if err != nil {
		t.Fatalf("NewEntity() error = %v", err)
	}

	var pubBuf bytes.Buffer
	w, err := armor.Encode(&pubBuf, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatalf("armor.Encode() error = %v", err)
	}
	if err := entity.Serialize(w); err != nil {
		t.Fatalf("Serialize() error = %v", err)
	}
	w.Close()
	armoredPub := pubBuf.String()

	shasums := []byte("bbbb2222  terraform-provider-foo_1.0.0_linux_amd64.zip\n")

	var sigBuf bytes.Buffer
	if err := openpgp.DetachSign(&sigBuf, entity, bytes.NewReader(shasums), nil); err != nil {
		t.Fatalf("DetachSign() error = %v", err)
	}
	signature := sigBuf.Bytes()

	keys := []gpgPublicKey{{KeyID: "TEST", ASCIIArmor: armoredPub}}

	t.Run("valid signature verifies", func(t *testing.T) {
		if err := verifyDetachedSignature(shasums, signature, keys); err != nil {
			t.Errorf("expected valid signature, got error: %v", err)
		}
	})

	t.Run("tampered data fails", func(t *testing.T) {
		if err := verifyDetachedSignature([]byte("tampered shasums"), signature, keys); err == nil {
			t.Error("expected verification failure for tampered data")
		}
	})

	t.Run("no keys fails", func(t *testing.T) {
		if err := verifyDetachedSignature(shasums, signature, nil); err == nil {
			t.Error("expected verification failure with no keys")
		}
	})

	t.Run("unrelated key fails", func(t *testing.T) {
		other, err := openpgp.NewEntity("other", "", "other@example.com", nil)
		if err != nil {
			t.Fatalf("NewEntity() error = %v", err)
		}
		var otherPub bytes.Buffer
		ow, _ := armor.Encode(&otherPub, openpgp.PublicKeyType, nil)
		_ = other.Serialize(ow)
		ow.Close()

		if err := verifyDetachedSignature(shasums, signature, []gpgPublicKey{{ASCIIArmor: otherPub.String()}}); err == nil {
			t.Error("expected verification failure with an unrelated key")
		}
	})
}

func TestDiscoverRegistryURL(t *testing.T) {
	tests := []struct {
		name        string
		providersV1 string
		want        string
		wantErr     bool
	}{
		{name: "relative path resolves against the https host", providersV1: "/v1/providers/"},
		{name: "absolute https URL is accepted", providersV1: "https://registry.example.com/v1/providers/", want: "https://registry.example.com"},
		{name: "absolute http URL is rejected", providersV1: "http://registry.example.com/v1/providers/", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(serviceDiscoveryResponse{ProvidersV1: tt.providersV1})
			}))
			t.Cleanup(srv.Close)

			host := strings.TrimPrefix(srv.URL, "https://")
			i := NewInstaller(t.TempDir(), logging.NewNullLogger())
			i.httpClient = srv.Client()

			got, err := i.discoverRegistryURL(t.Context(), host)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("discoverRegistryURL() = %q, want error", got)
				}
				if _, cached := i.cachedRegistryURL(host); cached {
					t.Error("a rejected registry URL must not be cached")
				}
				return
			}
			if err != nil {
				t.Fatalf("discoverRegistryURL() error = %v", err)
			}
			want := tt.want
			if want == "" {
				want = srv.URL
			}
			if got != want {
				t.Errorf("discoverRegistryURL() = %q, want %q", got, want)
			}
		})
	}
}

func writeProviderZip(t *testing.T, entryName string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "provider.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	zw := zip.NewWriter(f)
	// Stored (uncompressed) so a test can corrupt the payload at a known offset.
	w, err := zw.CreateHeader(&zip.FileHeader{Name: entryName, Method: zip.Store})
	if err != nil {
		t.Fatalf("CreateHeader() error = %v", err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close() error = %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	return path
}

func TestExtractBinary(t *testing.T) {
	content := bytes.Repeat([]byte("provider-binary "), 64)

	tests := []struct {
		name      string
		entryName string
		corrupt   bool
		wantErr   bool
	}{
		{name: "provider binary is extracted and executable", entryName: "terraform-provider-foo_v1.0.0_x5"},
		{name: "archive without a provider binary fails", entryName: "README.md", wantErr: true},
		{name: "corrupt archive leaves nothing at the destination", entryName: "terraform-provider-foo_v1.0.0_x5", corrupt: true, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			zipPath := writeProviderZip(t, tt.entryName, content)
			if tt.corrupt {
				data, err := os.ReadFile(zipPath)
				if err != nil {
					t.Fatalf("ReadFile() error = %v", err)
				}
				idx := bytes.Index(data, content)
				if idx < 0 {
					t.Fatal("payload not found in archive")
				}
				data[idx+len(content)-1] ^= 0xff
				if err := os.WriteFile(zipPath, data, 0o600); err != nil {
					t.Fatalf("WriteFile() error = %v", err)
				}
			}

			pluginDir := t.TempDir()
			destPath := filepath.Join(pluginDir, "terraform-provider-foo_v1.0.0")
			i := NewInstaller(pluginDir, logging.NewNullLogger())

			err := i.extractBinary(zipPath, destPath)
			if (err != nil) != tt.wantErr {
				t.Fatalf("extractBinary() error = %v, wantErr %v", err, tt.wantErr)
			}

			entries, readErr := os.ReadDir(pluginDir)
			if readErr != nil {
				t.Fatalf("ReadDir() error = %v", readErr)
			}

			if tt.wantErr {
				if len(entries) != 0 {
					t.Errorf("plugin dir should be empty after a failed extraction, got %d entries", len(entries))
				}
				return
			}

			if len(entries) != 1 {
				t.Errorf("plugin dir should hold only the plugin, got %d entries", len(entries))
			}
			got, err := os.ReadFile(destPath)
			if err != nil {
				t.Fatalf("ReadFile() error = %v", err)
			}
			if !bytes.Equal(got, content) {
				t.Error("extracted binary does not match the archive content")
			}
			info, err := os.Stat(destPath)
			if err != nil {
				t.Fatalf("Stat() error = %v", err)
			}
			if info.Mode().Perm()&0o100 == 0 {
				t.Errorf("extracted binary is not executable: %v", info.Mode())
			}
		})
	}
}
