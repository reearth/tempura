package provider

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"golang.org/x/sync/errgroup"

	"github.com/hashicorp/go-version"
	"github.com/reearth/tempura/internal/config"
)

// maxMetadataDownloadBytes bounds the size of SHASUMS/signature metadata fetches.
const maxMetadataDownloadBytes = 16 << 20

const defaultRegistryHost = "registry.terraform.io"

// Kept low: on Cloud Run each downloaded archive is held in memory until it is extracted.
const installConcurrency = 4

type Installer struct {
	pluginDir     string
	httpClient    *http.Client
	logger        *slog.Logger
	cacheMu       sync.Mutex
	registryCache map[string]string
	lock          *LockFile
}

func NewInstaller(pluginDir string, logger *slog.Logger) *Installer {
	return &Installer{
		pluginDir: pluginDir,
		httpClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
		logger:        logger,
		registryCache: make(map[string]string),
	}
}

func (i *Installer) SetLockFile(lock *LockFile) {
	i.lock = lock
}

type providerSource struct {
	Host      string
	Namespace string
	Name      string
}

func parseProviderSource(source string) providerSource {
	parts := strings.Split(source, "/")

	switch len(parts) {
	case 2:
		return providerSource{
			Host:      defaultRegistryHost,
			Namespace: parts[0],
			Name:      parts[1],
		}
	case 3:
		return providerSource{
			Host:      parts[0],
			Namespace: parts[1],
			Name:      parts[2],
		}
	default:
		return providerSource{
			Host:      defaultRegistryHost,
			Namespace: parts[0],
			Name:      strings.Join(parts[1:], "/"),
		}
	}
}

type serviceDiscoveryResponse struct {
	ProvidersV1 string `json:"providers.v1"`
}

func (i *Installer) cachedRegistryURL(host string) (string, bool) {
	i.cacheMu.Lock()
	defer i.cacheMu.Unlock()
	v, ok := i.registryCache[host]
	return v, ok
}

func (i *Installer) storeRegistryURL(host, url string) {
	i.cacheMu.Lock()
	defer i.cacheMu.Unlock()
	i.registryCache[host] = url
}

func (i *Installer) discoverRegistryURL(ctx context.Context, host string) (string, error) {
	if cached, ok := i.cachedRegistryURL(host); ok {
		return cached, nil
	}

	if host == defaultRegistryHost {
		url := "https://" + defaultRegistryHost
		i.storeRegistryURL(host, url)
		return url, nil
	}

	discoveryURL := fmt.Sprintf("https://%s/.well-known/terraform.json", host)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return "", err
	}

	resp, err := i.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("service discovery request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		url := "https://" + host
		i.storeRegistryURL(host, url)
		return url, nil
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("service discovery returned status %d", resp.StatusCode)
	}

	var discovery serviceDiscoveryResponse
	if err := json.NewDecoder(resp.Body).Decode(&discovery); err != nil {
		return "", fmt.Errorf("failed to decode service discovery response: %w", err)
	}

	if discovery.ProvidersV1 != "" {
		baseURL := strings.TrimSuffix(discovery.ProvidersV1, "/")
		baseURL = strings.TrimSuffix(baseURL, "/v1/providers")
		baseURL = strings.TrimSuffix(baseURL, "/v1/providers/")
		if !strings.HasPrefix(baseURL, "http") {
			baseURL = "https://" + host + baseURL
		}
		if err := requireHTTPS(baseURL); err != nil {
			return "", fmt.Errorf("registry URL from service discovery rejected: %w", err)
		}
		i.storeRegistryURL(host, baseURL)
		return baseURL, nil
	}

	url := "https://" + host
	i.storeRegistryURL(host, url)
	return url, nil
}

type PluginRequirement struct {
	Name              string
	Source            string
	VersionConstraint string
	ResolvedVersion   string
}

type installedPlugin struct {
	source  string
	version *version.Version
	path    string
}

func (i *Installer) EnsurePlugins(ctx context.Context, providers []config.ProviderConfig) error {
	if err := os.MkdirAll(i.pluginDir, 0755); err != nil {
		return fmt.Errorf("failed to create plugin directory: %w", err)
	}

	requirements, err := i.buildRequirements(ctx, providers)
	if err != nil {
		return fmt.Errorf("failed to build requirements: %w", err)
	}

	installed, err := i.listInstalled()
	if err != nil {
		return fmt.Errorf("failed to list installed plugins: %w", err)
	}

	requiredPlugins := make(map[string]PluginRequirement)
	for _, req := range requirements {
		key := pluginKey(req.Source, req.ResolvedVersion)
		requiredPlugins[key] = req
	}

	for key, plugin := range installed {
		if _, needed := requiredPlugins[key]; !needed {
			i.logger.Info("removing unused plugin", "plugin", key, "path", plugin.path)
			if err := os.Remove(plugin.path); err != nil {
				i.logger.Warn("failed to remove unused plugin", "plugin", key, "error", err)
			}
		}
	}

	toInstall := make(map[string]PluginRequirement)
	for key, req := range requiredPlugins {
		if plugin, exists := installed[key]; exists {
			if i.lock == nil {
				i.logger.Debug("plugin already installed", "plugin", key)
				continue
			}
			// A binary on disk cannot be checked against the lock file's archive hashes.
			if err := os.Remove(plugin.path); err != nil {
				return fmt.Errorf("failed to remove unverified plugin %s: %w", key, err)
			}
		}
		toInstall[key] = req
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(installConcurrency)
	for key, req := range toInstall {
		g.Go(func() error {
			i.logger.Info("installing plugin", "source", req.Source, "version", req.ResolvedVersion, "constraint", req.VersionConstraint)
			if err := i.installPlugin(gctx, req); err != nil {
				return fmt.Errorf("failed to install plugin %s: %w", key, err)
			}
			return nil
		})
	}

	return g.Wait()
}

func (i *Installer) buildRequirements(ctx context.Context, providers []config.ProviderConfig) ([]PluginRequirement, error) {
	seen := make(map[string]bool)
	var unique []config.ProviderConfig
	for _, cfg := range providers {
		sourceKey := cfg.Source + ":" + cfg.Version
		if seen[sourceKey] {
			continue
		}
		seen[sourceKey] = true
		unique = append(unique, cfg)
	}

	reqs := make([]PluginRequirement, len(unique))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(installConcurrency)
	for idx, cfg := range unique {
		g.Go(func() error {
			resolvedVersion, err := i.resolveVersion(gctx, cfg.Source, cfg.Version)
			if err != nil {
				return fmt.Errorf("failed to resolve version for %s: %w", cfg.Key(), err)
			}

			reqs[idx] = PluginRequirement{
				Name:              cfg.Key(),
				Source:            cfg.Source,
				VersionConstraint: cfg.Version,
				ResolvedVersion:   resolvedVersion,
			}

			i.logger.Info("resolved version constraint",
				"provider", cfg.Key(),
				"constraint", cfg.Version,
				"resolved", resolvedVersion,
			)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	return reqs, nil
}

func (i *Installer) resolveVersion(ctx context.Context, source, constraint string) (string, error) {
	if i.lock != nil {
		locked, err := i.lock.lookup(source)
		if err != nil {
			return "", err
		}
		if constraint != locked.version {
			return "", fmt.Errorf("expected pinned version %s for %s", locked.version, source)
		}
		return locked.version, nil
	}
	constraints, err := version.NewConstraint(constraint)
	if err != nil {
		v, verr := version.NewVersion(constraint)
		if verr != nil {
			return "", fmt.Errorf("invalid version constraint %q: %w", constraint, err)
		}
		return v.String(), nil
	}

	availableVersions, err := i.fetchAvailableVersions(ctx, source)
	if err != nil {
		return "", fmt.Errorf("failed to fetch available versions: %w", err)
	}

	var matchingVersions []*version.Version
	for _, v := range availableVersions {
		if constraints.Check(v) {
			matchingVersions = append(matchingVersions, v)
		}
	}

	if len(matchingVersions) == 0 {
		return "", fmt.Errorf("no version found matching constraint %q for %s", constraint, source)
	}

	sort.Sort(version.Collection(matchingVersions))
	bestVersion := matchingVersions[len(matchingVersions)-1]

	return bestVersion.String(), nil
}

type registryVersionsResponse struct {
	Versions []struct {
		Version   string `json:"version"`
		Platforms []struct {
			OS   string `json:"os"`
			Arch string `json:"arch"`
		} `json:"platforms"`
	} `json:"versions"`
}

func (i *Installer) fetchAvailableVersions(ctx context.Context, source string) ([]*version.Version, error) {
	src := parseProviderSource(source)

	registryURL, err := i.discoverRegistryURL(ctx, src.Host)
	if err != nil {
		return nil, fmt.Errorf("failed to discover registry URL: %w", err)
	}

	url := fmt.Sprintf("%s/v1/providers/%s/%s/versions", registryURL, src.Namespace, src.Name)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := i.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry returned status %d", resp.StatusCode)
	}

	var versionsResp registryVersionsResponse
	if err := json.NewDecoder(resp.Body).Decode(&versionsResp); err != nil {
		return nil, fmt.Errorf("failed to decode versions response: %w", err)
	}

	osName := runtime.GOOS
	arch := runtime.GOARCH

	var versions []*version.Version
	for _, v := range versionsResp.Versions {
		supported := false
		for _, p := range v.Platforms {
			if p.OS == osName && p.Arch == arch {
				supported = true
				break
			}
		}
		if !supported {
			continue
		}

		parsedVersion, err := version.NewVersion(v.Version)
		if err != nil {
			i.logger.Warn("failed to parse version", "version", v.Version, "error", err)
			continue
		}
		versions = append(versions, parsedVersion)
	}

	return versions, nil
}

func pluginKey(source, ver string) string {
	return fmt.Sprintf("%x_v%s", sha256.Sum256([]byte(lockAddress(source))), ver)
}

func pluginBinaryName(source, ver string) string {
	return "terraform-provider-" + pluginKey(source, ver)
}

func (i *Installer) listInstalled() (map[string]installedPlugin, error) {
	result := make(map[string]installedPlugin)

	entries, err := os.ReadDir(i.pluginDir)
	if err != nil {
		if os.IsNotExist(err) {
			return result, nil
		}
		return nil, err
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		if !strings.HasPrefix(name, "terraform-provider-") {
			continue
		}

		trimmed := strings.TrimPrefix(name, "terraform-provider-")

		parts := strings.SplitN(trimmed, "_v", 2)
		if len(parts) != 2 {
			continue
		}

		providerName := parts[0]
		versionStr := parts[1]

		v, err := version.NewVersion(versionStr)
		if err != nil {
			i.logger.Warn("failed to parse installed plugin version", "plugin", name, "error", err)
			continue
		}

		key := fmt.Sprintf("%s_v%s", providerName, versionStr)
		result[key] = installedPlugin{
			source:  providerName,
			version: v,
			path:    filepath.Join(i.pluginDir, name),
		}
	}

	return result, nil
}

func (i *Installer) installPlugin(ctx context.Context, req PluginRequirement) error {
	info, err := i.getDownloadInfo(ctx, req.Source, req.ResolvedVersion)
	if err != nil {
		return fmt.Errorf("failed to get download info: %w", err)
	}

	// The binary is executed as a credential-holding subprocess, so verify it first.
	if err := requireHTTPS(info.DownloadURL); err != nil {
		return fmt.Errorf("provider download URL rejected: %w", err)
	}
	if info.Shasum == "" {
		return fmt.Errorf("registry did not provide a checksum for %s", req.Source)
	}

	i.logger.Debug("downloading plugin", "url", info.DownloadURL)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, info.DownloadURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := i.httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("failed to download plugin: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with status %d", resp.StatusCode)
	}

	tmpFile, err := os.CreateTemp("", "terraform-provider-*.zip")
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpFile, hasher), resp.Body); err != nil {
		tmpFile.Close()
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	tmpFile.Close()

	gotSum := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotSum, info.Shasum) {
		return fmt.Errorf("provider %s checksum mismatch: downloaded %s, expected %s", req.Source, gotSum, info.Shasum)
	}

	// Bind the checksum to a GPG-signed SHASUMS document so a tampered registry
	// response can't just supply a matching hash for a malicious binary.
	if err := i.verifyShasums(ctx, info); err != nil {
		return fmt.Errorf("failed to verify provider %s integrity: %w", req.Source, err)
	}

	if i.lock != nil {
		if err := i.lock.verifyArchive(req.Source, req.ResolvedVersion, tmpPath, gotSum); err != nil {
			return fmt.Errorf("lock file verification failed: %w", err)
		}
		i.logger.Info("verified plugin against lock file", "source", req.Source, "version", req.ResolvedVersion)
	}

	binaryName := pluginBinaryName(req.Source, req.ResolvedVersion)
	destPath := filepath.Join(i.pluginDir, binaryName)

	if err := i.extractBinary(tmpPath, destPath); err != nil {
		return fmt.Errorf("failed to extract plugin: %w", err)
	}

	i.logger.Info("installed plugin",
		"source", req.Source,
		"version", req.ResolvedVersion,
		"path", destPath,
		"shasum", gotSum,
	)
	return nil
}

// verifyShasums confirms the SHASUMS document lists the expected checksum and
// verifies its GPG signature against the provider's signing keys.
func (i *Installer) verifyShasums(ctx context.Context, info *registryDownloadResponse) error {
	if info.ShasumsURL == "" {
		return fmt.Errorf("registry did not provide a SHASUMS URL")
	}

	shasums, err := i.fetchBytes(ctx, info.ShasumsURL)
	if err != nil {
		return fmt.Errorf("failed to fetch SHASUMS: %w", err)
	}

	if !shasumListed(shasums, info.Filename, info.Shasum) {
		return fmt.Errorf("checksum for %s not present in SHASUMS document", info.Filename)
	}

	keys := info.SigningKeys.GPGPublicKeys
	if info.ShasumsSignatureURL == "" || len(keys) == 0 {
		// A custom registry with no signing material falls back to checksum-only.
		i.logger.Warn("provider SHASUMS is not GPG-signed by the registry; relying on checksum only",
			"filename", info.Filename)
		return nil
	}

	signature, err := i.fetchBytes(ctx, info.ShasumsSignatureURL)
	if err != nil {
		return fmt.Errorf("failed to fetch SHASUMS signature: %w", err)
	}

	if err := verifyDetachedSignature(shasums, signature, keys); err != nil {
		return err
	}

	i.logger.Debug("verified provider SHASUMS GPG signature", "filename", info.Filename)
	return nil
}

// fetchBytes performs a bounded https GET and returns the response body.
func (i *Installer) fetchBytes(ctx context.Context, rawURL string) ([]byte, error) {
	if err := requireHTTPS(rawURL); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}

	resp, err := i.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s returned status %d", rawURL, resp.StatusCode)
	}

	return io.ReadAll(io.LimitReader(resp.Body, maxMetadataDownloadBytes))
}

// requireHTTPS rejects any URL that is not served over https.
func requireHTTPS(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("refusing non-https URL: %s", rawURL)
	}
	return nil
}

// shasumListed reports whether a "<sha256>  <filename>" line matches both values.
func shasumListed(shasums []byte, filename, shasum string) bool {
	for line := range strings.SplitSeq(string(shasums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.EqualFold(fields[0], shasum) && fields[1] == filename {
			return true
		}
	}
	return false
}

// verifyDetachedSignature verifies a detached GPG signature against any armored key.
func verifyDetachedSignature(data, signature []byte, keys []gpgPublicKey) error {
	var lastErr error
	for _, k := range keys {
		if k.ASCIIArmor == "" {
			continue
		}
		keyring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(k.ASCIIArmor))
		if err != nil {
			lastErr = fmt.Errorf("failed to parse signing key %s: %w", k.KeyID, err)
			continue
		}
		if _, err := openpgp.CheckDetachedSignature(keyring, bytes.NewReader(data), bytes.NewReader(signature), nil); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no usable signing key provided")
	}
	return fmt.Errorf("SHASUMS signature verification failed: %w", lastErr)
}

type registryDownloadResponse struct {
	OS                  string      `json:"os"`
	Arch                string      `json:"arch"`
	Filename            string      `json:"filename"`
	DownloadURL         string      `json:"download_url"`
	ShasumsURL          string      `json:"shasums_url"`
	ShasumsSignatureURL string      `json:"shasums_signature_url"`
	Shasum              string      `json:"shasum"`
	SigningKeys         signingKeys `json:"signing_keys"`
}

type signingKeys struct {
	GPGPublicKeys []gpgPublicKey `json:"gpg_public_keys"`
}

type gpgPublicKey struct {
	KeyID      string `json:"key_id"`
	ASCIIArmor string `json:"ascii_armor"`
}

func (i *Installer) getDownloadInfo(ctx context.Context, source, ver string) (*registryDownloadResponse, error) {
	src := parseProviderSource(source)

	registryURL, err := i.discoverRegistryURL(ctx, src.Host)
	if err != nil {
		return nil, fmt.Errorf("failed to discover registry URL: %w", err)
	}

	osName := runtime.GOOS
	arch := runtime.GOARCH

	url := fmt.Sprintf(
		"%s/v1/providers/%s/%s/%s/download/%s/%s",
		registryURL, src.Namespace, src.Name, ver, osName, arch,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := i.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry returned status %d", resp.StatusCode)
	}

	var downloadResp registryDownloadResponse
	if err := json.NewDecoder(resp.Body).Decode(&downloadResp); err != nil {
		return nil, fmt.Errorf("failed to decode registry response: %w", err)
	}

	return &downloadResp, nil
}

func (i *Installer) extractBinary(zipPath, destPath string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("failed to open zip: %w", err)
	}
	defer r.Close()

	for _, f := range r.File {
		if !strings.HasPrefix(f.Name, "terraform-provider-") {
			continue
		}
		return extractFile(f, destPath)
	}

	return fmt.Errorf("no provider binary found in zip")
}

// Rename into place so a failed extraction never leaves a partial binary to execute.
func extractFile(f *zip.File, destPath string) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("failed to open file in zip: %w", err)
	}
	defer rc.Close()

	tmp, err := os.CreateTemp(filepath.Dir(destPath), ".install-*")
	if err != nil {
		return fmt.Errorf("failed to create output file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := io.Copy(tmp, rc); err != nil {
		tmp.Close()
		return fmt.Errorf("failed to extract file: %w", err)
	}
	if err := tmp.Chmod(0755); err != nil {
		tmp.Close()
		return fmt.Errorf("failed to make plugin executable: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to write output file: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("failed to move plugin into place: %w", err)
	}
	return nil
}
