package config

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeFile writes content to path, failing the test on error.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// loadWithWarns runs LoadConfig with a collecting Warn func and returns
// the merged configs plus all emitted warnings.
func loadWithWarns(t *testing.T, opts LoadOptions) (LocalConfig, UpstreamConfig, []string) {
	t.Helper()
	var warns []string
	opts.Warn = func(msg string) { warns = append(warns, msg) }
	local, upstream, err := LoadConfig(opts)
	if err != nil {
		t.Fatalf("LoadConfig: unexpected error: %v", err)
	}
	return local, upstream, warns
}

// testPaths returns config.json / upstream.json paths inside a fresh
// temp directory.
func testPaths(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	return filepath.Join(dir, "config.json"), filepath.Join(dir, "upstream.json")
}

// ① 无文件无 env → 全部默认值，不抛错
func TestLoadDefaults_NoFilesNoEnv(t *testing.T) {
	localPath, upstreamPath := testPaths(t)
	local, upstream, warns := loadWithWarns(t, LoadOptions{
		LocalPath:    localPath,
		UpstreamPath: upstreamPath,
		Env:          map[string]string{},
	})
	if !reflect.DeepEqual(local, LocalDefaults) {
		t.Errorf("local = %+v, want %+v", local, LocalDefaults)
	}
	if !reflect.DeepEqual(upstream, UpstreamDefaults) {
		t.Errorf("upstream = %+v, want %+v", upstream, UpstreamDefaults)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// ② 文件仅 {port:4000} → port 4000，其余默认
func TestLoad_FilePort4000(t *testing.T) {
	localPath, upstreamPath := testPaths(t)
	writeFile(t, localPath, `{"port":4000}`)
	local, upstream, _ := loadWithWarns(t, LoadOptions{
		LocalPath:    localPath,
		UpstreamPath: upstreamPath,
		Env:          map[string]string{},
	})
	if local.Port != 4000 {
		t.Errorf("port = %d, want 4000", local.Port)
	}
	if local.Host != "0.0.0.0" {
		t.Errorf("host = %q, want %q", local.Host, "0.0.0.0")
	}
	if local.ApiKey != "" {
		t.Errorf("apiKey = %q, want empty", local.ApiKey)
	}
	if local.MaxBodySizeMb != 100 {
		t.Errorf("maxBodySizeMb = %d, want 100", local.MaxBodySizeMb)
	}
	if local.ModelsCacheTtlMs != 60000 {
		t.Errorf("modelsCacheTtlMs = %d, want 60000", local.ModelsCacheTtlMs)
	}
	if local.IdleTimeoutSeconds != 255 {
		t.Errorf("idleTimeoutSeconds = %d, want 255", local.IdleTimeoutSeconds)
	}
	if local.HeartbeatIntervalMs != 5000 {
		t.Errorf("heartbeatIntervalMs = %d, want 5000", local.HeartbeatIntervalMs)
	}
	if !reflect.DeepEqual(upstream, UpstreamDefaults) {
		t.Errorf("upstream = %+v, want %+v", upstream, UpstreamDefaults)
	}
}

// ③ env PORT=5000 + 文件 4000 → 5000（字段级覆盖）
func TestLoad_EnvPortBeatsFile(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":4000,"apiKey":"from-file"}`)
	local, _, _ := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"PORT": "5000"},
	})
	if local.Port != 5000 {
		t.Errorf("port = %d, want 5000", local.Port)
	}
	// env 只覆盖自己的字段，其余字段仍取文件值
	if local.ApiKey != "from-file" {
		t.Errorf("apiKey = %q, want %q", local.ApiKey, "from-file")
	}
}

// ④ env API_KEY="" + 文件 apiKey "x" → ""（空串视为已定义）
func TestLoad_EnvApiKeyEmptyBeatsFile(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"apiKey":"x"}`)
	local, _, _ := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"API_KEY": ""},
	})
	if local.ApiKey != "" {
		t.Errorf("apiKey = %q, want empty", local.ApiKey)
	}
}

// ⑤ env PORT="abc" → 3000 + console.warn 含字段名
func TestLoad_EnvPortInvalidWarns(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"PORT": "abc"},
	})
	if local.Port != 3000 {
		t.Errorf("port = %d, want 3000", local.Port)
	}
	messages := strings.Join(warns, "\n")
	if !strings.Contains(messages, "配置字段 port") {
		t.Errorf("warnings missing field name, got: %q", messages)
	}
	if !strings.Contains(messages, "abc") {
		t.Errorf("warnings missing raw value, got: %q", messages)
	}
}

// ⑤b env PORT=""（空串）+ 文件 5000 → 5000（空串对数字字段无效）
func TestLoad_EnvPortEmptyUsesFile(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":5000}`)
	local, _, warns := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"PORT": ""},
	})
	if local.Port != 5000 {
		t.Errorf("port = %d, want 5000", local.Port)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// ⑥ 文件 port 为字符串 "abc" → 3000 + warn
func TestLoad_FilePortInvalidStringWarns(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":"abc"}`)
	local, _, warns := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{},
	})
	if local.Port != 3000 {
		t.Errorf("port = %d, want 3000", local.Port)
	}
	messages := strings.Join(warns, "\n")
	if !strings.Contains(messages, "配置字段 port") {
		t.Errorf("warnings missing field name, got: %q", messages)
	}
	if !strings.Contains(messages, "abc") {
		t.Errorf("warnings missing raw value, got: %q", messages)
	}
}

// ⑦a idleTimeout env 300 → 255 + 钳制告警
func TestLoad_IdleTimeoutClampHigh(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"IDLE_TIMEOUT_SECONDS": "300"},
	})
	if local.IdleTimeoutSeconds != 255 {
		t.Errorf("idleTimeoutSeconds = %d, want 255", local.IdleTimeoutSeconds)
	}
	messages := strings.Join(warns, "\n")
	if !strings.Contains(messages, "idleTimeoutSeconds=300") {
		t.Errorf("warnings missing raw clamp value, got: %q", messages)
	}
	if !strings.Contains(messages, "已钳制为 255") {
		t.Errorf("warnings missing clamped value, got: %q", messages)
	}
}

// ⑦b idleTimeout env 255 → 255 无告警
func TestLoad_IdleTimeoutNoClamp(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"IDLE_TIMEOUT_SECONDS": "255"},
	})
	if local.IdleTimeoutSeconds != 255 {
		t.Errorf("idleTimeoutSeconds = %d, want 255", local.IdleTimeoutSeconds)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// ⑦c idleTimeout env -1 → 0 + 钳制告警
func TestLoad_IdleTimeoutClampNegative(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"IDLE_TIMEOUT_SECONDS": "-1"},
	})
	if local.IdleTimeoutSeconds != 0 {
		t.Errorf("idleTimeoutSeconds = %d, want 0", local.IdleTimeoutSeconds)
	}
	messages := strings.Join(warns, "\n")
	if !strings.Contains(messages, "已钳制为 0") {
		t.Errorf("warnings missing clamped value, got: %q", messages)
	}
}

// ⑧ 路径不存在 → 默认值
func TestLoad_MissingPathsDefaults(t *testing.T) {
	dir := t.TempDir()
	local, upstream, warns := loadWithWarns(t, LoadOptions{
		LocalPath:    filepath.Join(dir, "missing-config.json"),
		UpstreamPath: filepath.Join(dir, "missing-upstream.json"),
		Env:          map[string]string{},
	})
	if !reflect.DeepEqual(local, LocalDefaults) {
		t.Errorf("local = %+v, want %+v", local, LocalDefaults)
	}
	if !reflect.DeepEqual(upstream, UpstreamDefaults) {
		t.Errorf("upstream = %+v, want %+v", upstream, UpstreamDefaults)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// ⑨ 文件内容 "{bad" → 抛 /解析失败/ 且消息含路径，只 reject 一次
func TestLoad_InvalidJSONError(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, "{bad")
	_, _, err := LoadConfig(LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{},
	})
	if err == nil {
		t.Fatal("expected an error for invalid JSON")
	}
	message := err.Error()
	if !strings.Contains(message, "解析失败") {
		t.Errorf("error missing 解析失败, got: %q", message)
	}
	if !strings.Contains(message, localPath) {
		t.Errorf("error missing path %q, got: %q", localPath, message)
	}
}

// ⑩ env 与文件均 NaN → 默认值 + 恰好一条 warn
func TestLoad_BothInvalidSingleWarn(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":"xyz"}`)
	local, _, warns := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"PORT": "abc"},
	})
	if local.Port != 3000 {
		t.Errorf("port = %d, want 3000", local.Port)
	}
	if len(warns) != 1 {
		t.Fatalf("expected exactly 1 warning, got %d: %v", len(warns), warns)
	}
	if !strings.Contains(warns[0], "配置字段 port") {
		t.Errorf("warning missing field name, got: %q", warns[0])
	}
}

// ⑪ localPath 指向目录（EISDIR）→ 静默跳过不抛
func TestLoad_LocalPathIsDirDefaults(t *testing.T) {
	dir := t.TempDir()
	local, upstream, warns := loadWithWarns(t, LoadOptions{
		LocalPath:    dir,
		UpstreamPath: filepath.Join(dir, "upstream.json"),
		Env:          map[string]string{},
	})
	if !reflect.DeepEqual(local, LocalDefaults) {
		t.Errorf("local = %+v, want %+v", local, LocalDefaults)
	}
	if !reflect.DeepEqual(upstream, UpstreamDefaults) {
		t.Errorf("upstream = %+v, want %+v", upstream, UpstreamDefaults)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// jsNumber: table-driven lock of JS Number() coercion semantics.
func TestJSNumber(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want float64
		ok   bool
	}{
		{"nil", nil, 0, true},
		{"true", true, 1, true},
		{"false", false, 0, true},
		{"empty string", "", 0, true},
		{"whitespace string", "  \t\n ", 0, true},
		{"decimal string", "12.5", 12.5, true},
		{"int string", "42", 42, true},
		{"exponent string", "1e3", 1000, true},
		{"hex lower", "0x10", 16, true},
		{"hex upper", "0X1F", 31, true},
		{"hex with e digit", "0x1e3", 483, true},
		{"binary", "0b101", 5, true},
		{"octal", "0o17", 15, true},
		{"hex underscore between digits", "0x1_0", 16, true},
		{"hex underscore at start", "0x_10", math.NaN(), false},
		{"hex underscore trailing", "0x10_", math.NaN(), false},
		{"hex empty", "0x", math.NaN(), false},
		{"hex hex-float syntax is NaN in JS", "0x1p3", math.NaN(), false},
		{"hex uint64 overflow", "0x10000000000000000", math.Pow(2, 64), true},
		{"infinity", "Infinity", math.Inf(1), true},
		{"plus infinity", "+Infinity", math.Inf(1), true},
		{"minus infinity", "-Infinity", math.Inf(-1), true},
		{"lowercase infinity is NaN", "infinity", math.NaN(), false},
		{"nan spelled", "nan", math.NaN(), false},
		{"overflow to infinity", "1e999", math.Inf(1), true},
		{"underflow to zero", "1e-999", 0, true},
		{"invalid", "abc", math.NaN(), false},
		{"float64 passthrough", 42.5, 42.5, true},
		{"single-element array", []any{"5"}, 5, true},
		{"nested single-element array", []any{[]any{"7"}}, 7, true},
		{"multi-element array", []any{"1", "2"}, math.NaN(), false},
		{"empty array", []any{}, math.NaN(), false},
		{"object", map[string]any{}, math.NaN(), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := jsNumber(tc.in)
			if ok != tc.ok {
				t.Errorf("ok = %v, want %v", ok, tc.ok)
			}
			if !(got == tc.want || (math.IsNaN(got) && math.IsNaN(tc.want))) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// jsString: table-driven lock of JS String() coercion semantics.
func TestJSString(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"nil", nil, "null"},
		{"true", true, "true"},
		{"false", false, "false"},
		{"integral float", 300.0, "300"},
		{"fractional float", 300.5, "300.5"},
		{"zero", 0.0, "0"},
		{"negative", -1.0, "-1"},
		{"large exponent", 1e21, "1e+21"},
		{"small exponent", 1e-7, "1e-7"},
		{"string passthrough", "abc", "abc"},
		{"empty string", "", ""},
		{"string array", []any{"a", "b"}, "a,b"},
		{"number array", []any{1.0, 2.0}, "1,2"},
		{"empty array", []any{}, ""},
		{"array with null", []any{"a", nil}, "a,null"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := jsString(tc.in); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// F12/F13 fidelity: JSON null is a defined value for both pickers.
func TestLoad_NullPortAndNullApiKey(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":null,"apiKey":null}`)
	local, _, _ := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{},
	})
	if local.Port != 0 {
		t.Errorf("port = %d, want 0 (Number(null))", local.Port)
	}
	if local.ApiKey != "null" {
		t.Errorf("apiKey = %q, want %q (String(null))", local.ApiKey, "null")
	}
}

// D13/M5: config.json is read before upstream.json, so when both files
// hold invalid JSON the reported error names config.json only.
func TestLoad_ConfigReadBeforeUpstream(t *testing.T) {
	localPath, upstreamPath := testPaths(t)
	writeFile(t, localPath, "{bad")
	writeFile(t, upstreamPath, "{also-bad")
	_, _, err := LoadConfig(LoadOptions{
		LocalPath:    localPath,
		UpstreamPath: upstreamPath,
		Env:          map[string]string{},
	})
	if err == nil {
		t.Fatal("expected an error for invalid JSON")
	}
	message := err.Error()
	if !strings.Contains(message, localPath) {
		t.Errorf("error should report config.json (read first), got: %q", message)
	}
	if strings.Contains(message, upstreamPath) {
		t.Errorf("error should not report upstream.json, got: %q", message)
	}
}

// All numeric env fields must parse from strings with clamp/fallback.
func TestLoad_EnvNumericFields(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env: map[string]string{
			"MAX_BODY_SIZE_MB":      "200",
			"MODELS_CACHE_TTL_MS":   "30000",
			"HEARTBEAT_INTERVAL_MS": "1000",
		},
	})
	if local.MaxBodySizeMb != 200 {
		t.Errorf("maxBodySizeMb = %d, want 200", local.MaxBodySizeMb)
	}
	if local.ModelsCacheTtlMs != 30000 {
		t.Errorf("modelsCacheTtlMs = %d, want 30000", local.ModelsCacheTtlMs)
	}
	if local.HeartbeatIntervalMs != 1000 {
		t.Errorf("heartbeatIntervalMs = %d, want 1000", local.HeartbeatIntervalMs)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}

	// Invalid numeric env values fall back with a warning naming the field.
	_, _, warns = loadWithWarns(t, LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"MODELS_CACHE_TTL_MS": "abc"},
	})
	messages := strings.Join(warns, "\n")
	if !strings.Contains(messages, "配置字段 modelsCacheTtlMs") {
		t.Errorf("warnings missing field name, got: %q", messages)
	}
	if !strings.Contains(messages, "abc") {
		t.Errorf("warnings missing raw value, got: %q", messages)
	}
}

// clampIdleTimeoutSeconds: direct contract lock for [0,255] clamping.
func TestClampIdleTimeoutSeconds(t *testing.T) {
	clamp := func(raw float64) (int, []string) {
		var warns []string
		return clampIdleTimeoutSeconds(raw, func(m string) { warns = append(warns, m) }), warns
	}
	if got, warns := clamp(300); got != 255 || len(warns) != 1 ||
		!strings.Contains(warns[0], "idleTimeoutSeconds=300") ||
		!strings.Contains(warns[0], "已钳制为 255") {
		t.Errorf("clamp(300) = %d, warns %v", got, warns)
	}
	if got, warns := clamp(255); got != 255 || len(warns) != 0 {
		t.Errorf("clamp(255) = %d, warns %v", got, warns)
	}
	if got, warns := clamp(-1); got != 0 || len(warns) != 1 ||
		!strings.Contains(warns[0], "已钳制为 0") {
		t.Errorf("clamp(-1) = %d, warns %v", got, warns)
	}
	if got, warns := clamp(150); got != 150 || len(warns) != 0 {
		t.Errorf("clamp(150) = %d, warns %v", got, warns)
	}
}
