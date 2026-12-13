package auth_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

func TestIsReadDeniedAndValidateReadPath(t *testing.T) {
	denyGlobs := []string{".env*", "**/.env.*", "**/*.pem", "**/*.key", "secrets/**", "**/credentials.json"}

	deniedCases := []struct {
		name  string
		path  string
		globs []string
	}{
		{"empty path", "", nil},
		{"dot path", ".", nil},
		{"parent traversal root", "../.env", nil},
		{"parent traversal nested", "src/../../etc/passwd", nil},
		{"parent traversal resolving inside repo", "src/../README.md", nil},
		{"absolute path", "/etc/passwd", nil},
		{"backslash separator", `secrets\prod.pem`, nil},
		{"nul byte", "src/main.go\x00.txt", nil},
		{"root .env", ".env", denyGlobs},
		{"root .env.local", ".env.local", denyGlobs},
		{"dot-slash .env", "./.env.production", denyGlobs},
		{"nested .env.prod", "deploy/api/.env.prod", denyGlobs},
		{"root pem", "server.pem", denyGlobs},
		{"nested pem", "certs/prod/server.pem", denyGlobs},
		{"nested key", "tls/private.key", denyGlobs},
		{"secrets subtree file", "secrets/db.password", denyGlobs},
		{"secrets directory itself", "secrets", denyGlobs},
		{"credentials file", "ops/gcp/credentials.json", denyGlobs},
		{"leading slash in glob pattern", ".env.staging", []string{"/.env*"}},
		{"leading dot-slash in glob pattern", "a/b/cert.pem", []string{"./**/*.pem"}},
	}

	for _, tc := range deniedCases {
		t.Run("deny/"+tc.name, func(t *testing.T) {
			if !auth.IsReadDenied(tc.path, tc.globs) {
				t.Fatalf("IsReadDenied(%q, %v) = false, want true", tc.path, tc.globs)
			}
			if _, err := auth.ValidateReadPath(tc.path, tc.globs); !errors.Is(err, domain.ErrPathDenied) {
				t.Fatalf("ValidateReadPath(%q) err = %v, want ErrPathDenied", tc.path, err)
			}
		})
	}

	allowedCases := []struct {
		name      string
		path      string
		globs     []string
		wantClean string
	}{
		{"normal source file", "internal/auth/rbac.go", denyGlobs, "internal/auth/rbac.go"},
		{"dot-slash source file", "./src/main.go", denyGlobs, "src/main.go"},
		{"readme with nil globs", "README.md", nil, "README.md"},
		{"env in filename but not dotfile", "pkg/env_config.go", denyGlobs, "pkg/env_config.go"},
		{"pem parser source", "crypto/pem_reader.go", denyGlobs, "crypto/pem_reader.go"},
		{"AGENTS.md readable", "AGENTS.md", denyGlobs, "AGENTS.md"},
	}

	for _, tc := range allowedCases {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if auth.IsReadDenied(tc.path, tc.globs) {
				t.Fatalf("IsReadDenied(%q, %v) = true, want false", tc.path, tc.globs)
			}
			got, err := auth.ValidateReadPath(tc.path, tc.globs)
			if err != nil || got != tc.wantClean {
				t.Fatalf("ValidateReadPath(%q) = (%q, %v), want (%q, nil)", tc.path, got, err, tc.wantClean)
			}
		})
	}
}

func TestScanSecretsDetectsHighConfidencePatternsAndRedacts(t *testing.T) {
	realVSC, _, _, err := auth.GenerateToken(domain.TokenPrefixAgentCapability)
	if err != nil {
		t.Fatalf("GenerateToken(vsc_): %v", err)
	}
	realVSP, _, _, err := auth.GenerateToken(domain.TokenPrefixHumanCLIPAT)
	if err != nil {
		t.Fatalf("GenerateToken(vsp_): %v", err)
	}

	// Build synthetic high-confidence tokens dynamically so no static secret scanner misreads test literals.
	awsKey := "AKIA" + "Z9K8M7N6P5Q4R3S2"
	ghpTok := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	ghoTok := "gho_" + "1234567890AbCdEfGhIjKlMnOpQrStUvWxYz"
	ghuTok := "ghu_" + "ZyXwVuTsRqPoNmLkJiHgFeDcBa0987654321"
	ghsTok := "ghs_" + "MnOpQrStUvWxYz0123456789AbCdEfGhIjKl"
	ghFine := "github_pat_" + "11ABCDEFG0123456789_ZyXwVuTsRqPoNmLkJiHgFeDcBa0123456789"
	antKey := "sk-ant-" + "api03-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-"
	oaiKey := "sk-proj-" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCd-"
	pemRSA := "-----BEGIN " + "RSA PRIVATE KEY-----"
	pemEC := "-----BEGIN " + "EC PRIVATE KEY-----"
	pemSSH := "-----BEGIN " + "OPENSSH PRIVATE KEY-----"
	pemDSA := "-----BEGIN " + "DSA PRIVATE KEY-----"
	pemBare := "-----BEGIN " + "PRIVATE KEY-----"
	slackBot := "xoxb-" + "123456789012-1234567890123-AbCdEfGhIjKlMnOpQrStUvWx"
	slackUser := "xoxp-" + "999888777666-111222333444-MnOpQrStUvWxYz0123456789"
	stripeLive := "sk_live_" + "51AbCdEfGhIjKlMnOpQrStUvWxYz012345"
	stripeRestr := "rk_live_" + "51ZyXwVuTsRqPoNmLkJiHgFeDcBa098765"
	googleKey := "AIza" + "SyAbCdEfGhIjKlMnOpQrStUvWxYz012345-"

	cases := []struct {
		name           string
		rawSecret      string
		wantRuleID     string
		wantPreviewPfx string
	}{
		{"aws access key", awsKey, "aws-access-key-id", "AKIA****..."},
		{"github ghp", ghpTok, "github-token", "ghp_****..."},
		{"github gho", ghoTok, "github-token", "gho_****..."},
		{"github ghu", ghuTok, "github-token", "ghu_****..."},
		{"github ghs", ghsTok, "github-token", "ghs_****..."},
		{"github fine-grained pat", ghFine, "github-fine-grained-pat", "github_pat_****..."},
		{"verset vsc", realVSC, "verset-token", "vsc_****..."},
		{"verset vsp", realVSP, "verset-token", "vsp_****..."},
		{"anthropic key", antKey, "anthropic-api-key", "sk-ant-****..."},
		{"openai proj key", oaiKey, "openai-api-key", "sk-proj-****..."},
		{"pem rsa", pemRSA, "private-key-pem", "-----BEGIN **** PRIVATE KEY-----"},
		{"pem ec", pemEC, "private-key-pem", "-----BEGIN **** PRIVATE KEY-----"},
		{"pem openssh", pemSSH, "private-key-pem", "-----BEGIN **** PRIVATE KEY-----"},
		{"pem dsa", pemDSA, "private-key-pem", "-----BEGIN **** PRIVATE KEY-----"},
		{"pem bare", pemBare, "private-key-pem", "-----BEGIN **** PRIVATE KEY-----"},
		{"slack xoxb", slackBot, "slack-token", "xoxb-****..."},
		{"slack xoxp", slackUser, "slack-token", "xoxp-****..."},
		{"stripe sk_live", stripeLive, "stripe-live-key", "sk_live_****..."},
		{"stripe rk_live", stripeRestr, "stripe-live-key", "rk_live_****..."},
		{"google api key", googleKey, "google-api-key", "AIza****..."},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := []byte("line 1 safe\nsecret = \"" + tc.rawSecret + "\"\nline 3 safe\n")
			findings := auth.ScanSecrets(content, "config/app.toml")
			if len(findings) != 1 {
				t.Fatalf("ScanSecrets(%s) returned %d findings (%+v), want 1", tc.name, len(findings), findings)
			}
			f := findings[0]
			if f.RuleID != tc.wantRuleID {
				t.Fatalf("RuleID = %q, want %q", f.RuleID, tc.wantRuleID)
			}
			if f.Path != "config/app.toml" || f.Line != 2 {
				t.Fatalf("Path/Line = (%q, %d), want (config/app.toml, 2)", f.Path, f.Line)
			}
			if f.MatchPreview != tc.wantPreviewPfx {
				t.Fatalf("MatchPreview = %q, want %q", f.MatchPreview, tc.wantPreviewPfx)
			}
			if strings.Contains(f.MatchPreview, tc.rawSecret) {
				t.Fatalf("MatchPreview leaked raw secret: %q", f.MatchPreview)
			}
			if f.Description == "" {
				t.Fatal("expected non-empty Description")
			}

			// Verify ScanFirstSecret convenience wrapper agrees.
			rID, prev, found := auth.ScanFirstSecret(content, "config/app.toml")
			if !found || rID != tc.wantRuleID || prev != tc.wantPreviewPfx {
				t.Fatalf("ScanFirstSecret = (%q, %q, %v), want (%q, %q, true)", rID, prev, found, tc.wantRuleID, tc.wantPreviewPfx)
			}
		})
	}
}

func TestScanSecretsSkipsBinaryGitAndPlaceholders(t *testing.T) {
	awsKey := "AKIA" + "Z9K8M7N6P5Q4R3S2"

	// 1. Empty input.
	if findings := auth.ScanSecrets(nil, "a.go"); len(findings) != 0 {
		t.Fatalf("empty input findings = %+v", findings)
	}

	// 2. Binary content (NUL byte) must be skipped even if it contains an AKIA byte sequence.
	binaryBuf := append([]byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}, []byte(awsKey)...)
	if findings := auth.ScanSecrets(binaryBuf, "assets/logo.png"); len(findings) != 0 {
		t.Fatalf("binary content should be skipped, got %+v", findings)
	}

	// 3. .git/ paths must be skipped.
	for _, gitPath := range []string{".git/config", "./.git/hooks/pre-receive", "sub/.git/HEAD"} {
		if findings := auth.ScanSecrets([]byte("token="+awsKey+"\n"), gitPath); len(findings) != 0 {
			t.Fatalf(".git path %q should be skipped, got %+v", gitPath, findings)
		}
	}

	// 4. Placeholder allowlisting (EXAMPLE, DUMMY, REDACTED, xxxx) & Stripe test keys & redacted token hints.
	placeholders := strings.Join([]string{
		"aws_example = \"AKIA" + "IOSFODNN7EXAMPLE\"",
		"gh_dummy = \"ghp_" + "DUMMY0123456789AbCdEfGhIjKlMnOpQrSt\"",
		"ant_redacted = \"sk-ant-" + "REDACTED_0123456789AbCdEfGhIjKlMnOp\"",
		"stripe_xxxx = \"sk_live_" + "xxxxxxxxxxxxxxxxxxxxxxxxxxxx\"",
		"stripe_test = \"sk_test_" + "51AbCdEfGhIjKlMnOpQrStUvWxYz012345\"",
		"verset_hint = \"" + auth.BuildTokenHint("vsc_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789abcdefg") + "\"",
		"inline_allow = \"" + awsKey + "\" // verset:allow-secret",
		"-----BEGIN " + "RSA PRIVATE KEY-----",
		"REDACTED",
		"-----END " + "RSA PRIVATE KEY-----",
		"// Normal Go code: var x = \"hello world\"",
		"too_long_not_gapi = \"AIza" + "SyAbCdEfGhIjKlMnOpQrStUvWxYz0123456789EXTRA\"",
	}, "\n")
	if findings := auth.ScanSecrets([]byte(placeholders), "docs/examples.md"); len(findings) != 0 {
		t.Fatalf("expected placeholders/non-secrets to be ignored, got %+v", findings)
	}

	// 5. Multiple secrets on the same line and across multiple lines report accurate line numbers.
	stripeLive := "sk_live_" + "51AbCdEfGhIjKlMnOpQrStUvWxYz012345"
	multi := []byte("clean\n{\"aws\":\"" + awsKey + "\",\"stripe\":\"" + stripeLive + "\"}\nclean\nkey=" + awsKey + "\n")
	multiFindings := auth.ScanSecrets(multi, "secrets.json")
	if len(multiFindings) != 3 {
		t.Fatalf("expected 3 findings in multi-line input, got %d: %+v", len(multiFindings), multiFindings)
	}
	if multiFindings[0].Line != 2 || multiFindings[1].Line != 2 || multiFindings[2].Line != 4 {
		t.Fatalf("unexpected line numbers: %+v", multiFindings)
	}
}
