package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultDataDir               = "/var/lib/verset"
	DefaultHTTPAddr              = ":8080"
	DefaultSSHAddr               = ":2222"
	DefaultBaseURL               = "http://localhost:8080"
	DefaultJJBin                 = "jj"
	DefaultGitBin                = "git"
	DefaultSQLiteBusyTimeoutMS   = 5000
	MinSQLiteBusyTimeoutMS       = 100
	DefaultRepoMapMaxTokens      = 1500
	MinRepoMapMaxTokens          = 256
	MaxRepoMapMaxTokens          = 2048
	DefaultVerifyRunner          = "external_webhook"
	DefaultVerifyEgressPolicy    = "deny_all"
	DefaultMirrorDefaultInterval = 15 * time.Minute
	DefaultLogLevel              = "info"
	DefaultSessionTTLSec         = 86400
	DefaultBlobGCIntervalSec     = 3600
	DefaultBlobGCGraceSec        = 3600
	DefaultSecretScanEnabled     = true
	DefaultMirrorPushEnabled     = false

	dirPerm os.FileMode = 0o750
)

// Config holds the runtime configuration for the Verset control plane.
type Config struct {
	DataDir               string
	HTTPAddr              string
	SSHAddr               string
	BaseURL               string
	JJBin                 string
	GitBin                string
	SQLiteBusyTimeoutMS   int
	RepoMapMaxTokens      int
	VerifyRunner          string
	VerifyEgressPolicy    string
	MirrorDefaultInterval time.Duration
	LogLevel              string

	VerifyWebhookURL      string
	VerifyWebhookSecret   string
	VerifyEgressAllowlist []string
	SessionSecret         string
	SessionTTLSec         int
	AttestationKeyPath    string
	BlobGCIntervalSec     int
	BlobGCGraceSec        int
	SecretScanEnabled     bool
	MirrorPushEnabled     bool
}

// DefaultConfig returns a Config populated with Verset canonical defaults.
func DefaultConfig() *Config {
	return &Config{
		DataDir:               DefaultDataDir,
		HTTPAddr:              DefaultHTTPAddr,
		SSHAddr:               DefaultSSHAddr,
		BaseURL:               DefaultBaseURL,
		JJBin:                 DefaultJJBin,
		GitBin:                DefaultGitBin,
		SQLiteBusyTimeoutMS:   DefaultSQLiteBusyTimeoutMS,
		RepoMapMaxTokens:      DefaultRepoMapMaxTokens,
		VerifyRunner:          DefaultVerifyRunner,
		VerifyEgressPolicy:    DefaultVerifyEgressPolicy,
		MirrorDefaultInterval: DefaultMirrorDefaultInterval,
		LogLevel:              DefaultLogLevel,

		VerifyWebhookURL:      "",
		VerifyWebhookSecret:   "",
		VerifyEgressAllowlist: nil,
		SessionSecret:         "",
		SessionTTLSec:         DefaultSessionTTLSec,
		AttestationKeyPath:    filepath.Join(DefaultDataDir, "keys", "attestation_ed25519.pem"),
		BlobGCIntervalSec:     DefaultBlobGCIntervalSec,
		BlobGCGraceSec:        DefaultBlobGCGraceSec,
		SecretScanEnabled:     DefaultSecretScanEnabled,
		MirrorPushEnabled:     DefaultMirrorPushEnabled,
	}
}

// LoadFromEnv loads configuration from VERSET_* environment variables, applies
// canonical defaults for unset values, and validates the resulting Config.
func LoadFromEnv() (*Config, error) {
	cfg := DefaultConfig()

	loadString := func(envKey string, dst *string) {
		if val, ok := os.LookupEnv(envKey); ok && val != "" {
			*dst = val
		}
	}

	loadString("VERSET_DATA_DIR", &cfg.DataDir)
	loadString("VERSET_HTTP_ADDR", &cfg.HTTPAddr)
	loadString("VERSET_SSH_ADDR", &cfg.SSHAddr)
	loadString("VERSET_BASE_URL", &cfg.BaseURL)
	loadString("VERSET_JJ_BIN", &cfg.JJBin)
	loadString("VERSET_GIT_BIN", &cfg.GitBin)
	loadString("VERSET_VERIFY_RUNNER", &cfg.VerifyRunner)
	loadString("VERSET_VERIFY_EGRESS_POLICY", &cfg.VerifyEgressPolicy)
	loadString("VERSET_LOG_LEVEL", &cfg.LogLevel)

	// Recompute default attestation key path from resolved DataDir before applying explicit override.
	cfg.AttestationKeyPath = filepath.Join(cfg.DataDir, "keys", "attestation_ed25519.pem")

	loadString("VERSET_VERIFY_WEBHOOK_URL", &cfg.VerifyWebhookURL)
	loadString("VERSET_VERIFY_WEBHOOK_SECRET", &cfg.VerifyWebhookSecret)
	loadString("VERSET_SESSION_SECRET", &cfg.SessionSecret)
	loadString("VERSET_ATTESTATION_KEY_PATH", &cfg.AttestationKeyPath)

	if val, ok := os.LookupEnv("VERSET_VERIFY_EGRESS_ALLOWLIST"); ok && strings.TrimSpace(val) != "" {
		parts := strings.Split(val, ",")
		var allowlist []string
		for _, p := range parts {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				allowlist = append(allowlist, trimmed)
			}
		}
		if len(allowlist) > 0 {
			cfg.VerifyEgressAllowlist = allowlist
		}
	}

	if val, ok := os.LookupEnv("VERSET_SQLITE_BUSY_TIMEOUT_MS"); ok && val != "" {
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("config: invalid VERSET_SQLITE_BUSY_TIMEOUT_MS %q: %w", val, err)
		}
		cfg.SQLiteBusyTimeoutMS = n
	}

	if val, ok := os.LookupEnv("VERSET_REPOMAP_MAX_TOKENS"); ok && val != "" {
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("config: invalid VERSET_REPOMAP_MAX_TOKENS %q: %w", val, err)
		}
		cfg.RepoMapMaxTokens = n
	}

	if val, ok := os.LookupEnv("VERSET_MIRROR_DEFAULT_INTERVAL"); ok && val != "" {
		d, err := time.ParseDuration(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("config: invalid VERSET_MIRROR_DEFAULT_INTERVAL %q: %w", val, err)
		}
		cfg.MirrorDefaultInterval = d
	}

	if val, ok := os.LookupEnv("VERSET_SESSION_TTL_SEC"); ok && val != "" {
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("config: invalid VERSET_SESSION_TTL_SEC %q: %w", val, err)
		}
		cfg.SessionTTLSec = n
	}

	if val, ok := os.LookupEnv("VERSET_BLOB_GC_INTERVAL_SEC"); ok && val != "" {
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("config: invalid VERSET_BLOB_GC_INTERVAL_SEC %q: %w", val, err)
		}
		cfg.BlobGCIntervalSec = n
	}

	if val, ok := os.LookupEnv("VERSET_BLOB_GC_GRACE_SEC"); ok && val != "" {
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("config: invalid VERSET_BLOB_GC_GRACE_SEC %q: %w", val, err)
		}
		cfg.BlobGCGraceSec = n
	}

	if val, ok := os.LookupEnv("VERSET_SECRET_SCAN_ENABLED"); ok && val != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("config: invalid VERSET_SECRET_SCAN_ENABLED %q: %w", val, err)
		}
		cfg.SecretScanEnabled = b
	}

	if val, ok := os.LookupEnv("VERSET_MIRROR_PUSH_ENABLED"); ok && val != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("config: invalid VERSET_MIRROR_PUSH_ENABLED %q: %w", val, err)
		}
		cfg.MirrorPushEnabled = b
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate checks all configuration fields against Verset invariants.
func (c *Config) Validate() error {
	if c == nil {
		return errors.New("config: nil configuration")
	}

	var errs []error

	if strings.TrimSpace(c.DataDir) == "" {
		errs = append(errs, errors.New("VERSET_DATA_DIR must not be empty"))
	}
	if err := validateListenAddr("VERSET_HTTP_ADDR", c.HTTPAddr); err != nil {
		errs = append(errs, err)
	}
	if err := validateListenAddr("VERSET_SSH_ADDR", c.SSHAddr); err != nil {
		errs = append(errs, err)
	}
	if err := validateBaseURL(c.BaseURL); err != nil {
		errs = append(errs, err)
	}
	if strings.TrimSpace(c.JJBin) == "" {
		errs = append(errs, errors.New("VERSET_JJ_BIN must not be empty"))
	}
	if strings.TrimSpace(c.GitBin) == "" {
		errs = append(errs, errors.New("VERSET_GIT_BIN must not be empty"))
	}
	if c.SQLiteBusyTimeoutMS < MinSQLiteBusyTimeoutMS {
		errs = append(errs, fmt.Errorf("VERSET_SQLITE_BUSY_TIMEOUT_MS must be >= %d, got %d", MinSQLiteBusyTimeoutMS, c.SQLiteBusyTimeoutMS))
	}
	if c.RepoMapMaxTokens < MinRepoMapMaxTokens || c.RepoMapMaxTokens > MaxRepoMapMaxTokens {
		errs = append(errs, fmt.Errorf("VERSET_REPOMAP_MAX_TOKENS must be in [%d, %d], got %d", MinRepoMapMaxTokens, MaxRepoMapMaxTokens, c.RepoMapMaxTokens))
	}
	switch c.VerifyRunner {
	case "rootless_container", "dagger", "external_webhook":
	default:
		errs = append(errs, fmt.Errorf("VERSET_VERIFY_RUNNER must be one of rootless_container, dagger, external_webhook; got %q", c.VerifyRunner))
	}
	switch c.VerifyEgressPolicy {
	case "deny_all", "allowlist":
	default:
		errs = append(errs, fmt.Errorf("VERSET_VERIFY_EGRESS_POLICY must be one of deny_all, allowlist; got %q", c.VerifyEgressPolicy))
	}
	if c.MirrorDefaultInterval < 0 {
		errs = append(errs, fmt.Errorf("VERSET_MIRROR_DEFAULT_INTERVAL must be >= 0, got %s", c.MirrorDefaultInterval))
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("VERSET_LOG_LEVEL must be one of debug, info, warn, error; got %q", c.LogLevel))
	}
	if strings.TrimSpace(c.VerifyWebhookURL) != "" {
		if err := validateHTTPURL("VERSET_VERIFY_WEBHOOK_URL", c.VerifyWebhookURL); err != nil {
			errs = append(errs, err)
		}
	}
	if c.SessionTTLSec <= 0 {
		errs = append(errs, fmt.Errorf("VERSET_SESSION_TTL_SEC must be > 0, got %d", c.SessionTTLSec))
	}
	if c.BlobGCIntervalSec < 0 {
		errs = append(errs, fmt.Errorf("VERSET_BLOB_GC_INTERVAL_SEC must be >= 0, got %d", c.BlobGCIntervalSec))
	}
	if c.BlobGCGraceSec < 0 {
		errs = append(errs, fmt.Errorf("VERSET_BLOB_GC_GRACE_SEC must be >= 0, got %d", c.BlobGCGraceSec))
	}

	return errors.Join(errs...)
}

func validateListenAddr(name, addr string) error {
	if strings.TrimSpace(addr) == "" {
		return fmt.Errorf("%s must not be empty", name)
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s %q must be host:port: %w", name, addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return fmt.Errorf("%s has invalid port %q", name, portStr)
	}
	return nil
}

func validateBaseURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("VERSET_BASE_URL must not be empty")
	}
	return validateHTTPURL("VERSET_BASE_URL", raw)
}

func validateHTTPURL(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s %q is invalid: %w", name, raw, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s %q must have http or https scheme and non-empty host", name, raw)
	}
	return nil
}

// DBPath returns the canonical SQLite database file path ($VERSET_DATA_DIR/db/verset.db).
func (c *Config) DBPath() string {
	return filepath.Join(c.DataDir, "db", "verset.db")
}

// ReposDir returns the repository storage root ($VERSET_DATA_DIR/repos).
func (c *Config) ReposDir() string {
	return filepath.Join(c.DataDir, "repos")
}

// BlobsDir returns the content-addressed blob storage root ($VERSET_DATA_DIR/blobs).
func (c *Config) BlobsDir() string {
	return filepath.Join(c.DataDir, "blobs")
}

// BlobsSHA256Dir returns the SHA-256 sharded blob directory ($VERSET_DATA_DIR/blobs/sha256).
func (c *Config) BlobsSHA256Dir() string {
	return filepath.Join(c.DataDir, "blobs", "sha256")
}

// TmpDir returns the scratch workspace and upload staging root ($VERSET_DATA_DIR/tmp).
func (c *Config) TmpDir() string {
	return filepath.Join(c.DataDir, "tmp")
}

// BackupsDir returns the pre-migration SQLite backup directory ($VERSET_DATA_DIR/backups).
func (c *Config) BackupsDir() string {
	return filepath.Join(c.DataDir, "backups")
}

// KeysDir returns the cryptographic key material directory ($VERSET_DATA_DIR/keys).
func (c *Config) KeysDir() string {
	return filepath.Join(c.DataDir, "keys")
}

// EffectiveAttestationKeyPath returns the resolved attestation signing key path,
// falling back to <DataDir>/keys/attestation_ed25519.pem if AttestationKeyPath is
// unset or still points at the un-overridden DefaultDataDir default after DataDir changed.
func (c *Config) EffectiveAttestationKeyPath() string {
	defaultGlobal := filepath.Join(DefaultDataDir, "keys", "attestation_ed25519.pem")
	if strings.TrimSpace(c.AttestationKeyPath) == "" ||
		(c.DataDir != DefaultDataDir && c.AttestationKeyPath == defaultGlobal) {
		return filepath.Join(c.DataDir, "keys", "attestation_ed25519.pem")
	}
	return c.AttestationKeyPath
}

// EnsureDataDirs creates the canonical $VERSET_DATA_DIR directory layout with 0750 permissions.
func (c *Config) EnsureDataDirs() error {
	if c == nil || strings.TrimSpace(c.DataDir) == "" {
		return errors.New("config: VERSET_DATA_DIR must not be empty")
	}

	dirs := []string{
		c.DataDir,
		filepath.Dir(c.DBPath()),
		c.ReposDir(),
		c.BlobsSHA256Dir(),
		c.TmpDir(),
		c.BackupsDir(),
		c.KeysDir(),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, dirPerm); err != nil {
			return fmt.Errorf("config: create directory %q: %w", dir, err)
		}
	}
	return nil
}
