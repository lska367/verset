package verify

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

type coberturaCoverage struct {
	XMLName         xml.Name           `xml:"coverage"`
	LineRate        string             `xml:"line-rate,attr"`
	BranchRate      string             `xml:"branch-rate,attr"`
	LinesCovered    string             `xml:"lines-covered,attr"`
	LinesValid      string             `xml:"lines-valid,attr"`
	BranchesCovered string             `xml:"branches-covered,attr"`
	BranchesValid   string             `xml:"branches-valid,attr"`
	Packages        []coberturaPackage `xml:"packages>package"`
}

type coberturaPackage struct {
	Name       string           `xml:"name,attr"`
	LineRate   string           `xml:"line-rate,attr"`
	BranchRate string           `xml:"branch-rate,attr"`
	Classes    []coberturaClass `xml:"classes>class"`
}

type coberturaClass struct {
	Name       string            `xml:"name,attr"`
	Filename   string            `xml:"filename,attr"`
	LineRate   string            `xml:"line-rate,attr"`
	BranchRate string            `xml:"branch-rate,attr"`
	Methods    []coberturaMethod `xml:"methods>method"`
	Lines      []coberturaLine   `xml:"lines>line"`
}

type coberturaMethod struct {
	Name  string          `xml:"name,attr"`
	Lines []coberturaLine `xml:"lines>line"`
}

type coberturaLine struct {
	Number int    `xml:"number,attr"`
	Hits   int64  `xml:"hits,attr"`
	Branch string `xml:"branch,attr"`
}

// ParseCobertura parses a Cobertura XML coverage report (including line-rate, branch-rate,
// lines-covered, lines-valid, and per-file coverage) into domain.CoverageReport.
func ParseCobertura(data []byte) (*domain.CoverageReport, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty Cobertura XML", domain.ErrInvalidInput)
	}

	var doc coberturaCoverage
	dec := xml.NewDecoder(bytes.NewReader(trimmed))
	// Strict entity handling: reject external entities / custom entity expansion.
	dec.Strict = true
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: invalid Cobertura XML: %v", domain.ErrInvalidInput, err)
	}
	if doc.XMLName.Local != "coverage" {
		return nil, fmt.Errorf("%w: expected <coverage> root element, got <%s>", domain.ErrInvalidInput, doc.XMLName.Local)
	}

	rootLineRate, hasRootLineRate, err := parseOptionalRate(doc.LineRate, "line-rate")
	if err != nil {
		return nil, err
	}
	if _, _, err := parseOptionalRate(doc.BranchRate, "branch-rate"); err != nil {
		return nil, err
	}
	rootLinesCovered, hasRootCovered, err := parseOptionalNonNegInt(doc.LinesCovered, "lines-covered")
	if err != nil {
		return nil, err
	}
	rootLinesValid, hasRootValid, err := parseOptionalNonNegInt(doc.LinesValid, "lines-valid")
	if err != nil {
		return nil, err
	}

	type fileAccumulator struct {
		lineHits       map[int]int64
		fallbackRate   float64
		hasFallbackPct bool
	}
	byFile := make(map[string]*fileAccumulator)

	for _, pkg := range doc.Packages {
		for _, cls := range pkg.Classes {
			fp := normalizeReportPath(cls.Filename)
			if fp == "" {
				fp = strings.TrimSpace(cls.Name)
			}
			if fp == "" {
				continue
			}
			acc, ok := byFile[fp]
			if !ok {
				acc = &fileAccumulator{lineHits: make(map[int]int64)}
				byFile[fp] = acc
			}
			if r, has, rErr := parseOptionalRate(cls.LineRate, "class line-rate"); rErr == nil && has {
				acc.fallbackRate = r
				acc.hasFallbackPct = true
			}
			addLine := func(ln coberturaLine) {
				if ln.Number <= 0 {
					return
				}
				if prev, exists := acc.lineHits[ln.Number]; !exists || ln.Hits > prev {
					acc.lineHits[ln.Number] = ln.Hits
				}
			}
			for _, ln := range cls.Lines {
				addLine(ln)
			}
			for _, m := range cls.Methods {
				for _, ln := range m.Lines {
					addLine(ln)
				}
			}
		}
	}

	filePaths := make([]string, 0, len(byFile))
	for fp := range byFile {
		filePaths = append(filePaths, fp)
	}
	sort.Strings(filePaths)

	var (
		files         []domain.FileCoverage
		sumLinesTotal int
		sumLinesCov   int
	)
	for _, fp := range filePaths {
		acc := byFile[fp]
		total := len(acc.lineHits)
		covered := 0
		var uncovered []int
		for lineNo, hits := range acc.lineHits {
			if hits > 0 {
				covered++
			} else {
				uncovered = append(uncovered, lineNo)
			}
		}
		sort.Ints(uncovered)

		var ratePct float64
		if total > 0 {
			ratePct = roundPct(100.0 * float64(covered) / float64(total))
		} else if acc.hasFallbackPct {
			ratePct = roundPct(acc.fallbackRate * 100.0)
		}

		sumLinesTotal += total
		sumLinesCov += covered
		files = append(files, domain.FileCoverage{
			Path:           fp,
			LinesTotal:     total,
			LinesCovered:   covered,
			LineRatePct:    ratePct,
			UncoveredLines: uncovered,
		})
	}

	totalLines := sumLinesTotal
	coveredLines := sumLinesCov
	if hasRootValid && rootLinesValid > 0 {
		totalLines = rootLinesValid
		if hasRootCovered {
			coveredLines = rootLinesCovered
		}
	} else if hasRootCovered && totalLines == 0 {
		coveredLines = rootLinesCovered
	}
	if coveredLines > totalLines && totalLines > 0 {
		coveredLines = totalLines
	}

	var lineRatePct float64
	if hasRootLineRate {
		lineRatePct = roundPct(rootLineRate * 100.0)
	} else if totalLines > 0 {
		lineRatePct = roundPct(100.0 * float64(coveredLines) / float64(totalLines))
	}

	return &domain.CoverageReport{
		Format:       "cobertura",
		TotalLines:   totalLines,
		CoveredLines: coveredLines,
		LineRatePct:  lineRatePct,
		Files:        files,
	}, nil
}

func parseOptionalRate(raw, field string) (float64, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
		return 0, false, fmt.Errorf("%w: invalid Cobertura %s %q (expected float in [0,1])", domain.ErrInvalidInput, field, raw)
	}
	return v, true, nil
}

func parseOptionalNonNegInt(raw, field string) (int, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, false, fmt.Errorf("%w: invalid Cobertura %s %q", domain.ErrInvalidInput, field, raw)
	}
	return v, true, nil
}

func roundPct(v float64) float64 {
	return math.Round(v*100) / 100
}
