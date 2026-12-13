import type {
  AgentRun,
  FailedTestDetail,
  Intent,
  LineAttribution,
  RepoPolicy,
  StaticCheckResult,
  StructuredPlan,
  VerificationBundle
} from './types';

export function shortID(value?: string | null, len = 8): string {
  if (!value) return '—';
  return value.length <= len ? value : value.slice(0, len);
}

export function formatDurationMs(ms?: number | null): string {
  if (ms === null || ms === undefined) return '—';
  if (ms < 1000) return `${ms}ms`;
  const sec = ms / 1000;
  if (sec < 60) return `${sec.toFixed(1)}s`;
  const min = Math.floor(sec / 60);
  const rem = Math.round(sec % 60);
  return `${min}m ${rem}s`;
}

export function formatBytes(bytes?: number | null): string {
  if (bytes === null || bytes === undefined || Number.isNaN(bytes)) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${kb.toFixed(1)} KiB`;
  const mb = kb / 1024;
  if (mb < 1024) return `${mb.toFixed(2)} MiB`;
  return `${(mb / 1024).toFixed(2)} GiB`;
}

export function formatTokens(n?: number | null): string {
  if (n === null || n === undefined) return '0';
  return n.toLocaleString('en-US');
}

export function formatUSD(usd?: number | null): string {
  if (usd === null || usd === undefined) return '$0.0000';
  return `$${usd.toFixed(4)}`;
}

export function formatUTC(ts?: string | null): string {
  if (!ts) return '—';
  return ts.replace('T', ' ').replace('Z', ' UTC');
}

export function isImageMimeType(mime?: string | null): boolean {
  if (!mime) return false;
  const base = mime.split(';')[0].trim().toLowerCase();
  return (
    base === 'image/png' ||
    base === 'image/jpeg' ||
    base === 'image/jpg' ||
    base === 'image/webp' ||
    base === 'image/gif'
  );
}

export function isTextMimeType(mime?: string | null): boolean {
  if (!mime) return true;
  const base = mime.split(';')[0].trim().toLowerCase();
  return (
    base.startsWith('text/') ||
    base === 'application/json' ||
    base === 'application/xml' ||
    base === 'application/sarif+json' ||
    base.endsWith('+json') ||
    base.endsWith('+xml')
  );
}

export function parseJSONSafe<T>(raw: string | null | undefined, fallback: T): T {
  if (!raw || !raw.trim()) return fallback;
  try {
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

export function parseRepoPolicy(raw?: string | null): RepoPolicy {
  const defaults: RepoPolicy = {
    allow_operator_approve_agent: true,
    allow_human_self_approve: false,
    require_plan_gate: true,
    require_verification: true,
    require_hitl_untaint_before_write: false,
    allow_clean_agents_md_edit: false,
    sensitive_path_globs: [],
    protected_branches: [],
    debounce_window_sec: 20,
    read_deny_path_globs: [],
    secret_scan_push_enabled: null,
    require_attestation_on_merge: false,
    require_codeowners: false
  };
  const parsed = parseJSONSafe<Partial<RepoPolicy>>(raw, {});
  return {
    ...defaults,
    ...parsed,
    sensitive_path_globs: Array.isArray(parsed.sensitive_path_globs) ? parsed.sensitive_path_globs : [],
    protected_branches: Array.isArray(parsed.protected_branches) ? parsed.protected_branches : [],
    read_deny_path_globs: Array.isArray(parsed.read_deny_path_globs) ? parsed.read_deny_path_globs : []
  };
}

export function parseStructuredPlan(intent: Intent): StructuredPlan {
  const parsed = parseJSONSafe<StructuredPlan>(intent.plan_structured_json, {});
  return {
    summary: parsed.summary || intent.plan_markdown || '',
    planned_changes: Array.isArray(parsed.planned_changes) ? parsed.planned_changes : [],
    target_path_globs: Array.isArray(parsed.target_path_globs) ? parsed.target_path_globs : [],
    test_strategy: parsed.test_strategy ?? { commands: [], expected_risks: [] }
  };
}

export function parseAcceptanceCriteria(intent: Intent): string[] {
  const parsed = parseJSONSafe<unknown>(intent.acceptance_criteria_json, []);
  return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : [];
}

export function extractLineAttributionsFromRuns(
  runs: AgentRun[],
  filePath: string
): LineAttribution[] {
  const out: LineAttribution[] = [];
  for (const run of runs) {
    const trace = parseJSONSafe<{
      files?: Array<{
        path?: string;
        conversations?: Array<{
          contributor?: { type?: string; model_id?: string };
          ranges?: Array<{ start_line?: number; end_line?: number; content_hash?: string }>;
        }>;
      }>;
    }>(run.agent_trace_json, {});
    if (!Array.isArray(trace.files)) continue;
    for (const f of trace.files) {
      if (f.path !== filePath || !Array.isArray(f.conversations)) continue;
      for (const conv of f.conversations) {
        const ctype = conv.contributor?.type;
        const normalizedType: LineAttribution['contributor_type'] =
          ctype === 'ai' || ctype === 'human' || ctype === 'mixed' ? ctype : 'unknown';
        for (const r of conv.ranges ?? []) {
          if (typeof r.start_line === 'number' && typeof r.end_line === 'number') {
            out.push({
              start_line: r.start_line,
              end_line: r.end_line,
              contributor_type: normalizedType,
              model_id: conv.contributor?.model_id ?? run.gen_ai_request_model,
              agent_run_id: run.id,
              content_hash: r.content_hash ?? null
            });
          }
        }
      }
    }
  }
  return out;
}

export interface NormalizedBundleView {
  total: number;
  passed: number;
  failed: number;
  skipped: number;
  affectedSubsetOnly: boolean;
  failedTests: FailedTestDetail[];
  coverageAvailable: boolean;
  coverageBefore: number | null;
  coverageAfter: number | null;
  coverageDeltaPct: number | null;
  staticChecks: StaticCheckResult[];
  isFlaky: boolean;
  flakyConfidence: number;
  retriedCount: number;
  flakyTestNames: string[];
  historicalPassRate: number | null;
  cacheHitRatio: number | null;
}

export function normalizeBundle(bundle: VerificationBundle): NormalizedBundleView {
  const total = bundle.test_summary?.total ?? bundle.tests_total ?? 0;
  const passed = bundle.test_summary?.passed ?? bundle.tests_passed ?? 0;
  const failed = bundle.test_summary?.failed ?? bundle.tests_failed ?? 0;
  const skipped = bundle.test_summary?.skipped ?? bundle.tests_skipped ?? 0;
  const affectedSubsetOnly = bundle.test_summary?.affected_subset_only ?? false;
  const failedTests = bundle.test_summary?.failed_tests ?? [];

  const covDelta =
    bundle.coverage_delta?.delta_pct ??
    bundle.coverage_report?.delta_pct ??
    bundle.coverage_delta_pct ??
    null;
  const coverageAvailable =
    bundle.coverage_delta?.available ?? (covDelta !== null || Boolean(bundle.coverage_report));

  let staticChecks: StaticCheckResult[] = bundle.static_checks ?? [];
  if (staticChecks.length === 0 && bundle.sast_summary_json) {
    const parsed = parseJSONSafe<{ checks?: StaticCheckResult[]; static_checks?: StaticCheckResult[] }>(
      bundle.sast_summary_json,
      {}
    );
    staticChecks = parsed.checks ?? parsed.static_checks ?? [];
  }

  const flakyTestNames = bundle.flaky?.flaky_test_names ?? bundle.flaky_tests ?? [];
  const isFlaky = bundle.flaky?.is_flaky ?? (bundle.status === 'flaky' || flakyTestNames.length > 0);
  const cacheHitRatio =
    bundle.dagger_cache_hit_ratio !== undefined && bundle.dagger_cache_hit_ratio !== null
      ? bundle.dagger_cache_hit_ratio
      : bundle.dagger_cache_hit
        ? 1.0
        : null;

  return {
    total,
    passed,
    failed,
    skipped,
    affectedSubsetOnly,
    failedTests,
    coverageAvailable,
    coverageBefore: bundle.coverage_delta?.line_pct_before ?? bundle.coverage_report?.base_line_rate_pct ?? null,
    coverageAfter: bundle.coverage_delta?.line_pct_after ?? bundle.coverage_report?.line_rate_pct ?? null,
    coverageDeltaPct: covDelta,
    staticChecks,
    isFlaky,
    flakyConfidence: bundle.flaky?.flaky_confidence ?? 0,
    retriedCount: bundle.flaky?.retried_count ?? 0,
    flakyTestNames,
    historicalPassRate: bundle.flaky?.historical_pass_rate ?? null,
    cacheHitRatio
  };
}

export function statusBadgeClasses(status: string): string {
  switch (status) {
    case 'merged':
    case 'completed':
    case 'immutable':
    case 'winner':
      return 'bg-gh-done-subtle text-gh-done border-gh-done-border';
    case 'passed':
    case 'approved':
    case 'plan_approved':
    case 'clean':
    case 'ok':
    case 'allowed':
    case 'succeeded':
    case 'resolved':
    case 'open':
    case 'active':
    case 'published':
      return 'bg-gh-success-subtle text-gh-success border-gh-success-border';
    case 'failed':
    case 'error':
    case 'conflicted':
    case 'changes_requested':
    case 'quarantined':
    case 'denied':
    case 'critical':
    case 'security_block':
    case 'blocking':
    case 'aborted':
    case 'abandoned':
    case 'closed':
    case 'disabled':
      return 'bg-gh-danger-subtle text-gh-danger border-gh-danger-border';
    case 'flaky':
    case 'tainted':
    case 'plan_pending':
    case 'warning':
    case 'suggestion':
    case 'merging':
    case 'waiting_hitl':
    case 'prerelease':
    case 'archived':
      return 'bg-gh-attention-subtle text-gh-attention border-gh-attention-border';
    case 'in_progress':
    case 'running':
    case 'planning':
    case 'note':
    case 'admin':
    case 'owner':
      return 'bg-gh-accent-subtle text-gh-accent border-gh-accent-border';
    default:
      return 'bg-gh-subtle text-gh-muted border-gh-border';
  }
}

export function solidStatePillClasses(status: string): string {
  switch (status) {
    case 'open':
    case 'passed':
    case 'approved':
    case 'plan_approved':
      return 'bg-gh-success-emphasis text-gh-on-emphasis';
    case 'merged':
    case 'completed':
      return 'bg-gh-done-emphasis text-gh-on-emphasis';
    case 'closed':
    case 'failed':
    case 'abandoned':
    case 'changes_requested':
      return 'bg-gh-danger-emphasis text-gh-on-emphasis';
    case 'plan_pending':
    case 'merging':
      return 'bg-gh-attention-emphasis text-gh-on-emphasis';
    case 'in_progress':
      return 'bg-gh-accent-emphasis text-gh-on-emphasis';
    default:
      return 'bg-gh-subtle text-gh-muted border border-gh-border';
  }
}
