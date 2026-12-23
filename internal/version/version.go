// Package version provides build version information set via ldflags.
package version

// These variables are set via ldflags at build time.
var (
	// Version is the semantic version or git tag (e.g., "v1.0.0").
	Version = "dev"

	// Commit is the git commit hash.
	Commit = ""

	// BuildTime is the build timestamp.
	BuildTime = ""
)

// Info contains version information.
type Info struct {
	Version   string
	Commit    string
	BuildTime string
}

// Get returns the version information.
func Get() Info {
	return Info{
		Version:   Version,
		Commit:    Commit,
		BuildTime: BuildTime,
	}
}

// Short returns a short version string.
func Short() string {
	if Version != "dev" && Version != "" {
		return Version
	}
	if Commit != "" && len(Commit) >= 7 {
		return Commit[:7]
	}
	return Version
}
