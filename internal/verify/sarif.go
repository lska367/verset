package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const (
	ArtifactKindSARIF     = "sarif_json"
	ArtifactKindCobertura = "coverage_cobertura"

	maxWorkspaceReportBytes = 16 * 1024 * 1024 // 16 MiB hard cap per report file
)

type sarifDocument struct {
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifToolComponent `json:"driver"`
}

type sarifToolComponent struct {
	Name  string      `json:"name"`
	Rules []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID                   string                  `json:"id"`
	ShortDescription     *sarifMessage           `json:"shortDescription,omitempty"`
	DefaultConfiguration *sarifRuleConfiguration `json:"defaultConfiguration,omitempty"`
}

type sarifRuleConfiguration struct {
	Level string `json:"level"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	RuleIndex *int            `json:"ruleIndex,omitempty"`
	Level     string          `json:"level"`
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations"`
}

type sarifMessage struct {
	Text     string `json:"text"`
	Markdown string `json:"markdown"`
}

type sarifLocation struct {
	PhysicalLocation *sarifPhysicalLocation `json:"physicalLocation,omitempty"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation *sarifArtifactLocation `json:"artifactLocation,omitempty"`
	Region           *sarifRegion           `json:"region,omitempty"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine   int `json:"startLine"`
	EndLine     int `json:"endLine"`
	StartColumn int `json:"startColumn"`
}

// ParseSARIF parses a SARIF 2.1.0 JSON report into structured DiagnosticAnnotations.
func ParseSARIF(data []byte) ([]domain.DiagnosticAnnotation, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty SARIF document", domain.ErrInvalidInput)
	}

	var doc sarifDocument
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return nil, fmt.Errorf("%w: invalid SARIF JSON: %v", domain.ErrInvalidInput, err)
	}
	if doc.Runs == nil {
		return nil, fmt.Errorf("%w: SARIF document missing runs array", domain.ErrInvalidInput)
	}
	if v := strings.TrimSpace(doc.Version); v != "" && !strings.HasPrefix(v, "2.") {
		return nil, fmt.Errorf("%w: unsupported SARIF version %q (expected 2.1.0)", domain.ErrInvalidInput, v)
	}

	annotations := make([]domain.DiagnosticAnnotation, 0)
	for _, run := range doc.Runs {
		toolName := strings.TrimSpace(run.Tool.Driver.Name)
		rulesByID := make(map[string]sarifRule, len(run.Tool.Driver.Rules))
		for _, rule := range run.Tool.Driver.Rules {
			if id := strings.TrimSpace(rule.ID); id != "" {
				rulesByID[id] = rule
			}
		}

		for _, res := range run.Results {
			ruleID := strings.TrimSpace(res.RuleID)
			var matchedRule *sarifRule
			if ruleID != "" {
				if r, ok := rulesByID[ruleID]; ok {
					rc := r
					matchedRule = &rc
				}
			} else if res.RuleIndex != nil && *res.RuleIndex >= 0 && *res.RuleIndex < len(run.Tool.Driver.Rules) {
				rc := run.Tool.Driver.Rules[*res.RuleIndex]
				matchedRule = &rc
				ruleID = strings.TrimSpace(rc.ID)
			}

			level := strings.ToLower(strings.TrimSpace(res.Level))
			if level == "" && matchedRule != nil && matchedRule.DefaultConfiguration != nil {
				level = strings.ToLower(strings.TrimSpace(matchedRule.DefaultConfiguration.Level))
			}
			severity := mapSARIFLevel(level)

			msg := strings.TrimSpace(res.Message.Text)
			if msg == "" {
				msg = strings.TrimSpace(res.Message.Markdown)
			}
			if msg == "" && matchedRule != nil && matchedRule.ShortDescription != nil {
				msg = strings.TrimSpace(matchedRule.ShortDescription.Text)
			}
			if msg == "" {
				msg = ruleID
			}
			if msg == "" {
				msg = "diagnostic finding"
			}

			var filePath string
			var startLine, endLine, col int
			if len(res.Locations) > 0 && res.Locations[0].PhysicalLocation != nil {
				phys := res.Locations[0].PhysicalLocation
				if phys.ArtifactLocation != nil {
					filePath = normalizeReportPath(phys.ArtifactLocation.URI)
				}
				if phys.Region != nil {
					if phys.Region.StartLine > 0 {
						startLine = phys.Region.StartLine
					}
					if phys.Region.EndLine > 0 {
						endLine = phys.Region.EndLine
					}
					if endLine == 0 && startLine > 0 {
						endLine = startLine
					} else if endLine > 0 && endLine < startLine {
						endLine = startLine
					}
					if phys.Region.StartColumn > 0 {
						col = phys.Region.StartColumn
					}
				}
			}

			annotations = append(annotations, domain.DiagnosticAnnotation{
				Path:      filePath,
				StartLine: startLine,
				EndLine:   endLine,
				Column:    col,
				Severity:  severity,
				Code:      ruleID,
				Source:    toolName,
				Message:   msg,
			})
		}
	}
	return annotations, nil
}

func mapSARIFLevel(level string) domain.DiagnosticSeverity {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error":
		return domain.DiagnosticSeverityError
	case "warning":
		return domain.DiagnosticSeverityWarning
	case "note":
		return domain.DiagnosticSeverityNotice
	case "none":
		return domain.DiagnosticSeverityInfo
	default:
		// Per SARIF 2.1.0 §3.27.10, omitted level defaults to "warning".
		return domain.DiagnosticSeverityWarning
	}
}

func normalizeReportPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "file://") {
		if u, err := url.Parse(s); err == nil && u.Path != "" {
			s = u.Path
		} else {
			s = strings.TrimPrefix(s, "file://")
		}
	} else if unescaped, err := url.PathUnescape(s); err == nil {
		s = unescaped
	}
	s = strings.ReplaceAll(s, "\\", "/")
	for _, prefix := range []string{"/workspace/", "workspace/", "./"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
		}
	}
	s = strings.TrimPrefix(s, "/")
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

// SummarizeDiagnosticsAsStaticChecks aggregates structured diagnostics by tool into StaticCheckResult entries.
func SummarizeDiagnosticsAsStaticChecks(diags []domain.DiagnosticAnnotation) []StaticCheckResult {
	if len(diags) == 0 {
		return nil
	}
	type toolStats struct {
		count    int
		hasError bool
	}
	byTool := make(map[string]*toolStats)
	for _, d := range diags {
		tool := strings.TrimSpace(d.Source)
		if tool == "" {
			tool = "sarif"
		}
		st, ok := byTool[tool]
		if !ok {
			st = &toolStats{}
			byTool[tool] = st
		}
		st.count++
		if d.Severity == domain.DiagnosticSeverityError {
			st.hasError = true
		}
	}
	names := make([]string, 0, len(byTool))
	for name := range byTool {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]StaticCheckResult, 0, len(names))
	for _, name := range names {
		st := byTool[name]
		status := "passed"
		if st.hasError {
			status = "failed"
		}
		out = append(out, StaticCheckResult{
			Tool:          name,
			Status:        status,
			FindingsCount: st.count,
		})
	}
	return out
}

func isSARIFArtifact(kind, mime string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	m := strings.ToLower(strings.TrimSpace(mime))
	return k == ArtifactKindSARIF || k == "sarif" || k == "sarif_report" || strings.Contains(m, "sarif")
}

func isCoberturaArtifact(kind, mime string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	_ = mime
	return k == ArtifactKindCobertura || k == "cobertura" || k == "cobertura_xml" || k == "coverage_xml"
}

// collectWorkspaceReportArtifacts safely inspects well-known report locations inside a sandbox
// workspace after execution and persists valid SARIF 2.1.0 and Cobertura XML files to BlobStore.
// Symlinks and oversized files are strictly ignored to prevent sandbox escape or host OOM.
func collectWorkspaceReportArtifacts(ctx context.Context, blobs domain.BlobStore, workspaceDir string) []ArtifactBlob {
	if blobs == nil || strings.TrimSpace(workspaceDir) == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var artifacts []ArtifactBlob

	collectFile := func(fullPath, kind, mime string, validator func([]byte) bool) {
		if _, dup := seen[fullPath]; dup {
			return
		}
		info, err := os.Lstat(fullPath)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxWorkspaceReportBytes {
			return
		}
		data, err := os.ReadFile(fullPath)
		if err != nil || !validator(data) {
			return
		}
		sha, sz, err := blobs.PutBlob(ctx, bytes.NewReader(data))
		if err != nil {
			return
		}
		seen[fullPath] = struct{}{}
		artifacts = append(artifacts, ArtifactBlob{
			Kind:      kind,
			SHA256:    sha,
			SizeBytes: sz,
			MimeType:  mime,
		})
	}

	sarifValidator := func(b []byte) bool {
		_, err := ParseSARIF(b)
		return err == nil
	}
	coberturaValidator := func(b []byte) bool {
		_, err := ParseCobertura(b)
		return err == nil
	}

	// Scan well-known SARIF files in workspace root and .verset-reports/.
	for _, rel := range []string{"results.sarif", "report.sarif", "sarif.json", "sarif.report.json"} {
		collectFile(filepath.Join(workspaceDir, rel), ArtifactKindSARIF, "application/sarif+json", sarifValidator)
	}
	for _, dir := range []string{workspaceDir, filepath.Join(workspaceDir, ".verset-reports")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			low := strings.ToLower(entry.Name())
			full := filepath.Join(dir, entry.Name())
			if strings.HasSuffix(low, ".sarif") || strings.HasSuffix(low, ".sarif.json") {
				collectFile(full, ArtifactKindSARIF, "application/sarif+json", sarifValidator)
			}
		}
	}

	// Scan well-known Cobertura XML files in workspace root and .verset-reports/.
	for _, rel := range []string{
		"coverage.xml",
		"cobertura.xml",
		"cobertura-coverage.xml",
		filepath.Join(".verset-reports", "coverage.xml"),
		filepath.Join(".verset-reports", "cobertura.xml"),
	} {
		collectFile(filepath.Join(workspaceDir, rel), ArtifactKindCobertura, "application/xml", coberturaValidator)
	}

	return artifacts
}
