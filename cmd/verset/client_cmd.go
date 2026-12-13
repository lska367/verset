package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const defaultClientAPIURL = "http://127.0.0.1:8080"

type clientCommonFlags struct {
	apiURL  *string
	token   *string
	repo    *string
	jsonOut *bool
}

func bindClientFlags(fs *flag.FlagSet) clientCommonFlags {
	defURL := strings.TrimSpace(os.Getenv("VERSET_API_URL"))
	if defURL == "" {
		defURL = defaultClientAPIURL
	}
	return clientCommonFlags{
		apiURL:  fs.String("api-url", defURL, "Verset API base URL (default: $VERSET_API_URL or http://127.0.0.1:8080)"),
		token:   fs.String("token", os.Getenv("VERSET_TOKEN"), "Bearer token vsp_* or vsc_* (default: $VERSET_TOKEN)"),
		repo:    fs.String("repo", "", "Repository slug in owner/name form (required)"),
		jsonOut: fs.Bool("json", false, "Emit compact single-line JSON output"),
	}
}

type apiClient struct {
	baseURL    string
	token      string
	httpClient *http.Client
	compact    bool
}

func newAPIClient(f clientCommonFlags) (*apiClient, string, string, error) {
	base := strings.TrimRight(strings.TrimSpace(*f.apiURL), "/")
	if base == "" {
		base = defaultClientAPIURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", "", fmt.Errorf("%w: invalid --api-url %q", domain.ErrInvalidInput, base)
	}
	owner, repoName, err := parseRepoSlugFlag(*f.repo)
	if err != nil {
		return nil, "", "", err
	}
	return &apiClient{
		baseURL: base,
		token:   strings.TrimSpace(*f.token),
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		compact: f.jsonOut != nil && *f.jsonOut,
	}, owner, repoName, nil
}

func parseRepoSlugFlag(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	owner, name, ok := strings.Cut(trimmed, "/")
	owner = strings.TrimSpace(owner)
	name = strings.TrimSpace(name)
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("%w: --repo must be in owner/repo form", domain.ErrInvalidInput)
	}
	return owner, name, nil
}

func repoAPIPath(owner, repoName, suffix string) string {
	base := fmt.Sprintf("/api/v1/repositories/%s/%s", url.PathEscape(owner), url.PathEscape(repoName))
	if suffix == "" {
		return base
	}
	if !strings.HasPrefix(suffix, "/") {
		suffix = "/" + suffix
	}
	return base + suffix
}

func (c *apiClient) doJSON(ctx context.Context, method, reqPath string, query url.Values, payload any, stdout io.Writer) error {
	fullURL := c.baseURL + reqPath
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}

	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("encode request json: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return fmt.Errorf("build http request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		if len(c.token) > 7 && strings.EqualFold(c.token[:7], "Bearer ") {
			req.Header.Set("Authorization", c.token)
		} else {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s %s: %w", method, reqPath, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return fmt.Errorf("read response %s %s: %w", method, reqPath, err)
	}

	if resp.StatusCode >= 400 {
		var problem struct {
			Code   string `json:"code"`
			Title  string `json:"title"`
			Detail string `json:"detail"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(rawResp, &problem) == nil {
			msg := strings.TrimSpace(problem.Detail)
			if msg == "" {
				msg = strings.TrimSpace(problem.Title)
			}
			if msg == "" {
				msg = strings.TrimSpace(problem.Error)
			}
			if problem.Code != "" && msg != "" {
				return fmt.Errorf("api %s %s returned HTTP %d (%s): %s", method, reqPath, resp.StatusCode, problem.Code, msg)
			}
			if msg != "" {
				return fmt.Errorf("api %s %s returned HTTP %d: %s", method, reqPath, resp.StatusCode, msg)
			}
		}
		return fmt.Errorf("api %s %s returned HTTP %d: %s", method, reqPath, resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}

	trimmed := bytes.TrimSpace(rawResp)
	if len(trimmed) == 0 {
		_, err = fmt.Fprintln(stdout, "{}")
		return err
	}

	var decoded any
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		_, writeErr := fmt.Fprintf(stdout, "%s\n", string(trimmed))
		return writeErr
	}

	enc := json.NewEncoder(stdout)
	if !c.compact {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(decoded)
}

func resolveIDArg(fs *flag.FlagSet, flagVal, flagName string) (string, error) {
	id := strings.TrimSpace(flagVal)
	if id == "" && fs.NArg() == 1 {
		id = strings.TrimSpace(fs.Arg(0))
	} else if fs.NArg() > 0 {
		return "", fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if id == "" {
		return "", fmt.Errorf("%w: --%s is required", domain.ErrInvalidInput, flagName)
	}
	return id, nil
}

// --- verset stack ---

func runStack(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printStackUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printStackUsage(stdout)
		return nil
	case "list":
		return runStackList(ctx, args[1:], stdout, stderr)
	case "get":
		return runStackGet(ctx, args[1:], stdout, stderr)
	case "close":
		return runStackClose(ctx, args[1:], stdout, stderr)
	case "reopen":
		return runStackReopen(ctx, args[1:], stdout, stderr)
	case "rebase":
		return runStackRebase(ctx, args[1:], stdout, stderr)
	case "merge":
		return runStackMerge(ctx, args[1:], stdout, stderr)
	case "select":
		return runStackSelect(ctx, args[1:], stdout, stderr)
	default:
		printStackUsage(stderr)
		return fmt.Errorf("unknown stack subcommand %q", args[0])
	}
}

func printStackUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset stack list --repo owner/repo [--status open|merged|closed] [--limit N] [--cursor C]
  verset stack get --repo owner/repo --stack-id <id>
  verset stack close --repo owner/repo --stack-id <id> [--reason <text>]
  verset stack reopen --repo owner/repo --stack-id <id>
  verset stack rebase --repo owner/repo --stack-id <id>
  verset stack merge --repo owner/repo --stack-id <id> [--strategy rebase_serial] [--through <jj_change_id>] [--require-clean-rebase-reverify]
  verset stack select --repo owner/repo --stack-id <id> --intent-id <id> [--rank <n>]
`)
}

func runStackList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stack list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	status := fs.String("status", "", "Filter by stack status (open, merging, merged, closed)")
	limit := fs.Int("limit", 0, "Optional page limit")
	cursor := fs.String("cursor", "", "Optional pagination cursor")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	q := url.Values{}
	if v := strings.TrimSpace(*status); v != "" {
		q.Set("status", v)
	}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	if v := strings.TrimSpace(*cursor); v != "" {
		q.Set("cursor", v)
	}
	return client.doJSON(ctx, http.MethodGet, repoAPIPath(owner, repoName, "/stacks"), q, nil, stdout)
}

func runStackGet(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stack get", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	stackID := fs.String("stack-id", "", "ChangeStack UUIDv7")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *stackID, "stack-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	return client.doJSON(ctx, http.MethodGet, repoAPIPath(owner, repoName, "/stacks/"+url.PathEscape(id)), nil, nil, stdout)
}

func runStackClose(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stack close", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	stackID := fs.String("stack-id", "", "ChangeStack UUIDv7")
	reason := fs.String("reason", "", "Optional reason for closing the stack")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *stackID, "stack-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	body := map[string]any{}
	if r := strings.TrimSpace(*reason); r != "" {
		body["reason"] = r
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/stacks/"+url.PathEscape(id)+"/close"), nil, body, stdout)
}

func runStackReopen(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stack reopen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	stackID := fs.String("stack-id", "", "ChangeStack UUIDv7")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *stackID, "stack-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/stacks/"+url.PathEscape(id)+"/reopen"), nil, map[string]any{}, stdout)
}

func runStackRebase(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stack rebase", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	stackID := fs.String("stack-id", "", "ChangeStack UUIDv7")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *stackID, "stack-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/stacks/"+url.PathEscape(id)+"/rebase"), nil, map[string]any{}, stdout)
}

func runStackMerge(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stack merge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	stackID := fs.String("stack-id", "", "ChangeStack UUIDv7")
	strategy := fs.String("strategy", "rebase_serial", "Merge strategy (rebase_serial or rebase_fast_forward)")
	through := fs.String("through", "", "Optional jj_change_id prefix boundary to merge through")
	requireCleanRebase := fs.Bool("require-clean-rebase-reverify", false, "Require re-verification after rebase before merge")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *stackID, "stack-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	body := map[string]any{
		"strategy":                      strings.TrimSpace(*strategy),
		"require_clean_rebase_reverify": *requireCleanRebase,
	}
	if v := strings.TrimSpace(*through); v != "" {
		body["through_jj_change_id"] = v
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/stacks/"+url.PathEscape(id)+"/merge"), nil, body, stdout)
}

func runStackSelect(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stack select", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	stackID := fs.String("stack-id", "", "ChangeStack UUIDv7")
	intentID := fs.String("intent-id", "", "Intent UUIDv7 for Best-of-N selection")
	rank := fs.Int("rank", 0, "Optional Best-of-N candidate rank")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *stackID, "stack-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	body := map[string]any{}
	if iid := strings.TrimSpace(*intentID); iid != "" {
		body["intent_id"] = iid
	}
	if flagWasSet(fs, "rank") {
		body["rank"] = *rank
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/stacks/"+url.PathEscape(id)+"/select"), nil, body, stdout)
}

// --- verset intent ---

func runIntent(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printIntentUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printIntentUsage(stdout)
		return nil
	case "list":
		return runIntentList(ctx, args[1:], stdout, stderr)
	case "get":
		return runIntentGet(ctx, args[1:], stdout, stderr)
	case "create":
		return runIntentCreate(ctx, args[1:], stdout, stderr)
	case "decide":
		return runIntentDecide(ctx, args[1:], stdout, stderr)
	default:
		printIntentUsage(stderr)
		return fmt.Errorf("unknown intent subcommand %q", args[0])
	}
}

func printIntentUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset intent list --repo owner/repo [--status <status>] [--limit N] [--cursor C]
  verset intent get --repo owner/repo --intent-id <id>
  verset intent create --repo owner/repo --title <title> [--spec <md>|--spec-file <path>] [--origin <kind>] [--external-ref <ref>]
  verset intent decide --repo owner/repo --intent-id <id> --decision approve|request_revision|abandon [--plan-version N] [--comment <text>] [--grant-token-unlock] [--token-id-to-unlock <id>] [--approved-path-globs <csv>]
`)
}

func runIntentList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("intent list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	status := fs.String("status", "", "Optional intent status filter")
	limit := fs.Int("limit", 0, "Optional page limit")
	cursor := fs.String("cursor", "", "Optional pagination cursor")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	q := url.Values{}
	if v := strings.TrimSpace(*status); v != "" {
		q.Set("status", v)
	}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	if v := strings.TrimSpace(*cursor); v != "" {
		q.Set("cursor", v)
	}
	return client.doJSON(ctx, http.MethodGet, repoAPIPath(owner, repoName, "/intents"), q, nil, stdout)
}

func runIntentGet(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("intent get", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	intentID := fs.String("intent-id", "", "Intent UUIDv7")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *intentID, "intent-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	return client.doJSON(ctx, http.MethodGet, repoAPIPath(owner, repoName, "/intents/"+url.PathEscape(id)), nil, nil, stdout)
}

func runIntentCreate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("intent create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	title := fs.String("title", "", "Intent title (required)")
	spec := fs.String("spec", "", "Intent specification Markdown")
	specFile := fs.String("spec-file", "", "Path to Markdown file for intent specification")
	origin := fs.String("origin", string(domain.IntentOriginWebUI), "Origin kind: web_ui, mcp, external_issue, spec_file, implicit_git_push")
	externalRef := fs.String("external-ref", "", "Optional external issue/PR reference")
	assignedAgentID := fs.String("assigned-agent-id", "", "Optional assigned agent UUIDv7")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	t := strings.TrimSpace(*title)
	if t == "" {
		return fmt.Errorf("%w: --title is required", domain.ErrInvalidInput)
	}
	if flagWasSet(fs, "spec") && flagWasSet(fs, "spec-file") {
		return fmt.Errorf("%w: --spec and --spec-file are mutually exclusive", domain.ErrInvalidInput)
	}
	specMD := *spec
	if strings.TrimSpace(*specFile) != "" {
		raw, err := os.ReadFile(strings.TrimSpace(*specFile))
		if err != nil {
			return fmt.Errorf("read --spec-file: %w", err)
		}
		specMD = string(raw)
	}

	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	body := map[string]any{
		"title":         t,
		"spec_markdown": specMD,
		"origin_kind":   strings.TrimSpace(*origin),
	}
	if v := strings.TrimSpace(*externalRef); v != "" {
		body["external_ref"] = v
	}
	if v := strings.TrimSpace(*assignedAgentID); v != "" {
		body["assigned_agent_id"] = v
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/intents"), nil, body, stdout)
}

func runIntentDecide(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("intent decide", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	intentID := fs.String("intent-id", "", "Intent UUIDv7 (required)")
	decision := fs.String("decision", "", "Plan decision: approve, request_revision (or revise), abandon (required)")
	planVersion := fs.Int("plan-version", 1, "Plan version being decided")
	comment := fs.String("comment", "", "Optional review comment")
	grantUnlock := fs.Bool("grant-token-unlock", false, "Unlock write:changes on bound agent token")
	tokenToUnlock := fs.String("token-id-to-unlock", "", "Optional capability token UUIDv7 to unlock")
	approvedGlobsCSV := fs.String("approved-path-globs", "", "Optional comma-separated approved path globs")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *intentID, "intent-id")
	if err != nil {
		return err
	}

	dec := strings.TrimSpace(*decision)
	if dec == "revise" {
		dec = string(domain.PlanDecisionRequestRevision)
	}
	if !domain.PlanDecisionValue(dec).Valid() {
		return fmt.Errorf("%w: invalid --decision %q (expected approve, request_revision, or abandon)", domain.ErrInvalidInput, *decision)
	}

	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	body := map[string]any{
		"decision":           dec,
		"plan_version":       *planVersion,
		"comment":            *comment,
		"grant_token_unlock": *grantUnlock,
	}
	if v := strings.TrimSpace(*tokenToUnlock); v != "" {
		body["token_id_to_unlock"] = v
	}
	if globs := splitCSV(*approvedGlobsCSV); len(globs) > 0 {
		body["approved_path_globs"] = globs
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/intents/"+url.PathEscape(id)+"/plan/decision"), nil, body, stdout)
}

// --- verset verify ---

func runVerify(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printVerifyUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printVerifyUsage(stdout)
		return nil
	case "trigger":
		return runVerifyTrigger(ctx, args[1:], stdout, stderr)
	case "get":
		return runVerifyGet(ctx, args[1:], stdout, stderr)
	case "attestation":
		return runVerifyAttestation(ctx, args[1:], stdout, stderr)
	default:
		printVerifyUsage(stderr)
		return fmt.Errorf("unknown verify subcommand %q", args[0])
	}
}

func printVerifyUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset verify trigger --repo owner/repo [--stack-id <id>] [--jj-change-id <id>] [--revision-id <id>] [--runner <kind>] [--suite <name>] [--async] [--force-bypass-debounce] [--affected-paths-only]
  verset verify get --repo owner/repo --bundle-id <id>
  verset verify attestation --repo owner/repo --bundle-id <id> [--verify]
`)
}

func runVerifyTrigger(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("verify trigger", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	stackID := fs.String("stack-id", "", "ChangeStack UUIDv7")
	jjChangeID := fs.String("jj-change-id", "", "Jujutsu change ID")
	revisionID := fs.String("revision-id", "", "Optional ChangeRevision UUIDv7")
	runner := fs.String("runner", "", "Optional runner kind: rootless_container, dagger, external_webhook")
	suite := fs.String("suite", "", "Optional target test suite name")
	commandCSV := fs.String("command", "", "Optional comma-separated sandbox command args")
	async := fs.Bool("async", true, "Run verification asynchronously")
	forceBypass := fs.Bool("force-bypass-debounce", false, "Bypass verification debounce window")
	affectedOnly := fs.Bool("affected-paths-only", false, "Run affected-path subset only")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if strings.TrimSpace(*stackID) == "" && strings.TrimSpace(*jjChangeID) == "" {
		return fmt.Errorf("%w: at least one of --stack-id or --jj-change-id is required", domain.ErrInvalidInput)
	}

	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	body := map[string]any{
		"async":                 *async,
		"force_bypass_debounce": *forceBypass,
		"affected_paths_only":   *affectedOnly,
	}
	if v := strings.TrimSpace(*stackID); v != "" {
		body["stack_id"] = v
	}
	if v := strings.TrimSpace(*jjChangeID); v != "" {
		body["jj_change_id"] = v
	}
	if v := strings.TrimSpace(*revisionID); v != "" {
		body["revision_id"] = v
	}
	if v := strings.TrimSpace(*runner); v != "" {
		body["runner_kind"] = v
	}
	if v := strings.TrimSpace(*suite); v != "" {
		body["target_suite"] = v
	}
	if cmd := splitCSV(*commandCSV); len(cmd) > 0 {
		body["command"] = cmd
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/verifications/trigger"), nil, body, stdout)
}

func runVerifyGet(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("verify get", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	bundleID := fs.String("bundle-id", "", "VerificationBundle UUIDv7")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *bundleID, "bundle-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	return client.doJSON(ctx, http.MethodGet, repoAPIPath(owner, repoName, "/verifications/"+url.PathEscape(id)), nil, nil, stdout)
}

func runVerifyAttestation(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("verify attestation", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	bundleID := fs.String("bundle-id", "", "VerificationBundle UUIDv7")
	verifySig := fs.Bool("verify", false, "Cryptographically verify the DSSE attestation signature via POST .../attestation/verify")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *bundleID, "bundle-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	if *verifySig {
		return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/verifications/"+url.PathEscape(id)+"/attestation/verify"), nil, map[string]any{}, stdout)
	}
	return client.doJSON(ctx, http.MethodGet, repoAPIPath(owner, repoName, "/verifications/"+url.PathEscape(id)+"/attestation"), nil, nil, stdout)
}

// --- verset release ---

func runRelease(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printReleaseUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printReleaseUsage(stdout)
		return nil
	case "list":
		return runReleaseList(ctx, args[1:], stdout, stderr)
	case "create":
		return runReleaseCreate(ctx, args[1:], stdout, stderr)
	case "lock":
		return runReleaseLock(ctx, args[1:], stdout, stderr)
	default:
		printReleaseUsage(stderr)
		return fmt.Errorf("unknown release subcommand %q", args[0])
	}
}

func printReleaseUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset release list --repo owner/repo [--limit N] [--cursor C]
  verset release create --repo owner/repo --tag <v1.0.0> [--name <title>] [--body <md>|--body-file <path>] [--target-commitish <ref>] [--draft] [--prerelease]
  verset release lock --repo owner/repo --release-id <id>
`)
}

func runReleaseList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("release list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	limit := fs.Int("limit", 0, "Optional page limit")
	cursor := fs.String("cursor", "", "Optional pagination cursor")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	q := url.Values{}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	if v := strings.TrimSpace(*cursor); v != "" {
		q.Set("cursor", v)
	}
	return client.doJSON(ctx, http.MethodGet, repoAPIPath(owner, repoName, "/releases"), q, nil, stdout)
}

func runReleaseCreate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("release create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	tagName := fs.String("tag", "", "Git tag name for the release (required)")
	name := fs.String("name", "", "Release title (defaults to tag name)")
	body := fs.String("body", "", "Release notes Markdown")
	bodyFile := fs.String("body-file", "", "Path to Markdown file for release notes")
	targetCommitish := fs.String("target-commitish", "", "Target branch or commit SHA")
	draft := fs.Bool("draft", false, "Create release as draft")
	prerelease := fs.Bool("prerelease", false, "Mark release as prerelease")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	tag := strings.TrimSpace(*tagName)
	if tag == "" {
		return fmt.Errorf("%w: --tag is required", domain.ErrInvalidInput)
	}
	if flagWasSet(fs, "body") && flagWasSet(fs, "body-file") {
		return fmt.Errorf("%w: --body and --body-file are mutually exclusive", domain.ErrInvalidInput)
	}
	notes := *body
	if strings.TrimSpace(*bodyFile) != "" {
		raw, err := os.ReadFile(strings.TrimSpace(*bodyFile))
		if err != nil {
			return fmt.Errorf("read --body-file: %w", err)
		}
		notes = string(raw)
	}
	relName := strings.TrimSpace(*name)
	if relName == "" {
		relName = tag
	}

	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	reqBody := map[string]any{
		"tag_name":      tag,
		"name":          relName,
		"body_markdown": notes,
		"is_draft":      *draft,
		"is_prerelease": *prerelease,
	}
	if tc := strings.TrimSpace(*targetCommitish); tc != "" {
		reqBody["target_commitish"] = tc
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/releases"), nil, reqBody, stdout)
}

func runReleaseLock(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("release lock", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := bindClientFlags(fs)
	releaseID := fs.String("release-id", "", "Release UUIDv7")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id, err := resolveIDArg(fs, *releaseID, "release-id")
	if err != nil {
		return err
	}
	client, owner, repoName, err := newAPIClient(common)
	if err != nil {
		return err
	}
	return client.doJSON(ctx, http.MethodPost, repoAPIPath(owner, repoName, "/releases/"+url.PathEscape(id)+"/lock"), nil, map[string]any{}, stdout)
}
