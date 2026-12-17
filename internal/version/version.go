package version

// Agent is the release number; Build is set at link time from the source hash.
var Agent = "1.0.0"

// Build identifies the source state of a binary; "dev" for local runs.
var Build = "dev"

// Full returns the version string reported by agents and compared by the server.
func Full() string {
	return Agent + "+" + Build
}
