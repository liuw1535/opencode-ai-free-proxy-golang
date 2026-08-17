package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"opencode-ai-free-proxy-golang/internal/config"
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
func loadWithWarns(t *testing.T, opts config.LoadOptions) (config.LocalConfig, config.UpstreamConfig, []string) {
	t.Helper()
	var warns []string
	opts.Warn = func(msg string) { warns = append(warns, msg) }
	local, upstream, err := config.LoadConfig(opts)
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
	local, upstream, warns := loadWithWarns(t, config.LoadOptions{
		LocalPath:    localPath,
		UpstreamPath: upstreamPath,
		Env:          map[string]string{},
	})
	if !reflect.DeepEqual(local, config.LocalDefaults) {
		t.Errorf("local = %+v, want %+v", local, config.LocalDefaults)
	}
	if !reflect.DeepEqual(upstream, config.UpstreamDefaults) {
		t.Errorf("upstream = %+v, want %+v", upstream, config.UpstreamDefaults)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// ② 文件仅 {port:4000} → port 4000，其余默认
func TestLoad_FilePort4000(t *testing.T) {
	localPath, upstreamPath := testPaths(t)
	writeFile(t, localPath, `{"port":4000}`)
	local, upstream, _ := loadWithWarns(t, config.LoadOptions{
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
	if !reflect.DeepEqual(upstream, config.UpstreamDefaults) {
		t.Errorf("upstream = %+v, want %+v", upstream, config.UpstreamDefaults)
	}
}

// ③ env PORT=5000 + 文件 4000 → 5000（字段级覆盖）
func TestLoad_EnvPortBeatsFile(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":4000,"apiKey":"from-file"}`)
	local, _, _ := loadWithWarns(t, config.LoadOptions{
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
	local, _, _ := loadWithWarns(t, config.LoadOptions{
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
	local, _, warns := loadWithWarns(t, config.LoadOptions{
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
	local, _, warns := loadWithWarns(t, config.LoadOptions{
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
	local, _, warns := loadWithWarns(t, config.LoadOptions{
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

// ⑦a idleTimeout env 300 → 300（Go 版无 0-255 钳制，原样使用）
func TestLoad_IdleTimeoutNoUpperClamp(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, config.LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"IDLE_TIMEOUT_SECONDS": "300"},
	})
	if local.IdleTimeoutSeconds != 300 {
		t.Errorf("idleTimeoutSeconds = %d, want 300", local.IdleTimeoutSeconds)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// ⑦b idleTimeout env 255 → 255 无告警
func TestLoad_IdleTimeoutNoClamp(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, config.LoadOptions{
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

// ⑦c idleTimeout env -1 → -1（负值原样保留，服务端按 0 禁用处理）
func TestLoad_IdleTimeoutNegativeAllowed(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, config.LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"IDLE_TIMEOUT_SECONDS": "-1"},
	})
	if local.IdleTimeoutSeconds != -1 {
		t.Errorf("idleTimeoutSeconds = %d, want -1", local.IdleTimeoutSeconds)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// ⑧ 路径不存在 → 默认值
func TestLoad_MissingPathsDefaults(t *testing.T) {
	dir := t.TempDir()
	local, upstream, warns := loadWithWarns(t, config.LoadOptions{
		LocalPath:    filepath.Join(dir, "missing-config.json"),
		UpstreamPath: filepath.Join(dir, "missing-upstream.json"),
		Env:          map[string]string{},
	})
	if !reflect.DeepEqual(local, config.LocalDefaults) {
		t.Errorf("local = %+v, want %+v", local, config.LocalDefaults)
	}
	if !reflect.DeepEqual(upstream, config.UpstreamDefaults) {
		t.Errorf("upstream = %+v, want %+v", upstream, config.UpstreamDefaults)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// ⑨ 文件内容 "{bad" → 抛 /解析失败/ 且消息含路径，只 reject 一次
func TestLoad_InvalidJSONError(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, "{bad")
	_, _, err := config.LoadConfig(config.LoadOptions{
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

// ⑩ env 与文件均无法解析 → 默认值 + 恰好一条 warn
func TestLoad_BothInvalidSingleWarn(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":"xyz"}`)
	local, _, warns := loadWithWarns(t, config.LoadOptions{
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

// ⑩b env PORT="abc" + 文件 5000 → 回退 3000 + 一条 warn（env 已显式设置但
// 非法，不再下沉到文件值，避免掩盖笔误）
func TestLoad_EnvPortInvalidBeatsFile(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":5000}`)
	local, _, warns := loadWithWarns(t, config.LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{"PORT": "abc"},
	})
	if local.Port != 3000 {
		t.Errorf("port = %d, want 3000", local.Port)
	}
	if len(warns) != 1 {
		t.Fatalf("expected exactly 1 warning, got %d: %v", len(warns), warns)
	}
	if !strings.Contains(warns[0], "abc") {
		t.Errorf("warning missing raw value, got: %q", warns[0])
	}
}

// ⑪ localPath 指向目录（EISDIR）→ 静默跳过不抛
func TestLoad_LocalPathIsDirDefaults(t *testing.T) {
	dir := t.TempDir()
	local, upstream, warns := loadWithWarns(t, config.LoadOptions{
		LocalPath:    dir,
		UpstreamPath: filepath.Join(dir, "upstream.json"),
		Env:          map[string]string{},
	})
	if !reflect.DeepEqual(local, config.LocalDefaults) {
		t.Errorf("local = %+v, want %+v", local, config.LocalDefaults)
	}
	if !reflect.DeepEqual(upstream, config.UpstreamDefaults) {
		t.Errorf("upstream = %+v, want %+v", upstream, config.UpstreamDefaults)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// JSON null 视为未设置：port 回退默认值 3000，apiKey 回退默认空串，无警告
func TestLoad_NullValuesCountAsMissing(t *testing.T) {
	localPath, _ := testPaths(t)
	writeFile(t, localPath, `{"port":null,"apiKey":null,"maxBodySizeMb":null}`)
	local, _, warns := loadWithWarns(t, config.LoadOptions{
		LocalPath: localPath,
		Env:       map[string]string{},
	})
	if local.Port != 3000 {
		t.Errorf("port = %d, want 3000 (null counts as missing)", local.Port)
	}
	if local.ApiKey != "" {
		t.Errorf("apiKey = %q, want empty (null counts as missing)", local.ApiKey)
	}
	if local.MaxBodySizeMb != 100 {
		t.Errorf("maxBodySizeMb = %d, want 100 (null counts as missing)", local.MaxBodySizeMb)
	}
	if len(warns) != 0 {
		t.Errorf("unexpected warnings: %v", warns)
	}
}

// D13/M5: config.json is read before upstream.json, so when both files
// hold invalid JSON the reported error names config.json only.
func TestLoad_ConfigReadBeforeUpstream(t *testing.T) {
	localPath, upstreamPath := testPaths(t)
	writeFile(t, localPath, "{bad")
	writeFile(t, upstreamPath, "{also-bad")
	_, _, err := config.LoadConfig(config.LoadOptions{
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

// All numeric env fields must parse from strings with fallback.
func TestLoad_EnvNumericFields(t *testing.T) {
	localPath, _ := testPaths(t)
	local, _, warns := loadWithWarns(t, config.LoadOptions{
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
	_, _, warns = loadWithWarns(t, config.LoadOptions{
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
