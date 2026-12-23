package config

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestExpandEnvPreservingSecrets(t *testing.T) {
	t.Setenv("MONGODB_PUBLIC_KEY", "pub-123")
	t.Setenv("PROJECT_ID", "my-project")

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "braced env var expands",
			input: "public_key: ${MONGODB_PUBLIC_KEY}",
			want:  "public_key: pub-123",
		},
		{
			name:  "bare env var expands",
			input: "public_key: $MONGODB_PUBLIC_KEY",
			want:  "public_key: pub-123",
		},
		{
			name:  "global secret reference is preserved verbatim",
			input: "private_key: ${secret:projects/my-project/secrets/mongodb-private-key/versions/latest}",
			want:  "private_key: ${secret:projects/my-project/secrets/mongodb-private-key/versions/latest}",
		},
		{
			name:  "regional secret reference is preserved verbatim",
			input: "api_token: ${secret:projects/my-project/locations/europe-west1/secrets/api-token/versions/latest}",
			want:  "api_token: ${secret:projects/my-project/locations/europe-west1/secrets/api-token/versions/latest}",
		},
		{
			name:  "env inside secret path expands while ref is preserved",
			input: "k: ${secret:projects/${PROJECT_ID}/secrets/s/versions/latest}",
			want:  "k: ${secret:projects/my-project/secrets/s/versions/latest}",
		},
		{
			name:  "unset bare var is left as written",
			input: `auth_database_name: "$external"`,
			want:  `auth_database_name: "$external"`,
		},
		{
			name:  "unset braced var is left as written",
			input: "token: ${UNSET_TOKEN}",
			want:  "token: ${UNSET_TOKEN}",
		},
		{
			name:  "literal dollar before non-ident is unchanged",
			input: `price: $5`,
			want:  `price: $5`,
		},
		{
			name:  "set and unset vars in the same string",
			input: "key: $MONGODB_PUBLIC_KEY db: $external",
			want:  "key: pub-123 db: $external",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := expandEnvPreservingSecrets(tt.input); got != tt.want {
				t.Errorf("expandEnvPreservingSecrets()\n got = %q\nwant = %q", got, tt.want)
			}
		})
	}
}

func TestExtractLocation(t *testing.T) {
	tests := []struct {
		name       string
		secretName string
		want       string
	}{
		{
			name:       "regional secret us-central1",
			secretName: "projects/my-project/locations/us-central1/secrets/my-secret/versions/latest",
			want:       "us-central1",
		},
		{
			name:       "regional secret europe-west1",
			secretName: "projects/prod-123/locations/europe-west1/secrets/api-key/versions/5",
			want:       "europe-west1",
		},
		{
			name:       "regional secret asia-southeast1",
			secretName: "projects/test/locations/asia-southeast1/secrets/db-pass/versions/1",
			want:       "asia-southeast1",
		},
		{
			name:       "global secret returns empty",
			secretName: "projects/my-project/secrets/my-secret/versions/latest",
			want:       "",
		},
		{
			name:       "global secret with version number returns empty",
			secretName: "projects/prod-123/secrets/api-key/versions/42",
			want:       "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractLocation(tt.secretName)
			if got != tt.want {
				t.Errorf("extractLocation() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractSecretName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "full secret path with latest version",
			input: "${secret:projects/my-project/secrets/my-secret/versions/latest}",
			want:  "projects/my-project/secrets/my-secret/versions/latest",
		},
		{
			name:  "full secret path with specific version",
			input: "${secret:projects/my-project/secrets/api-key/versions/1}",
			want:  "projects/my-project/secrets/api-key/versions/1",
		},
		{
			name:  "secret with numeric version",
			input: "${secret:projects/prod-123/secrets/db-password/versions/42}",
			want:  "projects/prod-123/secrets/db-password/versions/42",
		},
		{
			name:  "regional secret with latest version",
			input: "${secret:projects/my-project/locations/us-central1/secrets/my-secret/versions/latest}",
			want:  "projects/my-project/locations/us-central1/secrets/my-secret/versions/latest",
		},
		{
			name:  "regional secret with specific version",
			input: "${secret:projects/prod-123/locations/europe-west1/secrets/api-key/versions/5}",
			want:  "projects/prod-123/locations/europe-west1/secrets/api-key/versions/5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractSecretName(tt.input)
			if got != tt.want {
				t.Errorf("extractSecretName() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSecretPattern(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantLen int
		want    []string
	}{
		{
			name:    "single secret reference",
			input:   "key: ${secret:projects/my-project/secrets/api-key/versions/latest}",
			wantLen: 1,
			want:    []string{"${secret:projects/my-project/secrets/api-key/versions/latest}"},
		},
		{
			name:    "multiple secret references",
			input:   "public: ${secret:projects/p1/secrets/s1/versions/1} private: ${secret:projects/p2/secrets/s2/versions/2}",
			wantLen: 2,
			want: []string{
				"${secret:projects/p1/secrets/s1/versions/1}",
				"${secret:projects/p2/secrets/s2/versions/2}",
			},
		},
		{
			name:    "no secret reference",
			input:   "key: ${ENVIRONMENT_VARIABLE}",
			wantLen: 0,
			want:    []string{},
		},
		{
			name:    "mixed env var and secret",
			input:   "env: ${MY_VAR} secret: ${secret:projects/p/secrets/s/versions/1}",
			wantLen: 1,
			want:    []string{"${secret:projects/p/secrets/s/versions/1}"},
		},
		{
			name:    "single regional secret reference",
			input:   "key: ${secret:projects/my-project/locations/us-central1/secrets/api-key/versions/latest}",
			wantLen: 1,
			want:    []string{"${secret:projects/my-project/locations/us-central1/secrets/api-key/versions/latest}"},
		},
		{
			name:    "mixed global and regional secrets",
			input:   "global: ${secret:projects/p1/secrets/s1/versions/1} regional: ${secret:projects/p2/locations/europe-west1/secrets/s2/versions/2}",
			wantLen: 2,
			want: []string{
				"${secret:projects/p1/secrets/s1/versions/1}",
				"${secret:projects/p2/locations/europe-west1/secrets/s2/versions/2}",
			},
		},
		{
			name:    "multiple regional secrets",
			input:   "us: ${secret:projects/p/locations/us-central1/secrets/s1/versions/1} eu: ${secret:projects/p/locations/europe-west1/secrets/s2/versions/latest}",
			wantLen: 2,
			want: []string{
				"${secret:projects/p/locations/us-central1/secrets/s1/versions/1}",
				"${secret:projects/p/locations/europe-west1/secrets/s2/versions/latest}",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matches := secretPattern.FindAllString(tt.input, -1)
			if len(matches) != tt.wantLen {
				t.Errorf("secretPattern.FindAllString() found %d matches, want %d", len(matches), tt.wantLen)
			}
			for i, want := range tt.want {
				if i >= len(matches) {
					t.Errorf("missing match %d: want %q", i, want)
					continue
				}
				if matches[i] != want {
					t.Errorf("match %d = %q, want %q", i, matches[i], want)
				}
			}
		})
	}
}

func TestExpandSecretsWith(t *testing.T) {
	const (
		apiKey   = "projects/p/secrets/api-key/versions/latest"
		regional = "projects/p/locations/europe-west1/secrets/token/versions/3"
	)
	stored := map[string]string{
		apiKey:   "key-value",
		regional: "token-value",
	}

	tests := []struct {
		name      string
		input     string
		want      string
		wantReads map[string]int
		wantErr   bool
	}{
		{
			name:      "no references reads nothing",
			input:     "public_key: ${MONGODB_PUBLIC_KEY}",
			want:      "public_key: ${MONGODB_PUBLIC_KEY}",
			wantReads: map[string]int{},
		},
		{
			name:      "repeated reference is read once and replaced everywhere",
			input:     "a: ${secret:" + apiKey + "}\nb: ${secret:" + apiKey + "}",
			want:      "a: key-value\nb: key-value",
			wantReads: map[string]int{apiKey: 1},
		},
		{
			name:      "global and regional references are both replaced",
			input:     "a: ${secret:" + apiKey + "}\nb: ${secret:" + regional + "}",
			want:      "a: key-value\nb: token-value",
			wantReads: map[string]int{apiKey: 1, regional: 1},
		},
		{
			name:    "a failed read fails the whole expansion",
			input:   "a: ${secret:" + apiKey + "}\nb: ${secret:projects/p/secrets/missing/versions/1}",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			reads := make(map[string]int)
			access := func(_ context.Context, name string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				reads[name]++
				value, ok := stored[name]
				if !ok {
					return "", fmt.Errorf("failed to access secret %s: not found", name)
				}
				return value, nil
			}

			got, err := expandSecretsWith(t.Context(), tt.input, access)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expandSecretsWith() = %q, want error", got)
				}
				if got != "" {
					t.Errorf("expandSecretsWith() returned %q alongside an error, want no partial output", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("expandSecretsWith() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("expandSecretsWith() = %q, want %q", got, tt.want)
			}
			if !maps.Equal(reads, tt.wantReads) {
				t.Errorf("reads = %v, want %v", reads, tt.wantReads)
			}
		})
	}
}

// Each read waits for all of them to start, so sequential reads would deadlock.
func TestExpandSecretsWith_ReadsInParallel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = 4

		var input strings.Builder
		for i := range count {
			fmt.Fprintf(&input, "k%d: ${secret:projects/p/secrets/s%d/versions/1}\n", i, i)
		}

		var started atomic.Int32
		allStarted := make(chan struct{})
		access := func(_ context.Context, name string) (string, error) {
			if started.Add(1) == count {
				close(allStarted)
			}
			<-allStarted
			return "value", nil
		}

		got, err := expandSecretsWith(t.Context(), input.String(), access)
		if err != nil {
			t.Fatalf("expandSecretsWith() error = %v", err)
		}
		if strings.Contains(got, "${secret:") || strings.Count(got, "value") != count {
			t.Errorf("expandSecretsWith() = %q, want every reference replaced", got)
		}
	})
}
