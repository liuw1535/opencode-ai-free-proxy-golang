// Package config loads and merges the proxy configuration from
// config.json / upstream.json with environment-variable overrides,
// mirroring the original Bun/TypeScript loader behavior field-by-field.
package config

// LocalConfig holds the local server settings, merged from
// environment variables, config.json, and built-in defaults.
type LocalConfig struct {
	Port                int
	Host                string
	ApiKey              string
	MaxBodySizeMb       int
	ModelsCacheTtlMs    int64
	IdleTimeoutSeconds  int
	HeartbeatIntervalMs int
}

// UpstreamConfig holds the Zen endpoint settings, merged from
// environment variables, upstream.json, and built-in defaults.
type UpstreamConfig struct {
	ZenAuthToken string
	ChatUrl      string
	ModelsUrl    string
}

// LocalDefaults mirrors LOCAL_DEFAULTS in the source loader.ts.
var LocalDefaults = LocalConfig{
	Port:                3000,
	Host:                "0.0.0.0",
	ApiKey:              "",
	MaxBodySizeMb:       100,
	ModelsCacheTtlMs:    60000,
	IdleTimeoutSeconds:  255,
	HeartbeatIntervalMs: 5000,
}

// UpstreamDefaults mirrors UPSTREAM_DEFAULTS in the source loader.ts.
var UpstreamDefaults = UpstreamConfig{
	ZenAuthToken: "public",
	ChatUrl:      "https://opencode.ai/zen/v1/chat/completions",
	ModelsUrl:    "https://opencode.ai/zen/v1/models",
}
