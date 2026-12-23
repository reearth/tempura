package version

import "testing"

func TestGet(t *testing.T) {
	// Save original values
	origVersion := Version
	origCommit := Commit
	origBuildTime := BuildTime

	// Restore after test
	defer func() {
		Version = origVersion
		Commit = origCommit
		BuildTime = origBuildTime
	}()

	// Set test values
	Version = "v1.2.3"
	Commit = "abc123def456"
	BuildTime = "2024-01-01T00:00:00Z"

	info := Get()

	if info.Version != "v1.2.3" {
		t.Errorf("expected Version v1.2.3, got %s", info.Version)
	}
	if info.Commit != "abc123def456" {
		t.Errorf("expected Commit abc123def456, got %s", info.Commit)
	}
	if info.BuildTime != "2024-01-01T00:00:00Z" {
		t.Errorf("expected BuildTime 2024-01-01T00:00:00Z, got %s", info.BuildTime)
	}
}

func TestShort(t *testing.T) {
	// Save original values
	origVersion := Version
	origCommit := Commit

	// Restore after test
	defer func() {
		Version = origVersion
		Commit = origCommit
	}()

	tests := []struct {
		name           string
		version        string
		commit         string
		expectedOutput string
	}{
		{
			name:           "version with v prefix",
			version:        "v1.2.3",
			commit:         "abc123def456",
			expectedOutput: "v1.2.3",
		},
		{
			name:           "version without v prefix",
			version:        "1.2.3",
			commit:         "abc123def456",
			expectedOutput: "1.2.3",
		},
		{
			name:           "dev version with full commit",
			version:        "dev",
			commit:         "abc123def456",
			expectedOutput: "abc123d",
		},
		{
			name:           "dev version with short commit",
			version:        "dev",
			commit:         "abc123",
			expectedOutput: "dev",
		},
		{
			name:           "dev version with no commit",
			version:        "dev",
			commit:         "",
			expectedOutput: "dev",
		},
		{
			name:           "empty version with commit",
			version:        "",
			commit:         "abc123def456",
			expectedOutput: "abc123d",
		},
		{
			name:           "empty version with no commit",
			version:        "",
			commit:         "",
			expectedOutput: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			Version = tt.version
			Commit = tt.commit

			result := Short()
			if result != tt.expectedOutput {
				t.Errorf("expected %q, got %q", tt.expectedOutput, result)
			}
		})
	}
}
