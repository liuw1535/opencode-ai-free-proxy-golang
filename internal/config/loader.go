package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"math/big"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// LoadOptions configures LoadConfig. LocalPath and UpstreamPath default to
// "config.json" / "upstream.json" relative to the current working directory.
// Env is the environment-override source (map values mirror the JS
// Record<string, string | undefined> semantics: a missing key is
// "undefined" and skipped, an empty-string value is "defined"). Warn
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

	// A nil map is fine: lookups report missing keys, mirroring the
	// `(localRaw ?? {}) as Record<string, unknown>` cast in the source.
	localFile, _ := localRaw.(map[string]any)
	upstreamFile, _ := upstreamRaw.(map[string]any)

	local := LocalConfig{
		Port: int(pickNumber("port",
			numCandidates(env, "PORT", localFile, "port"),
			float64(LocalDefaults.Port), warn)),
		Host:   pickString(strCandidates(env, "HOST", localFile, "host", LocalDefaults.Host)),
		ApiKey: pickString(strCandidates(env, "API_KEY", localFile, "apiKey", LocalDefaults.ApiKey)),
		MaxBodySizeMb: int(pickNumber("maxBodySizeMb",
			numCandidates(env, "MAX_BODY_SIZE_MB", localFile, "maxBodySizeMb"),
			float64(LocalDefaults.MaxBodySizeMb), warn)),
		ModelsCacheTtlMs: int64(pickNumber("modelsCacheTtlMs",
			numCandidates(env, "MODELS_CACHE_TTL_MS", localFile, "modelsCacheTtlMs"),
			float64(LocalDefaults.ModelsCacheTtlMs), warn)),
		IdleTimeoutSeconds: clampIdleTimeoutSeconds(pickNumber("idleTimeoutSeconds",
			numCandidates(env, "IDLE_TIMEOUT_SECONDS", localFile, "idleTimeoutSeconds"),
			float64(LocalDefaults.IdleTimeoutSeconds), warn), warn),
		HeartbeatIntervalMs: int(pickNumber("heartbeatIntervalMs",
			numCandidates(env, "HEARTBEAT_INTERVAL_MS", localFile, "heartbeatIntervalMs"),
			float64(LocalDefaults.HeartbeatIntervalMs), warn)),
	}

	upstream := UpstreamConfig{
		ZenAuthToken: pickString(strCandidates(env, "ZEN_AUTH_TOKEN", upstreamFile, "zenAuthToken", UpstreamDefaults.ZenAuthToken)),
		ChatUrl:      pickString(strCandidates(env, "CHAT_URL", upstreamFile, "chatUrl", UpstreamDefaults.ChatUrl)),
		ModelsUrl:    pickString(strCandidates(env, "MODELS_URL", upstreamFile, "modelsUrl", UpstreamDefaults.ModelsUrl)),
	}

	return local, upstream, nil
}

// numCandidates builds the ordered candidate list [env, file] for a
// numeric field. A missing env key (undefined) is not a candidate; an
// empty-string env value IS a candidate and is skipped by pickNumber.
func numCandidates(env map[string]string, envName string, file map[string]any, field string) []any {
	var c []any
	if v, ok := env[envName]; ok {
		c = append(c, v)
	}
	if v, ok := file[field]; ok {
		c = append(c, v)
	}
	return c
}

// strCandidates builds the ordered candidate list [env, file, default]
// for a string field; the default is always defined, so pickString can
// never fall through to the empty string by accident.
func strCandidates(env map[string]string, envName string, file map[string]any, field, def string) []any {
	return append(numCandidates(env, envName, file, field), def)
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

// pickNumber replicates the JS pickNumber: try each source in order with
// JS Number() semantics, keep the first non-NaN result. `undefined` and
// `""` are invalid for numeric fields and are skipped. When every source
// fails to parse, the fallback is used and a single warning is emitted
// with the first failing raw value.
func pickNumber(name string, candidates []any, fallback float64, warn func(string)) float64 {
	var raw string
	haveRaw := false
	for _, c := range candidates {
		if s, isStr := c.(string); isStr && s == "" {
			continue
		}
		if v, ok := jsNumber(c); ok {
			return v
		}
		if !haveRaw {
			raw = jsString(c)
			haveRaw = true
		}
	}
	if haveRaw {
		warn(fmt.Sprintf("[opencode-ai-free-proxy] 配置字段 %s 无法解析为数字（当前值 \"%s\"），已回退默认值 %s",
			name, raw, jsString(fallback)))
	}
	return fallback
}

// pickString replicates the JS pickString: the first defined value wins
// (an empty string counts as defined; JSON null is defined and yields
// the literal string "null").
func pickString(candidates []any) string {
	if len(candidates) == 0 {
		return ""
	}
	return jsString(candidates[0])
}

// clampIdleTimeoutSeconds replicates clampIdleTimeoutSeconds: Bun.serve
// stores idleTimeout in a single byte, so values are clamped to [0, 255]
// (0 = disabled); a warning is emitted when the value was clamped.
func clampIdleTimeoutSeconds(raw float64, warn func(string)) int {
	clamped := math.Min(255, math.Max(0, raw))
	if clamped != raw {
		warn(fmt.Sprintf("[opencode-ai-free-proxy] idleTimeoutSeconds=%s 超出 Bun 允许范围 0-255，已钳制为 %s",
			jsString(raw), jsString(clamped)))
	}
	return int(clamped)
}

// jsNumber replicates JS Number(x) enough for the loader's data model:
// nil (null) -> 0; bool -> 0/1; string -> JS string-to-number rules;
// []any with a single element recurses, anything else -> NaN;
// float64 passes through (NaN rejects). ok is false for NaN results.
func jsNumber(v any) (float64, bool) {
	switch val := v.(type) {
	case nil:
		return 0, true
	case bool:
		if val {
			return 1, true
		}
		return 0, true
	case float64:
		if math.IsNaN(val) {
			return math.NaN(), false
		}
		return val, true
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	case string:
		return jsNumberFromString(val)
	case []any:
		if len(val) == 1 {
			return jsNumber(val[0])
		}
		return math.NaN(), false
	default:
		return math.NaN(), false
	}
}

// jsNumberFromString implements JS Number() applied to a string:
// whitespace-only -> 0; "0x"/"0b"/"0o" prefixes parsed with their radix
// (underscores between digits allowed, as in JS numeric literals);
// "Infinity"/"+Infinity"/"-Infinity" -> ±Inf; otherwise ParseFloat with
// overflow -> ±Inf and underflow -> 0, matching JS.
func jsNumberFromString(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, true
	}
	switch s {
	case "Infinity", "+Infinity":
		return math.Inf(1), true
	case "-Infinity":
		return math.Inf(-1), true
	}
	if len(s) > 2 {
		switch s[0:2] {
		case "0x", "0X":
			return jsRadix(s[2:], 16)
		case "0b", "0B":
			return jsRadix(s[2:], 2)
		case "0o", "0O":
			return jsRadix(s[2:], 8)
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			// Overflow -> ±Inf, underflow -> 0, exactly as JS Number().
			return f, true
		}
		return math.NaN(), false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		// "nan"/"inf"/"infinity" spellings are NaN in JS Number().
		return math.NaN(), false
	}
	return f, true
}

// jsRadix parses the digit body of a "0x"/"0b"/"0o" literal with JS
// semantics: underscores are only allowed between digits, and values
// beyond uint64 are rounded to a float64 with the same precision as
// JS Number().
func jsRadix(s string, radix int) (float64, bool) {
	if !validUnderscores(s, radix) {
		return math.NaN(), false
	}
	s = strings.ReplaceAll(s, "_", "")
	if s == "" {
		return math.NaN(), false
	}
	for i := 0; i < len(s); i++ {
		if !isRadixDigit(s[i], radix) {
			return math.NaN(), false
		}
	}
	n, err := strconv.ParseUint(s, radix, 64)
	if err == nil {
		return float64(n), true
	}
	// Only reachable on overflow; JS keeps the full integer value as a
	// float64, so convert with 64-bit rounding (big.ParseFloat stops
	// treating 'e'/'p' specially because radix != 10).
	f, _, err := big.ParseFloat(s, radix, 64, big.ToNearestEven)
	if err != nil {
		return math.NaN(), false
	}
	v, _ := f.Float64()
	return v, true
}

// isRadixDigit reports whether ch is a digit valid in the given radix.
func isRadixDigit(ch byte, radix int) bool {
	var v int
	switch {
	case ch >= '0' && ch <= '9':
		v = int(ch - '0')
	case ch >= 'a' && ch <= 'z':
		v = int(ch-'a') + 10
	case ch >= 'A' && ch <= 'Z':
		v = int(ch-'A') + 10
	default:
		return false
	}
	return v < radix
}

// validUnderscores reports whether every '_' sits between two valid
// digits, the only placement JS numeric literals permit.
func validUnderscores(s string, radix int) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '_' {
			continue
		}
		if i == 0 || i == len(s)-1 || !isRadixDigit(s[i-1], radix) || !isRadixDigit(s[i+1], radix) {
			return false
		}
	}
	return true
}

// jsString replicates JS String(x) for the loader's data model:
// nil -> "null", bool -> "true"/"false", float64 -> Number::toString
// (integers without a decimal point, exponent notation outside the
// decimal range), []any -> ","-joined via recursion, string as-is.
func jsString(v any) string {
	switch val := v.(type) {
	case nil:
		return "null"
	case bool:
		if val {
			return "true"
		}
		return "false"
	case float64:
		return jsFloatString(val)
	case string:
		return val
	case []any:
		parts := make([]string, len(val))
		for i, e := range val {
			parts[i] = jsString(e)
		}
		return strings.Join(parts, ",")
	case map[string]any:
		return "[object Object]"
	default:
		return fmt.Sprintf("%v", val)
	}
}

// jsFloatString implements JS Number::toString: shortest decimal form,
// with exponent notation for |x| >= 1e21 or (x != 0 and |x| < 1e-6),
// and exponents without zero padding ("1e-7" not "1e-07").
func jsFloatString(v float64) string {
	if math.IsNaN(v) {
		return "NaN"
	}
	if math.IsInf(v, 1) {
		return "Infinity"
	}
	if math.IsInf(v, -1) {
		return "-Infinity"
	}
	if v == 0 {
		return "0"
	}
	abs := math.Abs(v)
	if abs >= 1e21 || abs < 1e-6 {
		return fixJSExponent(strconv.FormatFloat(v, 'e', -1, 64))
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// fixJSExponent strips the zero padding Go adds to the exponent
// ("1.5e-07" -> "1.5e-7"), matching JS Number::toString.
func fixJSExponent(s string) string {
	i := strings.IndexAny(s, "eE")
	if i < 0 || i+2 >= len(s) {
		return s
	}
	sign := s[i+1]
	if sign != '+' && sign != '-' {
		return s
	}
	j := i + 2
	for j < len(s)-1 && s[j] == '0' {
		j++
	}
	return s[:i+2] + s[j:]
}
