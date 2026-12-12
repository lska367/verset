package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func clearVersetEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"VERSET_DATA_DIR",
		"VERSET_HTTP_ADDR",
		"VERSET_SSH_ADDR",
		"VERSET_BASE_URL",
		"VERSET_JJ_BIN",
		"VERSET_GIT_BIN",
		"VERSET_SQLITE_BUSY_TIMEOUT_MS",
		"VERSET_REPOMAP_MAX_TOKENS",
		"VERSET_VERIFY_RUNNER",
		"VERSET_VERIFY_EGRESS_POLICY",
		"VERSET_MIRROR_DEFAULT_INTERVAL",
		"VERSET_LOG_LEVEL",
	}
	for _, k := range keys {
		t.Setenv(k, "")
	}
}

func TestLoadFromEnvDefaults(t *testing.T) {
	clearVersetEnv(t)

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv() unexpected error: %v", err)
	}

	if cfg.DataDir != DefaultDataDir {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, DefaultDataDir)
	}
	if cfg.HTTPAddr != DefaultHTTPAddr {
		t.Errorf("HTTPAddr = %q, want %q", cfg.HTTPAddr, DefaultHTTPAddr)
	}
	if cfg.SSHAddr != DefaultSSHAddr {
		t.Errorf("SSHAddr = %q, want %q", cfg.SSHAddr, DefaultSSHAddr)
	}
	if cfg.BaseURL != DefaultBaseURL {
		t.Errorf("BaseURL = %q, want %q", cfg.BaseURL, DefaultBaseURL)
	}
	if cfg.JJBin != DefaultJJBin {
		t.Errorf("JJBin = %q, want %q", cfg.JJBin, DefaultJJBin)
	}
	if cfg.GitBin != DefaultGitBin {
		t.Errorf("GitBin = %q, want %q", cfg.GitBin, DefaultGitBin)
	}
	if cfg.SQLiteBusyTimeoutMS != 5000 {
		t.Errorf("SQLiteBusyTimeoutMS = %d, want 5000", cfg.SQLiteBusyTimeoutMS)
	}
	if cfg.RepoMapMaxTokens != 1500 {
		t.Errorf("RepoMapMaxTokens = %d, want 1500", cfg.RepoMapMaxTokens)
	}
	if cfg.VerifyRunner != "external_webhook" {
		t.Errorf("VerifyRunner = %q, want external_webhook", cfg.VerifyRunner)
	}
	if cfg.VerifyEgressPolicy != "deny_all" {
		t.Errorf("VerifyEgressPolicy = %q, want deny_all", cfg.VerifyEgressPolicy)
	}
	if cfg.MirrorDefaultInterval != 15*time.Minute {
		t.Errorf("MirrorDefaultInterval = %s, want 15m", cfg.MirrorDefaultInterval)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want info", cfg.LogLevel)
	}

	if got, want := cfg.DBPath(), filepath.Join(DefaultDataDir, "db", "verset.db"); got != want {
		t.Errorf("DBPath() = %q, want %q", got, want)
	}
	if got, want := cfg.ReposDir(), filepath.Join(DefaultDataDir, "repos"); got != want {
		t.Errorf("ReposDir() = %q, want %q", got, want)
	}
	if got, want := cfg.BlobsDir(), filepath.Join(DefaultDataDir, "blobs"); got != want {
		t.Errorf("BlobsDir() = %q, want %q", got, want)
	}
	if got, want := cfg.TmpDir(), filepath.Join(DefaultDataDir, "tmp"); got != want {
		t.Errorf("TmpDir() = %q, want %q", got, want)
	}
	if got, want := cfg.BackupsDir(), filepath.Join(DefaultDataDir, "backups"); got != want {
		t.Errorf("BackupsDir() = %q, want %q", got, want)
	}
}

func TestLoadFromEnvOverrides(t *testing.T) {
	clearVersetEnv(t)

	t.Setenv("VERSET_DATA_DIR", "/srv/verset")
	t.Setenv("VERSET_HTTP_ADDR", "127.0.0.1:9080")
	t.Setenv("VERSET_SSH_ADDR", "0.0.0.0:2223")
	t.Setenv("VERSET_BASE_URL", "https://verset.internal:9080")
	t.Setenv("VERSET_JJ_BIN", "/usr/local/bin/jj")
	t.Setenv("VERSET_GIT_BIN", "/usr/bin/git")
	t.Setenv("VERSET_SQLITE_BUSY_TIMEOUT_MS", "100")
	t.Setenv("VERSET_REPOMAP_MAX_TOKENS", "2048")
	t.Setenv("VERSET_VERIFY_RUNNER", "dagger")
	t.Setenv("VERSET_VERIFY_EGRESS_POLICY", "allowlist")
	t.Setenv("VERSET_MIRROR_DEFAULT_INTERVAL", "0")
	t.Setenv("VERSET_LOG_LEVEL", "debug")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv() unexpected error: %v", err)
	}

	if cfg.DataDir != "/srv/verset" {
		t.Errorf("DataDir = %q", cfg.DataDir)
	}
	if cfg.HTTPAddr != "127.0.0.1:9080" {
		t.Errorf("HTTPAddr = %q", cfg.HTTPAddr)
	}
	if cfg.SSHAddr != "0.0.0.0:2223" {
		t.Errorf("SSHAddr = %q", cfg.SSHAddr)
	}
	if cfg.BaseURL != "https://verset.internal:9080" {
		t.Errorf("BaseURL = %q", cfg.BaseURL)
	}
	if cfg.JJBin != "/usr/local/bin/jj" {
		t.Errorf("JJBin = %q", cfg.JJBin)
	}
	if cfg.GitBin != "/usr/bin/git" {
		t.Errorf("GitBin = %q", cfg.GitBin)
	}
	if cfg.SQLiteBusyTimeoutMS != 100 {
		t.Errorf("SQLiteBusyTimeoutMS = %d", cfg.SQLiteBusyTimeoutMS)
	}
	if cfg.RepoMapMaxTokens != 2048 {
		t.Errorf("RepoMapMaxTokens = %d", cfg.RepoMapMaxTokens)
	}
	if cfg.VerifyRunner != "dagger" {
		t.Errorf("VerifyRunner = %q", cfg.VerifyRunner)
	}
	if cfg.VerifyEgressPolicy != "allowlist" {
		t.Errorf("VerifyEgressPolicy = %q", cfg.VerifyEgressPolicy)
	}
	if cfg.MirrorDefaultInterval != 0 {
		t.Errorf("MirrorDefaultInterval = %s", cfg.MirrorDefaultInterval)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q", cfg.LogLevel)
	}
	if got, want := cfg.DBPath(), "/srv/verset/db/verset.db"; got != want {
		t.Errorf("DBPath() = %q, want %q", got, want)
	}
}

func TestLoadFromEnvBoundaryAndInvalidValues(t *testing.T) {
	validBoundaries := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "min_repomap_tokens_and_min_busy_timeout",
			env: map[string]string{
				"VERSET_SQLITE_BUSY_TIMEOUT_MS": "100",
				"VERSET_REPOMAP_MAX_TOKENS":     "256",
				"VERSET_VERIFY_RUNNER":          "rootless_container",
				"VERSET_LOG_LEVEL":              "warn",
			},
		},
		{
			name: "max_repomap_tokens_and_error_log_level",
			env: map[string]string{
				"VERSET_REPOMAP_MAX_TOKENS":      "2048",
				"VERSET_MIRROR_DEFAULT_INTERVAL": "30s",
				"VERSET_LOG_LEVEL":               "error",
			},
		},
	}

	for _, tc := range validBoundaries {
		t.Run(tc.name, func(t *testing.T) {
			clearVersetEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := LoadFromEnv(); err != nil {
				t.Fatalf("expected valid boundary config, got error: %v", err)
			}
		})
	}

	invalidCases := []struct {
		name string
		key  string
		val  string
	}{
		{name: "blank_data_dir", key: "VERSET_DATA_DIR", val: "   "},
		{name: "bad_http_addr", key: "VERSET_HTTP_ADDR", val: "8080"},
		{name: "bad_ssh_addr_port", key: "VERSET_SSH_ADDR", val: ":70000"},
		{name: "bad_base_url_scheme", key: "VERSET_BASE_URL", val: "ftp://example.com"},
		{name: "bad_base_url_host", key: "VERSET_BASE_URL", val: "http://"},
		{name: "blank_jj_bin", key: "VERSET_JJ_BIN", val: "  "},
		{name: "blank_git_bin", key: "VERSET_GIT_BIN", val: "  "},
		{name: "busy_timeout_non_int", key: "VERSET_SQLITE_BUSY_TIMEOUT_MS", val: "fast"},
		{name: "busy_timeout_too_low", key: "VERSET_SQLITE_BUSY_TIMEOUT_MS", val: "99"},
		{name: "repomap_non_int", key: "VERSET_REPOMAP_MAX_TOKENS", val: "1.5k"},
		{name: "repomap_below_min", key: "VERSET_REPOMAP_MAX_TOKENS", val: "255"},
		{name: "repomap_above_max", key: "VERSET_REPOMAP_MAX_TOKENS", val: "2049"},
		{name: "unknown_verify_runner", key: "VERSET_VERIFY_RUNNER", val: "firecracker"},
		{name: "unknown_egress_policy", key: "VERSET_VERIFY_EGRESS_POLICY", val: "allow_all"},
		{name: "bad_mirror_interval", key: "VERSET_MIRROR_DEFAULT_INTERVAL", val: "15minutes"},
		{name: "negative_mirror_interval", key: "VERSET_MIRROR_DEFAULT_INTERVAL", val: "-1m"},
		{name: "unknown_log_level", key: "VERSET_LOG_LEVEL", val: "trace"},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			clearVersetEnv(t)
			t.Setenv(tc.key, tc.val)
			if _, err := LoadFromEnv(); err == nil {
				t.Fatalf("expected error for %s=%q, got nil", tc.key, tc.val)
			}
		})
	}
}

func TestConfigValidateNilAndEmpty(t *testing.T) {
	var nilCfg *Config
	if err := nilCfg.Validate(); err == nil {
		t.Fatal("nil Config.Validate() expected error")
	}

	emptyCfg := &Config{}
	if err := emptyCfg.Validate(); err == nil {
		t.Fatal("empty Config.Validate() expected error")
	}
}

func TestEnsureDataDirs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "verset-data")
	cfg := DefaultConfig()
	cfg.DataDir = root

	if err := cfg.EnsureDataDirs(); err != nil {
		t.Fatalf("EnsureDataDirs() unexpected error: %v", err)
	}

	expectedDirs := []string{
		root,
		filepath.Join(root, "db"),
		filepath.Join(root, "repos"),
		filepath.Join(root, "blobs", "sha256"),
		filepath.Join(root, "tmp"),
		filepath.Join(root, "backups"),
	}

	for _, dir := range expectedDirs {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("os.Stat(%q) error: %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("%q is not a directory", dir)
		}
		if perm := info.Mode().Perm(); perm&0o027 != 0 {
			t.Errorf("directory %q permissions %o are overly permissive (expected 0750 or stricter)", dir, perm)
		}
	}

	// Ensure idempotency on second call.
	if err := cfg.EnsureDataDirs(); err != nil {
		t.Fatalf("EnsureDataDirs() second call unexpected error: %v", err)
	}
}
