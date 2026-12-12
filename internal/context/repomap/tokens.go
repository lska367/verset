package repomap

import "unicode/utf8"

// EstimateTokens computes deterministic token usage using ceil(utf8_bytes / 3.5),
// avoiding floating-point edge variance via exact integer arithmetic: (2*bytes + 6) / 7.
func EstimateTokens(s string) int {
	n := len(s)
	if n == 0 {
		return 0
	}
	return (2*n + 6) / 7
}

// ClampRepoMapTokens clamps repo_map_get budgets strictly to [256, 2048], falling back to defaultMax (or 1500).
func ClampRepoMapTokens(requested, defaultMax int) int {
	v := requested
	if v <= 0 {
		v = defaultMax
	}
	if v <= 0 {
		v = DefaultRepoMapTokens
	}
	if v < MinRepoMapTokens {
		return MinRepoMapTokens
	}
	if v > MaxRepoMapTokens {
		return MaxRepoMapTokens
	}
	return v
}

// ClampLexicalTokens clamps code_search_lexical output budgets to [256, 4096], defaulting to 2048.
func ClampLexicalTokens(requested int) int {
	v := requested
	if v <= 0 {
		v = DefaultLexicalTokens
	}
	if v < MinLexicalTokens {
		return MinLexicalTokens
	}
	if v > MaxLexicalTokens {
		return MaxLexicalTokens
	}
	return v
}

// ClampAgentsMDTokens clamps AGENTS.md reads to [256, 4096], defaulting to 4096.
func ClampAgentsMDTokens(requested int) int {
	if requested <= 0 {
		return DefaultAgentsMDTokens
	}
	if requested < MinRepoMapTokens {
		return MinRepoMapTokens
	}
	if requested > MaxLexicalTokens {
		return MaxLexicalTokens
	}
	return requested
}

// TruncateToTokenBudget trims s on a valid UTF-8 boundary so EstimateTokens(out) <= maxTokens.
func TruncateToTokenBudget(s string, maxTokens int) (out string, tokens int, truncated bool) {
	if maxTokens <= 0 {
		return "", 0, len(s) > 0
	}
	est := EstimateTokens(s)
	if est <= maxTokens {
		return s, est, false
	}

	const suffix = "\n... (truncated to token budget)"
	maxBytes := (maxTokens * 7) / 2
	if maxBytes <= len(suffix)+16 {
		cut := maxBytes
		if cut > len(s) {
			cut = len(s)
		}
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		res := s[:cut]
		return res, EstimateTokens(res), true
	}

	targetBody := maxBytes - len(suffix)
	if targetBody > len(s) {
		targetBody = len(s)
	}
	for targetBody > 0 && !utf8.RuneStart(s[targetBody]) {
		targetBody--
	}
	res := s[:targetBody] + suffix
	return res, EstimateTokens(res), true
}

// TruncateSnippetUTF8 caps a single search match snippet cleanly at maxRunes characters.
func TruncateSnippetUTF8(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	const ellipsis = "..."
	keep := maxRunes - len(ellipsis)
	if keep < 0 {
		keep = 0
	}
	var count, byteIdx int
	for i := range s {
		if count == keep {
			byteIdx = i
			break
		}
		count++
	}
	return s[:byteIdx] + ellipsis
}
