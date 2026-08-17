package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// LoadOptions configures LoadConfig. LocalPath and UpstreamPath default to
// "config.json" / "upstream.json" relative to the current working directory.
// Env is the environment-override source (a missing key counts as
// undefined and is skipped, an empty-string value counts as defined). Warn
// receives every warning; when nil it defaults to stderr.
type LoadOptions struct {
	LocalPath    string
	UpstreamPath string
	Env          map[string]string
	Warn         func(msg string)
}

// LoadConfig reads config.json first, then upstream.json (deterministic
// error reporting), merging field-by-field with env > file > default.
// It returns an error only when a file exists but holds invalid JSON.
func LoadConfig(opts LoadOptions) (LocalConfig, UpstreamConfig, error) {
	warn := opts.Warn
	if warn == nil {
		warn = func(msg string) { fmt.Fprintln(os.Stderr, msg) }
	}
	localPath := opts.LocalPath
	if localPath == "" {
		localPath = "config.json"
	}
	upstreamPath := opts.UpstreamPath
	if upstreamPath == "" {
		upstreamPath = "upstream.json"
	}
	env := opts.Env
	if env == nil {
		env = map[string]string{}
	}

	localRaw, err := readJSONOrNull(localPath, warn)
	if err != nil {
		return LocalConfig{}, UpstreamConfig{}, err
	}
	upstreamRaw, err := readJSONOrNull(upstreamPath, warn)
	if err != nil {
		return LocalConfig{}, UpstreamConfig{}, err
	}

	// A nil map is fine: lookups report missing keys, matching a missing
	// or empty JSON object.
	localFile, _ := localRaw.(map[string]any)
	upstreamFile, _ := upstreamRaw.(map[string]any)

	local := LocalConfig{
		Port: int(intField("port", env, "PORT", localFile, "port",
			int64(LocalDefaults.Port), warn)),
		Host:   strField(env, "HOST", localFile, "host", LocalDefaults.Host),
		ApiKey: strField(env, "API_KEY", localFile, "apiKey", LocalDefaults.ApiKey),
		MaxBodySizeMb: int(intField("maxBodySizeMb", env, "MAX_BODY_SIZE_MB", localFile, "maxBodySizeMb",
			int64(LocalDefaults.MaxBodySizeMb), warn)),
		ModelsCacheTtlMs: intField("modelsCacheTtlMs", env, "MODELS_CACHE_TTL_MS", localFile, "modelsCacheTtlMs",
			LocalDefaults.ModelsCacheTtlMs, warn),
		IdleTimeoutSeconds: int(intField("idleTimeoutSeconds", env, "IDLE_TIMEOUT_SECONDS", localFile, "idleTimeoutSeconds",
			int64(LocalDefaults.IdleTimeoutSeconds), warn)),
		HeartbeatIntervalMs: int(intField("heartbeatIntervalMs", env, "HEARTBEAT_INTERVAL_MS", localFile, "heartbeatIntervalMs",
			int64(LocalDefaults.HeartbeatIntervalMs), warn)),
	}

	upstream := UpstreamConfig{
		ZenAuthToken: strField(env, "ZEN_AUTH_TOKEN", upstreamFile, "zenAuthToken", UpstreamDefaults.ZenAuthToken),
		ChatUrl:      strField(env, "CHAT_URL", upstreamFile, "chatUrl", UpstreamDefaults.ChatUrl),
		ModelsUrl:    strField(env, "MODELS_URL", upstreamFile, "modelsUrl", UpstreamDefaults.ModelsUrl),
	}

	return local, upstream, nil
}

// intField resolves one numeric field with env > file > default precedence.
// An env value that is present but empty is treated as undefined and falls
// through to the file; a value that is not an integer (or a JSON value of
// the wrong type) falls back to the default with a single warning naming
// the raw value. JSON null counts as missing.
func intField(name string, env map[string]string, envName string, file map[string]any, key string, fallback int64, warn func(string)) int64 {
	if v, ok := env[envName]; ok && v != "" {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n
		}
		return fallbackWarn(name, v, fallback, warn)
	}
	if v, ok := file[key]; ok {
		if n, isNum := v.(float64); isNum {
			return int64(n)
		}
		if v != nil {
			return fallbackWarn(name, v, fallback, warn)
		}
	}
	return fallback
}

// strField resolves one string field with env > file > default precedence.
// An env value wins even when empty; JSON null and non-string JSON values
// count as missing.
func strField(env map[string]string, envName string, file map[string]any, key, def string) string {
	if v, ok := env[envName]; ok {
		return v
	}
	if v, ok := file[key]; ok {
		if s, isStr := v.(string); isStr {
			return s
		}
	}
	return def
}

// fallbackWarn emits the parse-failure warning for a numeric field and
// returns the fallback value.
func fallbackWarn(name string, raw any, fallback int64, warn func(string)) int64 {
	warn(fmt.Sprintf("[opencode-ai-free-proxy] 配置字段 %s 无法解析为数字（当前值 %q），已回退默认值 %d",
		name, fmt.Sprintf("%v", raw), fallback))
	return fallback
}

// readJSONOrNull reads a JSON config file. ENOENT/EISDIR are skipped
// silently; other read errors (e.g. EACCES) warn and skip. It errors
// only when the file exists but its content is not valid JSON.
func readJSONOrNull(path string, warn func(string)) (any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.EISDIR) {
			return nil, nil
		}
		warn(fmt.Sprintf("[opencode-ai-free-proxy] 读取配置文件 %s 失败: %v，已跳过", path, err))
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("配置文件 %s 解析失败: %v", path, err)
	}
	return v, nil
}
