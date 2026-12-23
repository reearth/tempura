package provider

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/hcl/v2/hclsimple"
	"golang.org/x/mod/sumdb/dirhash"

	"github.com/reearth/tempura/internal/config"
)

const (
	zipHashPrefix = "zh:"
	dirHashPrefix = "h1:"
)

type LockFile struct {
	path      string
	providers map[string]lockedProvider
}

type lockedProvider struct {
	version string
	hashes  []string
}

type lockFileSchema struct {
	Providers []struct {
		Address     string   `hcl:"address,label"`
		Version     string   `hcl:"version"`
		Constraints string   `hcl:"constraints,optional"`
		Hashes      []string `hcl:"hashes,optional"`
	} `hcl:"provider,block"`
}

func LoadLockFile(path string) (*LockFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read lock file: %w", err)
	}

	var schema lockFileSchema
	// hclsimple picks the syntax from the file name, which a mounted file may not keep.
	if err := hclsimple.Decode("lock.hcl", data, nil, &schema); err != nil {
		return nil, fmt.Errorf("failed to parse lock file %s: %w", path, err)
	}

	lock := &LockFile{path: path, providers: make(map[string]lockedProvider, len(schema.Providers))}
	for _, p := range schema.Providers {
		address := strings.ToLower(p.Address)
		if _, err := version.NewVersion(p.Version); err != nil {
			return nil, fmt.Errorf("lock file %s: provider %s has invalid version %q: %w", path, address, p.Version, err)
		}
		if _, dup := lock.providers[address]; dup {
			return nil, fmt.Errorf("lock file %s: provider %s is listed more than once", path, address)
		}
		lock.providers[address] = lockedProvider{version: p.Version, hashes: p.Hashes}
	}
	return lock, nil
}

func lockAddress(source string) string {
	src := parseProviderSource(source)
	return strings.ToLower(src.Host + "/" + src.Namespace + "/" + src.Name)
}

func (l *LockFile) lookup(source string) (lockedProvider, error) {
	address := lockAddress(source)
	locked, ok := l.providers[address]
	if !ok {
		return lockedProvider{}, fmt.Errorf("provider %s is not in the lock file %s", address, l.path)
	}
	return locked, nil
}

// A version set in the configuration is a constraint the locked version must satisfy.
func (l *LockFile) Pin(providers []config.ProviderConfig) ([]config.ProviderConfig, error) {
	pinned := make([]config.ProviderConfig, len(providers))
	for i, p := range providers {
		locked, err := l.lookup(p.Source)
		if err != nil {
			return nil, fmt.Errorf("provider %q: %w", p.Key(), err)
		}

		if p.Version != "" {
			constraint, err := version.NewConstraint(p.Version)
			if err != nil {
				return nil, fmt.Errorf("provider %q: invalid version constraint %q: %w", p.Key(), p.Version, err)
			}
			if !constraint.Check(version.Must(version.NewVersion(locked.version))) {
				return nil, fmt.Errorf("provider %q: lock file %s pins %s to %s, which does not satisfy version %q in the configuration",
					p.Key(), l.path, lockAddress(p.Source), locked.version, p.Version)
			}
		}

		pinned[i] = p
		pinned[i].Version = locked.version
	}
	return pinned, nil
}

// Like Terraform, accept the archive if any one hash matches.
func (l *LockFile) verifyArchive(source, ver, archivePath, archiveSHA256 string) error {
	address := lockAddress(source)
	locked, err := l.lookup(source)
	if err != nil {
		return err
	}
	if locked.version != ver {
		return fmt.Errorf("provider %s: version %s is not the locked version %s", address, ver, locked.version)
	}

	var supported int
	var hasContentHash bool
	for _, hash := range locked.hashes {
		switch {
		case strings.HasPrefix(hash, zipHashPrefix):
			supported++
			if strings.EqualFold(strings.TrimPrefix(hash, zipHashPrefix), archiveSHA256) {
				return nil
			}
		case strings.HasPrefix(hash, dirHashPrefix):
			supported++
			hasContentHash = true
		}
	}
	if hasContentHash {
		dirHash, err := dirhash.HashZip(archivePath, dirhash.Hash1)
		if err != nil {
			return fmt.Errorf("provider %s: failed to hash archive: %w", address, err)
		}
		if slices.Contains(locked.hashes, dirHash) {
			return nil
		}
	}

	if supported == 0 {
		return fmt.Errorf("provider %s %s: the lock file %s has no zh: or h1: hash to verify against", address, ver, l.path)
	}
	platform := runtime.GOOS + "_" + runtime.GOARCH
	return fmt.Errorf("provider %s %s: the %s archive (sha256 %s) matches none of the %d hashes in the lock file %s; "+
		"if the lock file was created for another platform, run \"terraform providers lock -platform=%s\"",
		address, ver, platform, archiveSHA256, supported, l.path, platform)
}
