package auth

import (
	"bytes"
	"regexp"
	"strings"
)

// SecretFinding represents a single high-confidence secret detected in content.
// MatchPreview is strictly redacted and never contains the raw secret value.
type SecretFinding struct {
	RuleID       string `json:"rule_id"`
	Description  string `json:"description"`
	Path         string `json:"path"`
	Line         int    `json:"line"`
	MatchPreview string `json:"match_preview"`
}

type secretRule struct {
	id            string
	description   string
	re            *regexp.Regexp
	previewPrefix func(match string) string
	exactB64End   bool
	isPEM         bool
}

var secretRules = []secretRule{
	{
		id:            "aws-access-key-id",
		description:   "AWS Access Key ID",
		re:            regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		previewPrefix: fixedPrefixLen(4),
	},
	{
		id:            "github-token",
		description:   "GitHub Personal/OAuth/App Access Token",
		re:            regexp.MustCompile(`\bgh[pous]_[A-Za-z0-9_]{20,255}\b`),
		previewPrefix: fixedPrefixLen(4),
	},
	{
		id:            "github-fine-grained-pat",
		description:   "GitHub Fine-Grained Personal Access Token",
		re:            regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,255}\b`),
		previewPrefix: fixedPrefixLen(11),
	},
	{
		id:            "verset-token",
		description:   "Verset Capability Token or Personal Access Token",
		re:            regexp.MustCompile(`\bvs[cp]_[A-Za-z0-9_-]{32,128}`),
		previewPrefix: fixedPrefixLen(4),
	},
	{
		id:            "anthropic-api-key",
		description:   "Anthropic API Key",
		re:            regexp.MustCompile(`\bsk-ant-(?:api03-)?[A-Za-z0-9_-]{20,200}`),
		previewPrefix: fixedPrefixLen(7),
	},
	{
		id:            "openai-api-key",
		description:   "OpenAI Project or Service Account API Key",
		re:            regexp.MustCompile(`\bsk-(?:proj|svcacct)-[A-Za-z0-9_-]{20,200}`),
		previewPrefix: func(match string) string {
			if strings.HasPrefix(match, "sk-svcacct-") {
				return "sk-svcacct-"
			}
			return "sk-proj-"
		},
	},
	{
		id:          "private-key-pem",
		description: "PEM Private Key Header",
		re:          regexp.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA |ENCRYPTED |PGP )?PRIVATE KEY-----`),
		isPEM:       true,
	},
	{
		id:            "slack-token",
		description:   "Slack API Token",
		re:            regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{16,200}`),
		previewPrefix: fixedPrefixLen(5),
	},
	{
		id:            "stripe-live-key",
		description:   "Stripe Live API Key",
		re:            regexp.MustCompile(`\b[sr]k_live_[0-9A-Za-z]{20,200}\b`),
		previewPrefix: fixedPrefixLen(8),
	},
	{
		id:            "google-api-key",
		description:   "Google API Key",
		re:            regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`),
		previewPrefix: fixedPrefixLen(4),
		exactB64End:   true,
	},
}

func fixedPrefixLen(n int) func(string) string {
	return func(match string) string {
		if len(match) <= n {
			return ""
		}
		return match[:n]
	}
}

// ScanSecrets inspects content for high-confidence credentials and private keys.
// It skips empty inputs, binary files, and internal .git/ paths, and ignores common
// test placeholder values (EXAMPLE, DUMMY, REDACTED, xxxx).
// Every returned SecretFinding.MatchPreview is strictly redacted and never includes
// raw secret entropy.
func ScanSecrets(content []byte, filePath string) []SecretFinding {
	if len(content) == 0 {
		return nil
	}
	if isSkippedSecretScanPath(filePath) {
		return nil
	}
	if isBinaryContent(content) {
		return nil
	}

	var findings []SecretFinding
	lineNo := 0
	rem := content
	for len(rem) > 0 {
		lineNo++
		var lineBytes []byte
		var nextLineBytes []byte
		if idx := bytes.IndexByte(rem, '\n'); idx >= 0 {
			lineBytes = rem[:idx]
			rem = rem[idx+1:]
			if nextIdx := bytes.IndexByte(rem, '\n'); nextIdx >= 0 {
				nextLineBytes = rem[:nextIdx]
			} else {
				nextLineBytes = rem
			}
		} else {
			lineBytes = rem
			rem = nil
		}
		lineBytes = bytes.TrimSuffix(lineBytes, []byte{'\r'})
		if len(lineBytes) == 0 {
			continue
		}

		line := string(lineBytes)
		lowerLine := strings.ToLower(line)
		if hasInlineSecretAllowMarker(lowerLine) {
			continue
		}

		for i := range secretRules {
			rule := &secretRules[i]
			locs := rule.re.FindAllStringIndex(line, -1)
			for _, loc := range locs {
				start, end := loc[0], loc[1]
				if rule.exactB64End && end < len(line) && isBase64URLByte(line[end]) {
					continue
				}
				match := line[start:end]
				if rule.isPEM {
					if isPEMPlaceholder(lowerLine, string(bytes.TrimSuffix(nextLineBytes, []byte{'\r'}))) {
						continue
					}
				} else if isPlaceholderSecret(match) {
					continue
				}

				findings = append(findings, SecretFinding{
					RuleID:       rule.id,
					Description:  rule.description,
					Path:         filePath,
					Line:         lineNo,
					MatchPreview: redactSecretMatch(rule, match),
				})
			}
		}
	}
	return findings
}

// ScanFirstSecret is a convenience adapter returning the first high-confidence secret
// found in content, compatible with gitgw.HookServer.SecretScanner.
func ScanFirstSecret(content []byte, filePath string) (ruleID string, preview string, found bool) {
	findings := ScanSecrets(content, filePath)
	if len(findings) == 0 {
		return "", "", false
	}
	return findings[0].RuleID, findings[0].MatchPreview, true
}

func isSkippedSecretScanPath(p string) bool {
	if p == "" {
		return false
	}
	norm := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	norm = strings.TrimPrefix(norm, "./")
	norm = strings.TrimPrefix(norm, "/")
	if norm == ".git" || strings.HasPrefix(norm, ".git/") || strings.Contains(norm, "/.git/") {
		return true
	}
	return false
}

func isBinaryContent(content []byte) bool {
	const maxInspect = 8192
	sample := content
	if len(sample) > maxInspect {
		sample = sample[:maxInspect]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	nonText := 0
	for _, b := range sample {
		if b < 0x09 || (b > 0x0d && b < 0x20) || b == 0x7f {
			nonText++
		}
	}
	return len(sample) > 0 && nonText*10 > len(sample)*3
}

func hasInlineSecretAllowMarker(lowerLine string) bool {
	return strings.Contains(lowerLine, "verset:allow-secret") ||
		strings.Contains(lowerLine, "gitleaks:allow")
}

func isPlaceholderSecret(match string) bool {
	lower := strings.ToLower(match)
	return strings.Contains(lower, "example") ||
		strings.Contains(lower, "dummy") ||
		strings.Contains(lower, "redacted") ||
		strings.Contains(lower, "xxxx") ||
		strings.Contains(lower, "****")
}

func isPEMPlaceholder(lowerHeaderLine, nextLine string) bool {
	if strings.Contains(lowerHeaderLine, "example") ||
		strings.Contains(lowerHeaderLine, "dummy") ||
		strings.Contains(lowerHeaderLine, "redacted") ||
		strings.Contains(lowerHeaderLine, "xxxx") {
		return true
	}
	lowerNext := strings.ToLower(strings.TrimSpace(nextLine))
	if lowerNext == "" {
		return false
	}
	return strings.Contains(lowerNext, "example") ||
		strings.Contains(lowerNext, "dummy") ||
		strings.Contains(lowerNext, "redacted") ||
		strings.Contains(lowerNext, "xxxx") ||
		strings.Contains(lowerNext, "...")
}

func redactSecretMatch(rule *secretRule, match string) string {
	if rule.isPEM {
		return "-----BEGIN **** PRIVATE KEY-----"
	}
	if rule.previewPrefix != nil {
		prefix := rule.previewPrefix(match)
		if prefix != "" {
			return prefix + "****..."
		}
	}
	if len(match) <= 4 {
		return "****..."
	}
	return match[:4] + "****..."
}

func isBase64URLByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '-'
}
