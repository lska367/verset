package verify

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
)

const defaultFlakyLookback = 20

// BundleSummaryMeta captures suite selection plus structured test, coverage, static-check,
// and flaky results serialized into VerificationBundle.SASTSummaryJSON.
type BundleSummaryMeta struct {
	TargetSuite       string               `json:"target_suite,omitempty"`
	AffectedPathsOnly bool                 `json:"affected_paths_only"`
	DaggerCacheHit    *float64             `json:"dagger_cache_hit_ratio,omitempty"`
	TestSummary       *TestSummaryPayload  `json:"test_summary,omitempty"`
	CoverageDelta     *CoverageDeltaPayload `json:"coverage_delta,omitempty"`
	StaticChecks      []StaticCheckResult  `json:"static_checks,omitempty"`
	Flaky             *FlakyReportPayload  `json:"flaky,omitempty"`
}

// FlakyAssessment reports the output of evaluating historical runs and same-tree retries.
type FlakyAssessment struct {
	RecommendedStatus  domain.VerificationStatus
	Report             FlakyReportPayload
	FlakyTestNames     []string
}

// FlakyDetector implements v0.1 lightweight flaky-test classification by inspecting
// same-tree retries (max 1) and up to 20 recent runs for the same repository & suite.
type FlakyDetector struct {
	lookback int
}

// NewFlakyDetector constructs a FlakyDetector using default 20-bundle lookback.
func NewFlakyDetector(lookback int) *FlakyDetector {
	if lookback <= 0 {
		lookback = defaultFlakyLookback
	}
	return &FlakyDetector{lookback: lookback}
}

// ExtractSuite returns the logical target_suite stored on bundle.
func ExtractSuite(b *domain.VerificationBundle) string {
	if b == nil {
		return "default"
	}
	var meta BundleSummaryMeta
	if b.SASTSummaryJSON != "" && json.Unmarshal([]byte(b.SASTSummaryJSON), &meta) == nil && strings.TrimSpace(meta.TargetSuite) != "" {
		return strings.TrimSpace(meta.TargetSuite)
	}
	for _, arg := range b.Command {
		if strings.HasPrefix(arg, "--suite=") {
			if s := strings.TrimSpace(strings.TrimPrefix(arg, "--suite=")); s != "" {
				return s
			}
		}
	}
	return "default"
}

// Evaluate analyzes current outcome against same-tree prior attempts and recent repository
// verification history (<= 20 runs) for the matching suite.
func (d *FlakyDetector) Evaluate(
	ctx context.Context,
	store domain.Store,
	repoID string,
	currentBundleID string,
	changeID string,
	treeSHA string,
	targetSuite string,
	currentPassed bool,
	retriedCount int,
	failedTests []FailedTestDetail,
) FlakyAssessment {
	status := domain.VerificationFailed
	if currentPassed {
		status = domain.VerificationPassed
	}

	var failedNames []string
	for _, ft := range failedTests {
		if name := strings.TrimSpace(ft.Name); name != "" {
			failedNames = append(failedNames, name)
		}
	}

	history := collectSuiteHistory(ctx, store, repoID, currentBundleID, changeID, targetSuite, d.lookback)

	var (
		totalHistory       int
		passedHistory      int
		sameTreePriorFail  bool
		historicalFlakySet = make(map[string]struct{})
	)
	for _, h := range history {
		if h.Status == domain.VerificationPending {
			continue
		}
		totalHistory++
		if h.Status == domain.VerificationPassed || h.Status == domain.VerificationFlaky {
			passedHistory++
		}
		if h.ChangeID == changeID && h.TreeSHA == treeSHA && h.Status == domain.VerificationFailed {
			sameTreePriorFail = true
		}
		for _, fn := range h.FlakyTests {
			historicalFlakySet[fn] = struct{}{}
		}
	}

	var histPassRate *float64
	if totalHistory > 0 {
		rate := roundRatio(float64(passedHistory) / float64(totalHistory))
		histPassRate = &rate
	}

	effectiveRetries := retriedCount
	if effectiveRetries == 0 && currentPassed && sameTreePriorFail {
		effectiveRetries = 1
	}

	// Same-tree retry (failed initially, passed on retry) or prior same-tree failure followed by pass -> flaky!
	if currentPassed && (effectiveRetries > 0 || sameTreePriorFail) {
		confidence := 0.85
		if histPassRate != nil && *histPassRate < 0.85 {
			confidence = roundRatio(math.Max(0.60, 1.0-*histPassRate*0.3))
		}
		flakyList := mergeUniqueStrings(failedNames, mapKeysSorted(historicalFlakySet))
		return FlakyAssessment{
			RecommendedStatus: domain.VerificationFlaky,
			FlakyTestNames:    flakyList,
			Report: FlakyReportPayload{
				IsFlaky:            true,
				FlakyConfidence:    confidence,
				RetriedCount:       effectiveRetries,
				FlakyTestNames:     flakyList,
				HistoricalPassRate: histPassRate,
			},
		}
	}

	// If current run failed, check whether historical runs for this suite show intermittent pass/fail variance.
	var confidence float64
	var isFlaky bool
	var flakyList []string
	if !currentPassed && totalHistory >= 2 {
		failedHistory := totalHistory - passedHistory
		if passedHistory > 0 && failedHistory > 0 {
			// Mixed pass/fail variance over clean history gives a continuous suspicion score.
			passRatio := float64(passedHistory) / float64(totalHistory)
			failRatio := float64(failedHistory) / float64(totalHistory)
			confidence = roundRatio(math.Min(1.0, 2.0*math.Min(passRatio, failRatio)))
			for _, name := range failedNames {
				if _, seen := historicalFlakySet[name]; seen {
					flakyList = append(flakyList, name)
					confidence = roundRatio(math.Max(confidence, 0.75))
					isFlaky = true
				}
			}
			if confidence >= 0.50 && passedHistory >= 2 {
				isFlaky = true
			}
		}
	}

	return FlakyAssessment{
		RecommendedStatus: status,
		FlakyTestNames:    flakyList,
		Report: FlakyReportPayload{
			IsFlaky:            isFlaky,
			FlakyConfidence:    confidence,
			RetriedCount:       effectiveRetries,
			FlakyTestNames:     flakyList,
			HistoricalPassRate: histPassRate,
		},
	}
}

func collectSuiteHistory(ctx context.Context, store domain.Store, repoID, excludeBundleID, priorityChangeID, targetSuite string, limit int) []domain.VerificationBundle {
	if store == nil || repoID == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var all []domain.VerificationBundle

	addBundles := func(bundles []domain.VerificationBundle) {
		for _, b := range bundles {
			if b.ID == excludeBundleID || b.Status == domain.VerificationPending {
				continue
			}
			if _, ok := seen[b.ID]; ok {
				continue
			}
			if ExtractSuite(&b) != targetSuite {
				continue
			}
			seen[b.ID] = struct{}{}
			all = append(all, b)
		}
	}

	if priorityChangeID != "" {
		if bundles, err := store.ListVerificationBundlesByChange(ctx, priorityChangeID); err == nil {
			addBundles(bundles)
		}
	}

	stacks, _, err := store.ListStacksByRepo(ctx, repoID, nil, "", 30)
	if err == nil {
		for _, st := range stacks {
			changes, cErr := store.ListChangesByStack(ctx, st.ID)
			if cErr != nil {
				continue
			}
			for _, ch := range changes {
				bundles, bErr := store.ListVerificationBundlesByChange(ctx, ch.ID)
				if bErr != nil {
					continue
				}
				addBundles(bundles)
			}
		}
	}

	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedAt != all[j].CreatedAt {
			return all[i].CreatedAt > all[j].CreatedAt
		}
		return all[i].ID > all[j].ID
	})
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all
}

func mergeUniqueStrings(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	var out []string
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	sort.Strings(out)
	return out
}

func mapKeysSorted(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func roundRatio(v float64) float64 {
	return math.Round(v*10000) / 10000
}
