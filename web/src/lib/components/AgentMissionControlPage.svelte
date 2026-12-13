<script lang="ts">
  import type {
    AgentIdentity,
    MintTokenResponse,
    MissionAgentRunItem,
    MissionControlResponse,
    MissionIntentItem,
    MissionStackItem,
    MissionTokenItem,
    RepoSummary,
    User
  } from '../types';
  import { repoTabPath, type AgentsTab } from '../router';
  import * as api from '../api';
  import {
    formatDurationMs,
    formatTokens,
    formatUSD,
    formatUTC,
    shortID,
    statusBadgeClasses
  } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    activeTab: AgentsTab;
    currentUser: User | null;
    repos: RepoSummary[];
    sseTick: number;
    onNavigate: (path: string, replace?: boolean) => void;
    onMissionUpdated: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    activeTab,
    currentUser,
    repos,
    sseTick,
    onNavigate,
    onMissionUpdated,
    onNotify
  }: Props = $props();

  let data = $state<MissionControlResponse | null>(null);
  let loading = $state(false);
  let loadError = $state<string | null>(null);

  // Queue tab filters
  type QueueFilter = 'all' | 'hitl1' | 'hitl2' | 'tainted' | 'conflicts';
  let queueFilter = $state<QueueFilter>('all');
  let queueQuery = $state('');
  let queueRepoFilter = $state('');

  // Taint Radar filters & inline action state
  type TaintFilter = 'all' | 'tainted' | 'clean';
  let taintFilter = $state<TaintFilter>('all');
  let taintQuery = $state('');
  let untaintOpenId = $state<string | null>(null);
  let untaintReasons = $state<Record<string, string>>({});
  let busyTokenId = $state<string | null>(null);

  // Fleet tab: register agent modal/panel + toggle
  let registerModalOpen = $state(false);
  let fleetQuery = $state('');
  let newAgentSlug = $state('');
  let newAgentDisplayName = $state('');
  let newAgentKind = $state<'local_cli' | 'cloud_agent' | 'ci_bot' | 'review_bot'>('local_cli');
  let newAgentRuntime = $state('claude-code');
  let newAgentModel = $state('');
  let creatingAgent = $state(false);
  let togglingAgentId = $state<string | null>(null);

  // Connect Kit state
  type ConnectPreset = 'readonly' | 'standard' | 'review_bot' | 'custom';
  type SnippetTab = 'claude' | 'cursor' | 'codex' | 'stdio' | 'agit';
  const ALL_SCOPES = [
    'read:repo',
    'read:external_context',
    'write:intent_plan',
    'write:changes',
    'exec:verify',
    'write:telemetry',
    'write:review_feedback'
  ] as const;

  let connectRepoSlug = $state('');
  let connectAgentId = $state('');
  let connectPreset = $state<ConnectPreset>('standard');
  let connectScopes = $state<string[]>([
    'read:repo',
    'write:intent_plan',
    'write:changes',
    'exec:verify',
    'write:telemetry'
  ]);
  let connectWriteGlobs = $state('src/**\ntests/**');
  let connectDenyGlobs = $state('.env*\nsecrets/**\n.github/workflows/**');
  let connectMaxTokens = $state(2000000);
  let connectMaxCostUSD = $state('5.00');
  let connectTTLSeconds = $state(14400);
  let connectLabel = $state('');
  let mintingConnect = $state(false);
  let mintedConnect = $state<MintTokenResponse | null>(null);
  let activeSnippetTab = $state<SnippetTab>('claude');
  let copiedKey = $state<string | null>(null);

  function splitRepoSlug(slug: string): { owner: string; repo: string } {
    const idx = slug.indexOf('/');
    if (idx <= 0) return { owner: slug, repo: '' };
    return { owner: slug.slice(0, idx), repo: slug.slice(idx + 1) };
  }

  function splitGlobLines(raw: string): string[] {
    return raw
      .split(/[,\n]/)
      .map((s) => s.trim())
      .filter(Boolean);
  }

  function switchTab(tab: AgentsTab) {
    onNavigate(tab === 'overview' ? '/agents' : `/agents?tab=${tab}`, true);
  }

  function jumpToRepo(slug: string) {
    const { owner, repo } = splitRepoSlug(slug);
    if (owner && repo) onNavigate(repoTabPath(owner, repo, 'code'));
  }

  function jumpToIntent(slug: string, intentId: string) {
    const { owner, repo } = splitRepoSlug(slug);
    if (owner && repo) onNavigate(repoTabPath(owner, repo, 'intents', { intentId }));
  }

  function jumpToStack(slug: string, stackId: string) {
    const { owner, repo } = splitRepoSlug(slug);
    if (owner && repo) onNavigate(repoTabPath(owner, repo, 'stacks', { stackId }));
  }

  function jumpToRuns(slug: string) {
    const { owner, repo } = splitRepoSlug(slug);
    if (owner && repo) onNavigate(repoTabPath(owner, repo, 'runs'));
  }

  async function loadMission() {
    if (!currentUser) return;
    loading = true;
    loadError = null;
    try {
      data = await api.getMissionControl(50);
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to load Mission Control';
      loadError = msg;
      onNotify('error', msg);
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    const _tick = sseTick;
    const _uid = currentUser?.id;
    void _tick;
    void _uid;
    void loadMission();
  });

  $effect(() => {
    if (!connectRepoSlug && repos.length > 0) {
      connectRepoSlug = `${repos[0].owner_slug}/${repos[0].name}`;
    }
  });

  $effect(() => {
    const list = data?.registered_agents ?? [];
    if (!connectAgentId && list.length > 0) {
      const firstActive = list.find((a) => a.is_active) ?? list[0];
      connectAgentId = firstActive.id;
    }
  });

  // Derived collections
  const summary = $derived(data?.summary ?? null);
  const pendingIntents = $derived(data?.pending_plan_intents ?? []);
  const pendingStacks = $derived(data?.pending_review_stacks ?? []);
  const activeTokens = $derived(data?.active_capability_tokens ?? []);
  const recentRuns = $derived(data?.recent_agent_runs ?? []);
  const registeredAgents = $derived(data?.registered_agents ?? []);

  type CombinedQueueItem =
    | {
        kind: 'hitl1';
        id: string;
        repoSlug: string;
        title: string;
        seq: number;
        tainted: boolean;
        hasConflicts: boolean;
        updatedAt: string;
        intent: MissionIntentItem;
      }
    | {
        kind: 'hitl2';
        id: string;
        repoSlug: string;
        title: string;
        seq: number;
        tainted: boolean;
        hasConflicts: boolean;
        updatedAt: string;
        stack: MissionStackItem;
      };

  const combinedQueue = $derived.by<CombinedQueueItem[]>(() => {
    const items: CombinedQueueItem[] = [
      ...pendingIntents.map(
        (intent): CombinedQueueItem => ({
          kind: 'hitl1',
          id: `intent:${intent.id}`,
          repoSlug: intent.repo_slug,
          title: intent.title,
          seq: intent.sequence_no,
          tainted: intent.is_tainted,
          hasConflicts: false,
          updatedAt: intent.updated_at,
          intent
        })
      ),
      ...pendingStacks.map(
        (stack): CombinedQueueItem => ({
          kind: 'hitl2',
          id: `stack:${stack.id}`,
          repoSlug: stack.repo_slug,
          title: stack.title,
          seq: stack.sequence_no,
          tainted: stack.tainted,
          hasConflicts: stack.has_conflicts,
          updatedAt: stack.updated_at,
          stack
        })
      )
    ];
    return items.sort((a, b) => {
      // Surface tainted / conflicted items first, then newest updated
      const aUrgent = (a.tainted ? 2 : 0) + (a.hasConflicts ? 1 : 0);
      const bUrgent = (b.tainted ? 2 : 0) + (b.hasConflicts ? 1 : 0);
      if (aUrgent !== bUrgent) return bUrgent - aUrgent;
      return b.updatedAt.localeCompare(a.updatedAt);
    });
  });

  const queueRepos = $derived.by(() => {
    const set = new Set<string>();
    for (const item of combinedQueue) {
      if (item.repoSlug) set.add(item.repoSlug);
    }
    return Array.from(set).sort();
  });

  const filteredQueue = $derived.by(() => {
    const q = queueQuery.trim().toLowerCase();
    return combinedQueue.filter((item) => {
      if (queueFilter === 'hitl1' && item.kind !== 'hitl1') return false;
      if (queueFilter === 'hitl2' && item.kind !== 'hitl2') return false;
      if (queueFilter === 'tainted' && !item.tainted) return false;
      if (queueFilter === 'conflicts' && !item.hasConflicts) return false;
      if (queueRepoFilter && item.repoSlug !== queueRepoFilter) return false;
      if (q) {
        const extra = item.kind === 'hitl2' ? item.stack.intent_title ?? '' : item.intent.spec_markdown ?? '';
        return (
          item.title.toLowerCase().includes(q) ||
          item.repoSlug.toLowerCase().includes(q) ||
          extra.toLowerCase().includes(q)
        );
      }
      return true;
    });
  });

  const sortedTokens = $derived.by(() => {
    const rank = (t: MissionTokenItem) =>
      t.taint_state === 'quarantined' ? 3 : t.taint_state === 'tainted' ? 2 : 1;
    return [...activeTokens].sort((a, b) => {
      const diff = rank(b) - rank(a);
      if (diff !== 0) return diff;
      return (b.last_used_at || b.created_at).localeCompare(a.last_used_at || a.created_at);
    });
  });

  const filteredTokens = $derived.by(() => {
    const q = taintQuery.trim().toLowerCase();
    return sortedTokens.filter((tok) => {
      if (taintFilter === 'tainted' && tok.taint_state === 'clean') return false;
      if (taintFilter === 'clean' && tok.taint_state !== 'clean') return false;
      if (q) {
        return (
          tok.token_hint.toLowerCase().includes(q) ||
          tok.repo_slug.toLowerCase().includes(q) ||
          tok.agent_name.toLowerCase().includes(q) ||
          tok.agent_slug.toLowerCase().includes(q) ||
          tok.operator_username.toLowerCase().includes(q) ||
          (tok.taint_reason ?? '').toLowerCase().includes(q)
        );
      }
      return true;
    });
  });

  const agentStatsById = $derived.by(() => {
    const map: Record<string, { runs: number; tokens: number; cost: number; activeSessions: number }> = {};
    for (const run of recentRuns) {
      const entry = (map[run.agent_identity_id] ??= { runs: 0, tokens: 0, cost: 0, activeSessions: 0 });
      entry.runs += 1;
      entry.tokens += (run.input_tokens || 0) + (run.output_tokens || 0);
      entry.cost += run.cost_usd || 0;
    }
    for (const tok of activeTokens) {
      const entry = (map[tok.agent_identity_id] ??= { runs: 0, tokens: 0, cost: 0, activeSessions: 0 });
      entry.activeSessions += 1;
    }
    return map;
  });

  const filteredFleet = $derived.by(() => {
    const q = fleetQuery.trim().toLowerCase();
    if (!q) return registeredAgents;
    return registeredAgents.filter(
      (ag) =>
        ag.display_name.toLowerCase().includes(q) ||
        ag.slug.toLowerCase().includes(q) ||
        ag.agent_kind.toLowerCase().includes(q) ||
        ag.runtime_family.toLowerCase().includes(q) ||
        (ag.default_model ?? '').toLowerCase().includes(q)
    );
  });

  const verificationTotal24h = $derived(
    (summary?.verifications_passed_24h ?? 0) + (summary?.verifications_failed_24h ?? 0)
  );
  const verificationPassPct = $derived(
    verificationTotal24h > 0
      ? Math.round(((summary?.verifications_passed_24h ?? 0) / verificationTotal24h) * 100)
      : null
  );

  // Helpers for bars & metrics
  function ratioPct(used: number, max?: number | null): number {
    if (!max || max <= 0) return 0;
    return Math.min(100, Math.max(0, Math.round((used / max) * 100)));
  }

  function burnBarClass(pct: number): string {
    if (pct >= 90) return 'mc-bar-danger';
    if (pct >= 70) return 'mc-bar-attention';
    return 'mc-bar-accent';
  }

  function cacheHitPct(run: MissionAgentRunItem): number | null {
    if (!run.input_tokens || run.input_tokens <= 0 || !run.cache_read_tokens) return null;
    return Math.min(100, Math.round((run.cache_read_tokens / run.input_tokens) * 100));
  }

  // Token actions
  async function handleUntaint(tok: MissionTokenItem) {
    const { owner, repo } = splitRepoSlug(tok.repo_slug);
    if (!owner || !repo) return;
    const reason = (untaintReasons[tok.id] || 'Reviewed untrusted context in Mission Control').trim();
    busyTokenId = tok.id;
    try {
      await api.untaintToken(owner, repo, tok.id, reason);
      untaintOpenId = null;
      await loadMission();
      await onMissionUpdated();
      onNotify('success', `Untainted token ${tok.token_hint}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to untaint token');
    } finally {
      busyTokenId = null;
    }
  }

  async function handleRevoke(tok: MissionTokenItem) {
    const { owner, repo } = splitRepoSlug(tok.repo_slug);
    if (!owner || !repo) return;
    busyTokenId = tok.id;
    try {
      await api.revokeToken(owner, repo, tok.id);
      await loadMission();
      await onMissionUpdated();
      onNotify('success', `Revoked capability token ${tok.token_hint}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to revoke token');
    } finally {
      busyTokenId = null;
    }
  }

  // Fleet actions
  async function handleRegisterAgent(e: SubmitEvent) {
    e.preventDefault();
    if (!newAgentSlug.trim() || !newAgentDisplayName.trim()) return;
    creatingAgent = true;
    try {
      const created = await api.createAgent({
        slug: newAgentSlug.trim(),
        display_name: newAgentDisplayName.trim(),
        agent_kind: newAgentKind,
        runtime_family: newAgentRuntime.trim() || 'custom',
        default_model: newAgentModel.trim() || undefined
      });
      newAgentSlug = '';
      newAgentDisplayName = '';
      newAgentModel = '';
      registerModalOpen = false;
      connectAgentId = created.id;
      await loadMission();
      await onMissionUpdated();
      onNotify('success', `Registered coding agent "${created.display_name}" (${created.slug})`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to register agent');
    } finally {
      creatingAgent = false;
    }
  }

  async function handleToggleAgent(ag: AgentIdentity) {
    togglingAgentId = ag.id;
    try {
      await api.updateAgent(ag.id, { is_active: !ag.is_active });
      await loadMission();
      await onMissionUpdated();
      onNotify('success', `${ag.is_active ? 'Disabled' : 'Activated'} agent ${ag.slug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update agent');
    } finally {
      togglingAgentId = null;
    }
  }

  // Connect Kit presets & minting
  function applyPreset(preset: ConnectPreset) {
    connectPreset = preset;
    if (preset === 'readonly') {
      connectScopes = ['read:repo', 'write:telemetry'];
      connectWriteGlobs = '';
      connectDenyGlobs = '.env*\nsecrets/**';
      connectMaxTokens = 1000000;
      connectMaxCostUSD = '1.50';
      connectTTLSeconds = 7200;
    } else if (preset === 'standard') {
      connectScopes = ['read:repo', 'write:intent_plan', 'write:changes', 'exec:verify', 'write:telemetry'];
      connectWriteGlobs = 'src/**\ntests/**';
      connectDenyGlobs = '.env*\nsecrets/**\n.github/workflows/**';
      connectMaxTokens = 2000000;
      connectMaxCostUSD = '5.00';
      connectTTLSeconds = 14400;
    } else if (preset === 'review_bot') {
      connectScopes = ['read:repo', 'write:review_feedback', 'write:telemetry'];
      connectWriteGlobs = '';
      connectDenyGlobs = '.env*\nsecrets/**';
      connectMaxTokens = 1000000;
      connectMaxCostUSD = '2.00';
      connectTTLSeconds = 7200;
    }
  }

  function toggleConnectScope(scope: string) {
    connectPreset = 'custom';
    if (connectScopes.includes(scope)) {
      connectScopes = connectScopes.filter((s) => s !== scope);
    } else {
      connectScopes = [...connectScopes, scope];
    }
  }

  async function handleMintConnectToken(e: SubmitEvent) {
    e.preventDefault();
    const { owner, repo } = splitRepoSlug(connectRepoSlug);
    if (!owner || !repo) {
      onNotify('error', 'Select a target repository first.');
      return;
    }
    if (!connectAgentId) {
      onNotify('error', 'Select or register an Agent Identity first.');
      return;
    }
    mintingConnect = true;
    try {
      const writeGlobs = splitGlobLines(connectWriteGlobs);
      const denyGlobs = splitGlobLines(connectDenyGlobs);
      const parsedCost = connectMaxCostUSD.trim() ? Number(connectMaxCostUSD) : null;
      const res = await api.mintToken(owner, repo, {
        agent_identity_id: connectAgentId,
        label: connectLabel.trim() || undefined,
        scopes: connectScopes.length > 0 ? connectScopes : ['read:repo'],
        path_globs: writeGlobs,
        write_path_globs: writeGlobs,
        deny_path_globs: denyGlobs.length > 0 ? denyGlobs : undefined,
        ttl_seconds: Math.max(60, Number(connectTTLSeconds) || 14400),
        max_token_budget: Math.max(1000, Number(connectMaxTokens) || 2000000),
        max_cost_usd: parsedCost !== null && !Number.isNaN(parsedCost) ? parsedCost : null
      });
      mintedConnect = res;
      await loadMission();
      await onMissionUpdated();
      onNotify('success', `Minted vsc_ capability token (${res.token_hint}) — snippets updated!`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to mint capability token');
    } finally {
      mintingConnect = false;
    }
  }

  const originURL = $derived(
    typeof window !== 'undefined' && window.location?.origin
      ? window.location.origin
      : 'http://localhost:8080'
  );

  const selectedRepoObj = $derived.by(() => {
    const { owner, repo } = splitRepoSlug(connectRepoSlug);
    return repos.find((r) => r.owner_slug === owner && r.name === repo) ?? repos[0] ?? null;
  });

  const liveTokenValue = $derived(mintedConnect?.plaintext_token || '<VERSET_VSC_TOKEN>');

  const connectSnippets = $derived.by<Record<SnippetTab, { title: string; subtitle: string; code: string; note?: string }>>(() => {
    const targetOwner = selectedRepoObj?.owner_slug || 'owner';
    const targetRepo = selectedRepoObj?.name || 'repo';
    const defaultBranch = selectedRepoObj?.default_branch || 'main';
    const tok = liveTokenValue;
    const origin = originURL;

    return {
      claude: {
        title: 'Claude Code CLI',
        subtitle: 'Registers Verset MCP 2026-07-28 HTTP endpoint directly in Claude Code',
        code: `claude mcp add --transport http verset ${origin}/mcp \\\n  --header "Authorization: Bearer ${tok}" \\\n  --header "MCP-Protocol-Version: 2026-07-28"`
      },
      cursor: {
        title: 'Cursor / VS Code (.cursor/mcp.json)',
        subtitle: 'Drop into .cursor/mcp.json or .vscode/mcp.json in your workspace root',
        code: JSON.stringify(
          {
            mcpServers: {
              verset: {
                url: `${origin}/mcp`,
                headers: {
                  Authorization: `Bearer ${tok}`,
                  'MCP-Protocol-Version': '2026-07-28'
                }
              }
            }
          },
          null,
          2
        )
      },
      codex: {
        title: 'Codex CLI / Generic MCP (2026-07-28 Stateless)',
        subtitle: 'Stateless Streamable HTTP call — include Mcp-Name on tools/call, resources/read & prompts/get',
        note: 'In MCP 2026-07-28 stateless mode, clients MUST send the Mcp-Name header on tools/call, resources/read, and prompts/get.',
        code: `# 1. Discover tools\ncurl -sS -X POST "${origin}/mcp" \\\n  -H "Authorization: Bearer ${tok}" \\\n  -H "MCP-Protocol-Version: 2026-07-28" \\\n  -H "Content-Type: application/json" \\\n  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'\n\n# 2. Invoke a tool (Mcp-Name header required in stateless mode)\ncurl -sS -X POST "${origin}/mcp" \\\n  -H "Authorization: Bearer ${tok}" \\\n  -H "MCP-Protocol-Version: 2026-07-28" \\\n  -H "Mcp-Name: verset_repo_map" \\\n  -H "Content-Type: application/json" \\\n  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"verset_repo_map","arguments":{"owner":"${targetOwner}","repo":"${targetRepo}"}}}'`
      },
      stdio: {
        title: 'Local Stdio Bridge (verset mcp stdio)',
        subtitle: 'Zero-network stdio wrapper for local IDEs and desktop MCP hosts',
        code: `verset mcp stdio --token "${tok}"\n\n# Optional explicit server URL override:\nVERSET_URL="${origin}" verset mcp stdio --token "${tok}"`
      },
      agit: {
        title: 'AGit Stacked Push (git push)',
        subtitle: 'Clone over HTTP and push directly into a Verset jj-backed Change Stack',
        code: `git clone ${origin}/${targetOwner}/${targetRepo}.git\ncd ${targetRepo}\n\n# Create or amend commits locally, then push a Change Stack via AGit:\ngit push origin HEAD:refs/for/${defaultBranch}/agent-change-topic`
      }
    };
  });

  const activeSnippet = $derived(connectSnippets[activeSnippetTab]);

  async function copyText(text: string, key: string, label: string) {
    try {
      await navigator.clipboard.writeText(text);
      copiedKey = key;
      onNotify('success', `Copied ${label} to clipboard`);
      setTimeout(() => {
        if (copiedKey === key) copiedKey = null;
      }, 1800);
    } catch {
      onNotify('error', 'Clipboard copy failed');
    }
  }

  const tabs = $derived<Array<{ id: AgentsTab; label: string; icon: IconName; count?: number; alert?: boolean }>>([
    { id: 'overview', label: 'Overview', icon: 'activity' },
    {
      id: 'queue',
      label: 'HITL Queue',
      icon: 'checklist',
      count: (summary?.pending_hitl1 ?? 0) + (summary?.pending_hitl2 ?? 0)
    },
    {
      id: 'taint',
      label: 'Taint & Tokens',
      icon: 'shield',
      count: summary?.active_vsc_tokens ?? activeTokens.length,
      alert: (summary?.tainted_tokens ?? 0) > 0
    },
    {
      id: 'fleet',
      label: 'Agent Fleet',
      icon: 'bot',
      count: registeredAgents.length
    },
    { id: 'connect', label: 'Connect Kit', icon: 'terminal' }
  ]);
</script>

<div class="gh-page space-y-5" data-testid="agent-mission-control-page" data-repos={repos.length}>
  <!-- Mission Control Header -->
  <header class="flex flex-wrap items-start justify-between gap-3">
    <div class="flex items-start gap-3">
      <div class="mc-brand-badge">
        <Icons name="bot" size={20} />
      </div>
      <div>
        <div class="flex flex-wrap items-center gap-2">
          <h1 class="text-xl font-semibold tracking-tight text-gh-fg">Coding Agent Mission Control</h1>
          <span class="gh-pill gh-pill-accent font-mono">MCP 2026-07-28</span>
          {#if summary && summary.tainted_tokens > 0}
            <span class="gh-pill gh-pill-danger" data-testid="mc-header-taint-alert">
              <Icons name="shield-alert" size={12} />
              <span>{summary.tainted_tokens} Tainted Session{summary.tainted_tokens === 1 ? '' : 's'}</span>
            </span>
          {/if}
        </div>
        <p class="mt-0.5 text-xs text-gh-muted">
          Cross-repository command center for HITL-1 plan gates, HITL-2 stack reviews, sticky-taint isolation, GenAI spend, and one-click agent onboarding.
        </p>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <button
        type="button"
        onclick={() => switchTab('connect')}
        class="gh-btn-primary"
        data-testid="mc-connect-agent-cta"
      >
        <Icons name="zap" size={13} />
        <span>Connect Coding Agent</span>
      </button>
      <button
        type="button"
        disabled={loading}
        onclick={() => void loadMission().then(() => onMissionUpdated())}
        class="gh-btn"
        data-testid="mc-refresh-btn"
      >
        <Icons name="sync" size={13} />
        <span>{loading ? 'Refreshing…' : 'Refresh'}</span>
      </button>
    </div>
  </header>

  {#if !currentUser}
    <div class="gh-empty">
      <div class="mx-auto flex h-12 w-12 items-center justify-center rounded-full border border-gh-border bg-gh-subtle text-gh-muted">
        <Icons name="lock" size={20} />
      </div>
      <h2 class="mt-3 text-sm font-semibold text-gh-fg">Human Operator Sign-In Required</h2>
      <p class="mt-1 text-xs text-gh-muted">
        Mission Control aggregates cross-repository HITL approval queues, capability token budgets, and taint radar telemetry for signed-in operators.
      </p>
    </div>
  {:else}
    <!-- 5-Card KPI Strip -->
    {#if summary}
      <section class="mc-kpi-grid" aria-label="Mission Control KPIs" data-testid="mc-kpi-strip">
        <button
          type="button"
          onclick={() => switchTab('fleet')}
          class="gh-kpi-card mc-kpi-interactive text-left"
          data-testid="mc-kpi-active-agents"
        >
          <div class="gh-kpi-label">
            <Icons name="bot" size={13} class="text-gh-accent" />
            <span>Active Coding Agents</span>
          </div>
          <div class="gh-kpi-value">{summary.active_agents}</div>
          <div class="mt-1 text-[11px] text-gh-muted">
            {registeredAgents.length} registered · {summary.active_vsc_tokens} live <code class="font-mono">vsc_</code>
          </div>
        </button>

        <button
          type="button"
          onclick={() => {
            queueFilter = 'hitl1';
            switchTab('queue');
          }}
          class="gh-kpi-card mc-kpi-interactive text-left {summary.pending_hitl1 > 0 ? 'mc-kpi-attention-accent' : ''}"
          data-testid="mc-kpi-hitl1"
        >
          <div class="gh-kpi-label">
            <Icons name="checklist" size={13} class="text-gh-attention" />
            <span>Pending HITL-1 Plan Gates</span>
          </div>
          <div class="gh-kpi-value">{summary.pending_hitl1}</div>
          <div class="mt-1 text-[11px] text-gh-muted">
            Awaiting plan approval &amp; write unlock
          </div>
        </button>

        <button
          type="button"
          onclick={() => {
            queueFilter = 'hitl2';
            switchTab('queue');
          }}
          class="gh-kpi-card mc-kpi-interactive text-left"
          data-testid="mc-kpi-hitl2"
        >
          <div class="gh-kpi-label">
            <Icons name="git-pull-request" size={13} class="text-gh-done" />
            <span>Pending HITL-2 Stack Reviews</span>
          </div>
          <div class="gh-kpi-value">{summary.pending_hitl2}</div>
          <div class="mt-1 text-[11px] text-gh-muted">
            Across {summary.total_repos} accessible repos
          </div>
        </button>

        <button
          type="button"
          onclick={() => {
            taintFilter = summary.tainted_tokens > 0 ? 'tainted' : 'all';
            switchTab('taint');
          }}
          class="gh-kpi-card mc-kpi-interactive text-left {summary.tainted_tokens > 0 ? 'mc-kpi-danger' : ''}"
          data-testid="mc-kpi-tainted"
        >
          <div class="gh-kpi-label {summary.tainted_tokens > 0 ? 'text-gh-danger' : ''}">
            <Icons
              name={summary.tainted_tokens > 0 ? 'shield-alert' : 'shield-check'}
              size={13}
              class={summary.tainted_tokens > 0 ? 'text-gh-danger' : 'text-gh-success'}
            />
            <span>Tainted / Quarantined</span>
          </div>
          <div class="gh-kpi-value {summary.tainted_tokens > 0 ? 'text-gh-danger' : ''}">
            {summary.tainted_tokens}
          </div>
          <div class="mt-1 text-[11px] {summary.tainted_tokens > 0 ? 'text-gh-danger' : 'text-gh-muted'}">
            {summary.tainted_tokens > 0
              ? 'Write-locked — operator triage needed'
              : 'All active sessions clean'}
          </div>
        </button>

        <div class="gh-kpi-card" data-testid="mc-kpi-spend">
          <div class="gh-kpi-label">
            <Icons name="dollar" size={13} class="text-gh-success" />
            <span>24h GenAI Spend &amp; Verify</span>
          </div>
          <div class="gh-kpi-value mc-kpi-spend-val">{formatUSD(summary.cost_24h_usd)}</div>
          <div class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-[11px] text-gh-muted">
            <span>{formatTokens(summary.tokens_24h)} tok</span>
            <span>·</span>
            <span class="text-gh-success">{summary.verifications_passed_24h} pass</span>
            <span>/</span>
            <span class={summary.verifications_failed_24h > 0 ? 'text-gh-danger' : ''}>
              {summary.verifications_failed_24h} fail
            </span>
            {#if verificationPassPct !== null}
              <span>({verificationPassPct}%)</span>
            {/if}
          </div>
        </div>
      </section>
    {/if}

    <!-- 5 Sub-Tabs -->
    <nav class="gh-tab-bar" aria-label="Mission Control sections">
      {#each tabs as t (t.id)}
        <button
          type="button"
          data-testid="mc-tab-{t.id}"
          aria-current={activeTab === t.id ? 'page' : undefined}
          onclick={() => switchTab(t.id)}
          class="gh-tab-item {activeTab === t.id ? 'active' : ''}"
        >
          <Icons name={t.icon} size={14} class={activeTab === t.id ? 'text-gh-fg' : 'text-gh-muted'} />
          <span>{t.label}</span>
          {#if t.alert}
            <span class="h-2 w-2 rounded-full bg-gh-danger-emphasis" title="Tainted sessions require review"></span>
          {/if}
          {#if t.count !== undefined}
            <span class="gh-counter">{t.count}</span>
          {/if}
        </button>
      {/each}
    </nav>

    {#if loading && !data}
      <div class="gh-card p-10 text-center text-xs text-gh-muted">
        Loading Coding Agent Mission Control telemetry…
      </div>
    {:else if loadError && !data}
      <div class="gh-empty">
        <p class="text-xs font-semibold text-gh-danger">{loadError}</p>
        <button type="button" onclick={() => void loadMission()} class="gh-btn mt-3">Retry</button>
      </div>
    {:else if data}
      <!-- ==================== TAB 1: OVERVIEW ==================== -->
      {#if activeTab === 'overview'}
        <div class="mc-overview-grid" data-testid="mc-overview-tab">
          <!-- Left: Cross-Repo HITL Approval Queue -->
          <section class="gh-card">
            <div class="gh-card-header">
              <div class="flex items-center gap-2">
                <Icons name="checklist" size={15} class="text-gh-accent" />
                <span>Cross-Repo HITL Approval Queue</span>
                <span class="gh-counter">{combinedQueue.length}</span>
              </div>
              <button
                type="button"
                onclick={() => switchTab('queue')}
                class="text-xs font-medium text-gh-accent hover:underline"
              >
                Full triage queue →
              </button>
            </div>

            {#if combinedQueue.length === 0}
              <div class="p-8 text-center text-xs text-gh-muted">
                <Icons name="check-circle" size={20} class="mx-auto text-gh-success" />
                <div class="mt-2 font-semibold text-gh-fg">All HITL gates clear</div>
                <p class="mt-1">No pending HITL-1 plan gates or HITL-2 change stack reviews across your repositories.</p>
              </div>
            {:else}
              <div>
                {#each combinedQueue.slice(0, 12) as item (item.id)}
                  <div class="gh-card-row" data-testid="mc-overview-queue-item">
                    <div class="min-w-0 flex-1 space-y-1.5">
                      <div class="flex flex-wrap items-center gap-1.5">
                        {#if item.kind === 'hitl1'}
                          <span class="gh-pill gh-pill-attention">HITL-1 Plan</span>
                        {:else}
                          <span class="gh-pill gh-pill-done">HITL-2 Stack</span>
                        {/if}
                        <button
                          type="button"
                          onclick={() => jumpToRepo(item.repoSlug)}
                          class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[11px] font-medium text-gh-accent hover:underline"
                        >
                          {item.repoSlug}
                        </button>
                        {#if item.tainted}
                          <span class="gh-pill gh-pill-danger">
                            <Icons name="shield-alert" size={11} />
                            <span>TAINTED</span>
                          </span>
                        {/if}
                        {#if item.hasConflicts}
                          <span class="gh-pill gh-pill-danger">CONFLICTS</span>
                        {/if}
                        {#if item.kind === 'hitl1' && item.intent.linked_stacks_count >= 2}
                          <span class="gh-pill gh-pill-done">
                            <Icons name="compare" size={11} />
                            <span>Best-of-{item.intent.linked_stacks_count}</span>
                          </span>
                        {:else if item.kind === 'hitl2' && (item.stack.is_selected || item.stack.rank)}
                          <span class="gh-pill gh-pill-done">
                            <Icons name="award" size={11} />
                            <span>{item.stack.is_selected || item.stack.rank === 1 ? 'Winner #1' : `Rank #${item.stack.rank}`}</span>
                          </span>
                        {/if}
                      </div>

                      <div class="text-xs font-semibold text-gh-fg">
                        <span class="font-mono text-gh-muted">#{item.seq}</span>
                        {item.title}
                      </div>

                      {#if item.kind === 'hitl1'}
                        <div class="flex flex-wrap items-center gap-2 text-[11px] text-gh-muted">
                          <span class="font-mono">plan v{item.intent.plan_version}</span>
                          <span>·</span>
                          <span>{item.intent.linked_stacks_count} linked stack{item.intent.linked_stacks_count === 1 ? '' : 's'}</span>
                          <span>·</span>
                          <span>{formatUTC(item.updatedAt)}</span>
                        </div>
                      {:else}
                        <div class="flex flex-wrap items-center gap-2 text-[11px] text-gh-muted">
                          <span class="font-mono">{item.stack.change_count} change{item.stack.change_count === 1 ? '' : 's'}</span>
                          <span
                            class="gh-pill {item.stack.verified_passed_count >= item.stack.change_count && item.stack.change_count > 0
                              ? 'gh-pill-success'
                              : ''}"
                          >
                            verify {item.stack.verified_passed_count}/{item.stack.change_count}
                          </span>
                          <span
                            class="gh-pill {item.stack.approved_count >= item.stack.change_count && item.stack.change_count > 0
                              ? 'gh-pill-success'
                              : ''}"
                          >
                            approved {item.stack.approved_count}/{item.stack.change_count}
                          </span>
                          {#if item.stack.intent_title}
                            <span class="truncate">Intent: {item.stack.intent_title}</span>
                          {/if}
                        </div>
                      {/if}
                    </div>

                    <div class="shrink-0">
                      {#if item.kind === 'hitl1'}
                        <button
                          type="button"
                          onclick={() => jumpToIntent(item.repoSlug, item.intent.id)}
                          class="gh-btn"
                        >
                          <span>Review Plan</span>
                          <Icons name="arrow-right" size={12} />
                        </button>
                      {:else}
                        <button
                          type="button"
                          onclick={() => jumpToStack(item.repoSlug, item.stack.id)}
                          class="gh-btn-accent"
                        >
                          <span>Inspect Stack</span>
                          <Icons name="arrow-right" size={12} />
                        </button>
                      {/if}
                    </div>
                  </div>
                {/each}
              </div>
            {/if}
          </section>

          <!-- Right Column: Taint Radar + Recent Agent Runs -->
          <div class="space-y-4">
            <!-- Taint Radar Compact Card -->
            <section class="gh-card">
              <div class="gh-card-header">
                <div class="flex items-center gap-2">
                  <Icons
                    name={(summary?.tainted_tokens ?? 0) > 0 ? 'shield-alert' : 'shield-check'}
                    size={15}
                    class={(summary?.tainted_tokens ?? 0) > 0 ? 'text-gh-danger' : 'text-gh-success'}
                  />
                  <span>Taint Radar</span>
                  <span class="gh-counter">{activeTokens.length}</span>
                </div>
                <button
                  type="button"
                  onclick={() => switchTab('taint')}
                  class="text-xs font-medium text-gh-accent hover:underline"
                >
                  All sessions →
                </button>
              </div>

              {#if sortedTokens.length === 0}
                <div class="p-6 text-center text-xs text-gh-muted">
                  No active <code class="font-mono">vsc_</code> agent sessions.
                </div>
              {:else}
                <div>
                  {#each sortedTokens.slice(0, 5) as tok (tok.id)}
                    {@const tokPct = ratioPct(tok.used_tokens, tok.max_tokens)}
                    {@const costPct = ratioPct(tok.spent_cost_usd, tok.max_cost_usd)}
                    <div class="gh-card-row flex-col items-stretch gap-2" data-testid="mc-radar-token-row">
                      <div class="flex items-center justify-between gap-2">
                        <div class="flex min-w-0 items-center gap-1.5">
                          <code class="font-mono text-xs font-semibold text-gh-fg">{tok.token_hint}</code>
                          <span class="gh-label border uppercase {statusBadgeClasses(tok.taint_state)}">
                            {tok.taint_state}
                          </span>
                        </div>
                        <button
                          type="button"
                          onclick={() => jumpToRepo(tok.repo_slug)}
                          class="truncate font-mono text-[11px] text-gh-accent hover:underline"
                        >
                          {tok.repo_slug}
                        </button>
                      </div>

                      <div class="flex flex-wrap items-center justify-between gap-2 text-[11px] text-gh-muted">
                        <span>{tok.agent_name} · @{tok.operator_username}</span>
                        <span class="font-mono">
                          {formatTokens(tok.used_tokens)}{tok.max_tokens ? `/${formatTokens(tok.max_tokens)}` : ''} · {formatUSD(tok.spent_cost_usd)}
                        </span>
                      </div>

                      {#if tok.max_tokens || tok.max_cost_usd}
                        <div class="gh-progress" title="Budget utilization">
                          <div
                            class="gh-progress-bar {burnBarClass(Math.max(tokPct, costPct))}"
                            style="width: {Math.max(tokPct, costPct)}%"
                          ></div>
                        </div>
                      {/if}

                      {#if tok.taint_reason}
                        <div class="rounded border border-gh-attention-border bg-gh-attention-subtle px-2 py-1 font-mono text-[11px] text-gh-attention">
                          {tok.taint_reason}
                        </div>
                      {/if}

                      <div class="flex flex-wrap items-center gap-1.5">
                        {#if tok.taint_state !== 'clean'}
                          {#if untaintOpenId === tok.id}
                            <input
                              type="text"
                              bind:value={untaintReasons[tok.id]}
                              placeholder="Untaint justification…"
                              class="gh-input min-w-[140px] flex-1 py-0.5 text-[11px]"
                            />
                            <button
                              type="button"
                              disabled={busyTokenId === tok.id}
                              onclick={() => void handleUntaint(tok)}
                              class="gh-btn-primary py-0.5 text-[11px]"
                            >
                              Confirm
                            </button>
                            <button
                              type="button"
                              onclick={() => (untaintOpenId = null)}
                              class="gh-btn py-0.5 text-[11px]"
                            >
                              Cancel
                            </button>
                          {:else}
                            <button
                              type="button"
                              onclick={() => (untaintOpenId = tok.id)}
                              class="gh-btn py-0.5 text-[11px]"
                            >
                              Untaint
                            </button>
                          {/if}
                        {/if}
                        <button
                          type="button"
                          disabled={busyTokenId === tok.id}
                          onclick={() => void handleRevoke(tok)}
                          class="gh-btn-danger ml-auto py-0.5 text-[11px]"
                        >
                          Revoke
                        </button>
                      </div>
                    </div>
                  {/each}
                </div>
              {/if}
            </section>

            <!-- Recent Agent Runs Card -->
            <section class="gh-card">
              <div class="gh-card-header">
                <div class="flex items-center gap-2">
                  <Icons name="sparkles" size={15} class="text-gh-done" />
                  <span>Recent Agent Runs</span>
                  <span class="gh-counter">{recentRuns.length}</span>
                </div>
                <span class="font-mono text-[11px] text-gh-muted">OTel GenAI</span>
              </div>

              {#if recentRuns.length === 0}
                <div class="p-6 text-center text-xs text-gh-muted">No recent agent runs recorded.</div>
              {:else}
                <div>
                  {#each recentRuns.slice(0, 7) as run (run.id)}
                    {@const hitPct = cacheHitPct(run)}
                    <div class="gh-card-row flex-col items-stretch gap-1">
                      <div class="flex flex-wrap items-center justify-between gap-1.5">
                        <div class="flex min-w-0 items-center gap-1.5">
                          <span class="gh-label border uppercase {statusBadgeClasses(run.status)}">
                            {run.status}
                          </span>
                          <span class="truncate font-mono text-[11px] font-semibold text-gh-fg">
                            {run.gen_ai_request_model}
                          </span>
                        </div>
                        <button
                          type="button"
                          onclick={() => jumpToRuns(run.repo_slug)}
                          class="font-mono text-[11px] text-gh-accent hover:underline"
                        >
                          {run.repo_slug}
                        </button>
                      </div>
                      <div class="flex flex-wrap items-center justify-between gap-2 text-[11px] text-gh-muted">
                        <span>{run.agent_name}</span>
                        <span class="font-mono">
                          {formatTokens(run.input_tokens + run.output_tokens)} tok
                          {#if hitPct !== null}
                            <span class="text-gh-success">({hitPct}% cache)</span>
                          {/if}
                          · {formatUSD(run.cost_usd)} · {formatDurationMs(run.duration_ms)}
                        </span>
                      </div>
                    </div>
                  {/each}
                </div>
              {/if}
            </section>
          </div>
        </div>

      <!-- ==================== TAB 2: HITL QUEUE ==================== -->
      {:else if activeTab === 'queue'}
        <section class="space-y-3" data-testid="mc-queue-tab">
          <div class="gh-box flex flex-wrap items-center gap-2 p-3 text-xs">
            <div class="gh-subnav" role="group" aria-label="Queue filter">
              <button
                type="button"
                onclick={() => (queueFilter = 'all')}
                class="gh-subnav-item {queueFilter === 'all' ? 'active' : ''}"
              >
                All <span class="font-mono opacity-80">{combinedQueue.length}</span>
              </button>
              <button
                type="button"
                onclick={() => (queueFilter = 'hitl1')}
                class="gh-subnav-item {queueFilter === 'hitl1' ? 'active' : ''}"
              >
                HITL-1 Plan Gates <span class="font-mono opacity-80">{pendingIntents.length}</span>
              </button>
              <button
                type="button"
                onclick={() => (queueFilter = 'hitl2')}
                class="gh-subnav-item {queueFilter === 'hitl2' ? 'active' : ''}"
              >
                HITL-2 Stack Reviews <span class="font-mono opacity-80">{pendingStacks.length}</span>
              </button>
              <button
                type="button"
                onclick={() => (queueFilter = 'tainted')}
                class="gh-subnav-item {queueFilter === 'tainted' ? 'active' : ''}"
              >
                Tainted <span class="font-mono opacity-80">{combinedQueue.filter((i) => i.tainted).length}</span>
              </button>
              <button
                type="button"
                onclick={() => (queueFilter = 'conflicts')}
                class="gh-subnav-item {queueFilter === 'conflicts' ? 'active' : ''}"
              >
                Conflicts <span class="font-mono opacity-80">{combinedQueue.filter((i) => i.hasConflicts).length}</span>
              </button>
            </div>

            <div class="relative min-w-[200px] flex-1">
              <Icons name="search" size={13} class="pointer-events-none absolute left-2.5 top-2 text-gh-muted" />
              <input
                type="search"
                bind:value={queueQuery}
                placeholder="Filter by title, repo, or intent…"
                class="gh-input w-full pl-8"
                data-testid="mc-queue-search"
              />
            </div>

            <select bind:value={queueRepoFilter} aria-label="Filter by repository" class="gh-input">
              <option value="">All repositories</option>
              {#each queueRepos as slug (slug)}
                <option value={slug}>{slug}</option>
              {/each}
            </select>
          </div>

          <div class="gh-card">
            <div class="gh-card-header">
              <div class="flex items-center gap-2">
                <Icons name="inbox" size={15} class="text-gh-accent" />
                <span>Triage Queue</span>
                <span class="gh-counter">{filteredQueue.length}</span>
              </div>
              <span class="text-[11px] font-normal text-gh-muted">
                Sorted by risk (tainted / conflicted first), then most recent update
              </span>
            </div>

            {#if filteredQueue.length === 0}
              <div class="p-10 text-center text-xs text-gh-muted">
                No HITL items match the current filters.
              </div>
            {:else}
              <div>
                {#each filteredQueue as item (item.id)}
                  <div class="gh-card-row" data-testid="mc-queue-row">
                    <div class="min-w-0 flex-1 space-y-1.5">
                      <div class="flex flex-wrap items-center gap-1.5">
                        {#if item.kind === 'hitl1'}
                          <span class="gh-pill gh-pill-attention">HITL-1 Plan Gate</span>
                          <span class="gh-label border uppercase {statusBadgeClasses(item.intent.status)}">
                            {item.intent.status}
                          </span>
                        {:else}
                          <span class="gh-pill gh-pill-done">HITL-2 Stack Review</span>
                          <span class="gh-label border uppercase {statusBadgeClasses(item.stack.status)}">
                            {item.stack.status}
                          </span>
                        {/if}
                        <button
                          type="button"
                          onclick={() => jumpToRepo(item.repoSlug)}
                          class="rounded border border-gh-border bg-gh-subtle px-2 py-0.5 font-mono text-[11px] font-semibold text-gh-accent hover:underline"
                        >
                          {item.repoSlug}
                        </button>
                        {#if item.tainted}
                          <span class="gh-pill gh-pill-danger">
                            <Icons name="shield-alert" size={11} />
                            <span>TAINTED ORIGIN</span>
                          </span>
                        {/if}
                        {#if item.hasConflicts}
                          <span class="gh-pill gh-pill-danger">MERGE CONFLICTS</span>
                        {/if}
                        {#if item.kind === 'hitl1' && item.intent.linked_stacks_count >= 2}
                          <span class="gh-pill gh-pill-done">
                            <Icons name="compare" size={11} />
                            <span>Best-of-{item.intent.linked_stacks_count} Candidates</span>
                          </span>
                        {:else if item.kind === 'hitl2' && (item.stack.is_selected || item.stack.rank)}
                          <span class="gh-pill gh-pill-done">
                            <Icons name="award" size={11} />
                            <span>{item.stack.is_selected || item.stack.rank === 1 ? 'Winner #1' : `Rank #${item.stack.rank}`}</span>
                          </span>
                        {/if}
                      </div>

                      <div class="text-sm font-semibold text-gh-fg">
                        <span class="font-mono text-gh-muted">#{item.seq}</span> {item.title}
                      </div>

                      {#if item.kind === 'hitl1'}
                        <div class="flex flex-wrap items-center gap-3 text-xs text-gh-muted">
                          <span class="font-mono">Plan Version: v{item.intent.plan_version}</span>
                          <span>Origin: {item.intent.origin_kind}</span>
                          <span>Linked Stacks: {item.intent.linked_stacks_count}</span>
                          <span class="font-mono text-[11px]">Updated {formatUTC(item.updatedAt)}</span>
                        </div>
                      {:else}
                        <div class="flex flex-wrap items-center gap-2 text-xs text-gh-muted">
                          <span class="font-mono">target:{item.stack.target_branch}</span>
                          <span>·</span>
                          <span class="font-mono">{item.stack.change_count} changes</span>
                          <span
                            class="gh-pill {item.stack.verified_passed_count >= item.stack.change_count && item.stack.change_count > 0
                              ? 'gh-pill-success'
                              : ''}"
                          >
                            Verified {item.stack.verified_passed_count}/{item.stack.change_count}
                          </span>
                          <span
                            class="gh-pill {item.stack.approved_count >= item.stack.change_count && item.stack.change_count > 0
                              ? 'gh-pill-success'
                              : ''}"
                          >
                            Approved {item.stack.approved_count}/{item.stack.change_count}
                          </span>
                          {#if item.stack.intent_title}
                            <span class="text-gh-fg">Intent: <strong>{item.stack.intent_title}</strong></span>
                          {/if}
                          <span class="font-mono text-[11px]">Updated {formatUTC(item.updatedAt)}</span>
                        </div>
                      {/if}
                    </div>

                    <div class="flex shrink-0 items-center gap-2">
                      {#if item.kind === 'hitl1'}
                        <button
                          type="button"
                          onclick={() => jumpToIntent(item.repoSlug, item.intent.id)}
                          class="gh-btn-primary"
                        >
                          <Icons name="checklist" size={13} />
                          <span>Open Plan Gate</span>
                        </button>
                      {:else}
                        <button
                          type="button"
                          onclick={() => jumpToStack(item.repoSlug, item.stack.id)}
                          class="gh-btn-accent"
                        >
                          <Icons name="git-pull-request" size={13} />
                          <span>Review Stack</span>
                        </button>
                      {/if}
                    </div>
                  </div>
                {/each}
              </div>
            {/if}
          </div>
        </section>

      <!-- ==================== TAB 3: TAINT & TOKENS ==================== -->
      {:else if activeTab === 'taint'}
        <section class="space-y-4" data-testid="mc-taint-tab">
          {#if (summary?.tainted_tokens ?? 0) > 0}
            <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle p-3.5 text-xs text-gh-danger">
              <div class="flex items-start gap-2.5">
                <Icons name="shield-alert" size={16} class="mt-0.5 shrink-0" />
                <div>
                  <div class="font-semibold">
                    Lethal-Trifecta Sticky-Taint Active ({summary?.tainted_tokens} session{summary?.tainted_tokens === 1 ? '' : 's'})
                  </div>
                  <p class="mt-0.5 opacity-90">
                    Agents that read untrusted external context are automatically transitioned to <code class="font-mono">TAINTED</code> or <code class="font-mono">QUARANTINED</code>. Write and push operations stay blocked until an operator audits the session and clicks Untaint with justification, or revokes the token.
                  </p>
                </div>
              </div>
            </div>
          {/if}

          <div class="gh-box flex flex-wrap items-center gap-2 p-3 text-xs">
            <div class="gh-subnav" role="group" aria-label="Taint filter">
              <button
                type="button"
                onclick={() => (taintFilter = 'all')}
                class="gh-subnav-item {taintFilter === 'all' ? 'active' : ''}"
              >
                All Active <span class="font-mono opacity-80">{activeTokens.length}</span>
              </button>
              <button
                type="button"
                onclick={() => (taintFilter = 'tainted')}
                class="gh-subnav-item {taintFilter === 'tainted' ? 'active' : ''}"
              >
                Tainted / Quarantined
                <span class="font-mono opacity-80">
                  {activeTokens.filter((t) => t.taint_state !== 'clean').length}
                </span>
              </button>
              <button
                type="button"
                onclick={() => (taintFilter = 'clean')}
                class="gh-subnav-item {taintFilter === 'clean' ? 'active' : ''}"
              >
                Clean
                <span class="font-mono opacity-80">
                  {activeTokens.filter((t) => t.taint_state === 'clean').length}
                </span>
              </button>
            </div>

            <div class="relative min-w-[220px] flex-1">
              <Icons name="search" size={13} class="pointer-events-none absolute left-2.5 top-2 text-gh-muted" />
              <input
                type="search"
                bind:value={taintQuery}
                placeholder="Filter by token hint, repo, agent, operator, taint reason…"
                class="gh-input w-full pl-8"
              />
            </div>

            <button type="button" onclick={() => switchTab('connect')} class="gh-btn-primary">
              <Icons name="key" size={13} />
              <span>Mint New Token</span>
            </button>
          </div>

          {#if filteredTokens.length === 0}
            <div class="gh-empty text-xs text-gh-muted">
              No active <code class="font-mono">vsc_</code> capability tokens match your filter.
            </div>
          {:else}
            <div class="space-y-3">
              {#each filteredTokens as tok (tok.id)}
                {@const tokPct = ratioPct(tok.used_tokens, tok.max_tokens)}
                {@const costPct = ratioPct(tok.spent_cost_usd, tok.max_cost_usd)}
                <article
                  class="gh-card {tok.taint_state !== 'clean' ? 'mc-tainted-card' : ''}"
                  data-testid="mc-taint-card-{tok.id}"
                >
                  <div class="gh-card-header flex-wrap">
                    <div class="flex flex-wrap items-center gap-2">
                      <Icons
                        name={tok.taint_state === 'clean' ? 'key' : 'shield-alert'}
                        size={14}
                        class={tok.taint_state === 'clean' ? 'text-gh-muted' : 'text-gh-danger'}
                      />
                      <code class="font-mono text-xs font-semibold text-gh-fg">{tok.token_hint}</code>
                      <span
                        data-testid="mc-token-taint-badge"
                        class="gh-label border uppercase {statusBadgeClasses(tok.taint_state)}"
                      >
                        {tok.taint_state}
                      </span>
                      <button
                        type="button"
                        onclick={() => jumpToRepo(tok.repo_slug)}
                        class="rounded border border-gh-border bg-gh-canvas px-2 py-0.5 font-mono text-[11px] font-semibold text-gh-accent hover:underline"
                      >
                        {tok.repo_slug}
                      </button>
                      {#if tok.intent_id}
                        <button
                          type="button"
                          onclick={() => jumpToIntent(tok.repo_slug, tok.intent_id!)}
                          class="gh-pill gh-pill-accent font-mono"
                        >
                          intent:{shortID(tok.intent_id, 8)}
                        </button>
                      {/if}
                    </div>
                    <div class="flex flex-wrap items-center gap-3 font-mono text-[11px] font-normal text-gh-muted">
                      <span>agent:{tok.agent_name} ({tok.agent_slug})</span>
                      <span>operator:@{tok.operator_username}</span>
                    </div>
                  </div>

                  <div class="space-y-3 p-4 text-xs">
                    {#if tok.taint_reason}
                      <div class="rounded-md border border-gh-attention-border bg-gh-attention-subtle px-3 py-2 text-gh-attention">
                        <div class="flex flex-wrap items-center justify-between gap-2 font-semibold">
                          <span>Taint Trigger Reason</span>
                          {#if tok.tainted_at}
                            <span class="font-mono text-[11px] font-normal">tainted {formatUTC(tok.tainted_at)}</span>
                          {/if}
                        </div>
                        <p class="mt-1 font-mono text-[11px]">{tok.taint_reason}</p>
                      </div>
                    {/if}

                    <!-- Token Usage & USD Budget Burn Bars -->
                    <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
                      <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-3">
                        <div class="flex items-center justify-between gap-2 text-[11px]">
                          <span class="font-semibold text-gh-fg">Token Quota Usage</span>
                          <span class="font-mono text-gh-muted">
                            <strong class="text-gh-fg">{formatTokens(tok.used_tokens)}</strong>
                            {#if tok.max_tokens}
                              / {formatTokens(tok.max_tokens)} ({tokPct}%)
                            {:else}
                              / uncapped
                            {/if}
                          </span>
                        </div>
                        <div class="gh-progress mt-2">
                          <div
                            class="gh-progress-bar {burnBarClass(tokPct)}"
                            style="width: {tok.max_tokens ? tokPct : tok.used_tokens > 0 ? 12 : 0}%"
                          ></div>
                        </div>
                      </div>

                      <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-3">
                        <div class="flex items-center justify-between gap-2 text-[11px]">
                          <span class="font-semibold text-gh-fg">USD Budget Burn</span>
                          <span class="font-mono text-gh-muted">
                            <strong class="text-gh-fg">{formatUSD(tok.spent_cost_usd)}</strong>
                            {#if tok.max_cost_usd !== undefined && tok.max_cost_usd !== null}
                              / {formatUSD(tok.max_cost_usd)} ({costPct}%)
                            {:else}
                              / uncapped
                            {/if}
                          </span>
                        </div>
                        <div class="gh-progress mt-2">
                          <div
                            class="gh-progress-bar {burnBarClass(costPct)}"
                            style="width: {tok.max_cost_usd ? costPct : tok.spent_cost_usd > 0 ? 12 : 0}%"
                          ></div>
                        </div>
                      </div>
                    </div>

                    <!-- Scopes & Timestamps -->
                    <div class="flex flex-wrap items-center justify-between gap-2">
                      <div class="flex flex-wrap items-center gap-1.5">
                        <span class="text-[11px] font-semibold text-gh-muted">Scopes:</span>
                        {#each tok.scopes ?? [] as sc (sc)}
                          <span class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[10px] text-gh-fg">
                            {sc}
                          </span>
                        {/each}
                      </div>
                      <div class="flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
                        {#if tok.last_used_at}
                          <span>last used: {formatUTC(tok.last_used_at)}</span>
                        {/if}
                        <span>expires: {formatUTC(tok.expires_at)}</span>
                      </div>
                    </div>

                    <!-- Inline Untaint & Emergency Revoke -->
                    <div class="flex flex-wrap items-center gap-2 border-t border-gh-border-muted pt-3">
                      {#if tok.taint_state !== 'clean'}
                        <input
                          type="text"
                          bind:value={untaintReasons[tok.id]}
                          placeholder="Audit justification for untainting this session…"
                          class="gh-input min-w-[220px] flex-1"
                          data-testid="mc-untaint-reason-{tok.id}"
                        />
                        <button
                          type="button"
                          disabled={busyTokenId === tok.id}
                          onclick={() => void handleUntaint(tok)}
                          data-testid="mc-untaint-btn-{tok.id}"
                          class="gh-btn border-gh-attention-border bg-gh-attention-subtle text-gh-attention"
                        >
                          <Icons name="shield-check" size={13} />
                          <span>{busyTokenId === tok.id ? 'Processing…' : 'Untaint Session'}</span>
                        </button>
                      {:else}
                        <span class="inline-flex items-center gap-1.5 text-[11px] text-gh-success">
                          <Icons name="check-circle" size={13} />
                          <span>Clean taint boundary</span>
                        </span>
                      {/if}

                      <button
                        type="button"
                        disabled={busyTokenId === tok.id}
                        onclick={() => void handleRevoke(tok)}
                        data-testid="mc-revoke-btn-{tok.id}"
                        class="gh-btn-danger-solid ml-auto"
                      >
                        <Icons name="x-circle" size={13} />
                        <span>Emergency Revoke</span>
                      </button>
                    </div>
                  </div>
                </article>
              {/each}
            </div>
          {/if}
        </section>

      <!-- ==================== TAB 4: AGENT FLEET ==================== -->
      {:else if activeTab === 'fleet'}
        <section class="space-y-4" data-testid="mc-fleet-tab">
          <div class="gh-box flex flex-wrap items-center justify-between gap-2 p-3 text-xs">
            <div class="relative min-w-[220px] flex-1">
              <Icons name="search" size={13} class="pointer-events-none absolute left-2.5 top-2 text-gh-muted" />
              <input
                type="search"
                bind:value={fleetQuery}
                placeholder="Filter registered coding agents by name, slug, runtime, or model…"
                class="gh-input w-full pl-8"
              />
            </div>
            <button
              type="button"
              onclick={() => (registerModalOpen = !registerModalOpen)}
              class="gh-btn-primary"
              data-testid="mc-open-register-agent-btn"
            >
              <Icons name="plus" size={13} />
              <span>{registerModalOpen ? 'Close Registration Form' : 'Register Coding Agent'}</span>
            </button>
          </div>

          {#if registerModalOpen}
            <section class="gh-card" data-testid="mc-register-agent-form-card">
              <div class="gh-card-header">
                <div class="flex items-center gap-2">
                  <Icons name="bot" size={15} class="text-gh-accent" />
                  <span>Register New Coding Agent Identity</span>
                </div>
                <button
                  type="button"
                  onclick={() => (registerModalOpen = false)}
                  class="gh-btn-ghost"
                  aria-label="Close form"
                >
                  <Icons name="x" size={13} />
                </button>
              </div>
              <form onsubmit={handleRegisterAgent} class="space-y-3 p-4 text-xs" data-testid="mc-register-agent-form">
                <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
                  <div>
                    <label for="mc-ag-slug" class="block font-semibold text-gh-fg">Agent Slug</label>
                    <input
                      id="mc-ag-slug"
                      required
                      bind:value={newAgentSlug}
                      placeholder="claude-code-prod"
                      class="gh-input mt-1 w-full font-mono"
                      data-testid="mc-agent-slug-input"
                    />
                  </div>
                  <div>
                    <label for="mc-ag-name" class="block font-semibold text-gh-fg">Display Name</label>
                    <input
                      id="mc-ag-name"
                      required
                      bind:value={newAgentDisplayName}
                      placeholder="Claude Code Backend Worker"
                      class="gh-input mt-1 w-full"
                      data-testid="mc-agent-name-input"
                    />
                  </div>
                  <div>
                    <label for="mc-ag-kind" class="block font-semibold text-gh-fg">Agent Kind</label>
                    <select
                      id="mc-ag-kind"
                      bind:value={newAgentKind}
                      class="gh-input mt-1 w-full"
                      data-testid="mc-agent-kind-select"
                    >
                      <option value="local_cli">local_cli</option>
                      <option value="cloud_agent">cloud_agent</option>
                      <option value="ci_bot">ci_bot</option>
                      <option value="review_bot">review_bot</option>
                    </select>
                  </div>
                  <div>
                    <label for="mc-ag-runtime" class="block font-semibold text-gh-fg">Runtime Name / Family</label>
                    <input
                      id="mc-ag-runtime"
                      bind:value={newAgentRuntime}
                      placeholder="claude-code / cursor / codex / opencode"
                      class="gh-input mt-1 w-full font-mono"
                      data-testid="mc-agent-runtime-input"
                    />
                  </div>
                  <div class="sm:col-span-2">
                    <label for="mc-ag-model" class="block font-semibold text-gh-fg">
                      Default Model <span class="font-normal text-gh-muted">(optional)</span>
                    </label>
                    <input
                      id="mc-ag-model"
                      bind:value={newAgentModel}
                      placeholder="e.g. claude-sonnet-4-5, gpt-5.2-codex, gemini-2.5-pro"
                      class="gh-input mt-1 w-full font-mono"
                      data-testid="mc-agent-model-input"
                    />
                  </div>
                </div>
                <div class="flex items-center justify-end gap-2 border-t border-gh-border-muted pt-3">
                  <button type="button" onclick={() => (registerModalOpen = false)} class="gh-btn">
                    Cancel
                  </button>
                  <button
                    type="submit"
                    disabled={creatingAgent || !newAgentSlug.trim() || !newAgentDisplayName.trim()}
                    class="gh-btn-primary"
                    data-testid="mc-agent-register-submit"
                  >
                    <Icons name="plus" size={13} />
                    <span>{creatingAgent ? 'Registering…' : 'Register Coding Agent'}</span>
                  </button>
                </div>
              </form>
            </section>
          {/if}

          <section class="gh-card">
            <div class="gh-card-header">
              <div class="flex items-center gap-2">
                <Icons name="bot" size={15} class="text-gh-accent" />
                <span>Registered Coding Agent Fleet</span>
                <span class="gh-counter">{filteredFleet.length}</span>
              </div>
              <span class="text-[11px] font-normal text-gh-muted">
                {registeredAgents.filter((a) => a.is_active).length} active · {registeredAgents.filter((a) => !a.is_active).length} disabled
              </span>
            </div>

            {#if filteredFleet.length === 0}
              <div class="p-8 text-center text-xs text-gh-muted">
                No registered coding agents yet. Click <strong>Register Coding Agent</strong> to create an identity.
              </div>
            {:else}
              <div class="overflow-x-auto">
                <table class="gh-table" data-testid="mc-fleet-table">
                  <thead>
                    <tr>
                      <th>Agent Identity</th>
                      <th>Kind &amp; Runtime</th>
                      <th>Default Model</th>
                      <th>Recent Runs &amp; Spend</th>
                      <th>Status</th>
                      <th class="text-right">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {#each filteredFleet as ag (ag.id)}
                      {@const stats = agentStatsById[ag.id] ?? { runs: 0, tokens: 0, cost: 0, activeSessions: 0 }}
                      <tr data-testid="mc-fleet-row-{ag.slug}">
                        <td>
                          <div class="font-semibold text-gh-fg">{ag.display_name}</div>
                          <div class="font-mono text-[11px] text-gh-muted">{ag.slug}</div>
                        </td>
                        <td>
                          <div class="flex flex-wrap items-center gap-1.5">
                            <span class="gh-pill font-mono">{ag.agent_kind}</span>
                            <span class="gh-pill gh-pill-accent font-mono">{ag.runtime_family}</span>
                          </div>
                        </td>
                        <td class="font-mono text-[11px] text-gh-fg">
                          {ag.default_model || '—'}
                        </td>
                        <td class="font-mono text-[11px]">
                          <div class="text-gh-fg">
                            {stats.runs} run{stats.runs === 1 ? '' : 's'} · {formatUSD(stats.cost)}
                          </div>
                          <div class="text-gh-muted">
                            {formatTokens(stats.tokens)} tok · {stats.activeSessions} active <code class="font-mono">vsc_</code>
                          </div>
                        </td>
                        <td>
                          <span class="gh-label border uppercase {statusBadgeClasses(ag.is_active ? 'active' : 'disabled')}">
                            {ag.is_active ? 'Active' : 'Disabled'}
                          </span>
                        </td>
                        <td class="text-right">
                          <div class="inline-flex items-center justify-end gap-1.5">
                            <button
                              type="button"
                              onclick={() => {
                                connectAgentId = ag.id;
                                switchTab('connect');
                              }}
                              class="gh-btn py-0.5 text-[11px]"
                            >
                              Connect
                            </button>
                            <button
                              type="button"
                              disabled={togglingAgentId === ag.id}
                              onclick={() => void handleToggleAgent(ag)}
                              data-testid="mc-toggle-agent-{ag.slug}"
                              class="gh-btn py-0.5 text-[11px] {ag.is_active ? 'text-gh-danger' : 'text-gh-success'}"
                            >
                              {togglingAgentId === ag.id ? '…' : ag.is_active ? 'Disable' : 'Activate'}
                            </button>
                          </div>
                        </td>
                      </tr>
                    {/each}
                  </tbody>
                </table>
              </div>
            {/if}
          </section>
        </section>

      <!-- ==================== TAB 5: ONE-CLICK MCP & AGIT CONNECT KIT ==================== -->
      {:else if activeTab === 'connect'}
        <div class="mc-connect-grid" data-testid="mc-connect-tab">
          <!-- Left: Mint Scoped vsc_ Builder -->
          <section class="gh-card">
            <div class="gh-card-header">
              <div class="flex items-center gap-2">
                <Icons name="key" size={15} class="text-gh-accent" />
                <span>Mint Scoped <code class="font-mono">vsc_</code> Capability Token</span>
              </div>
              <span class="gh-pill gh-pill-success">Zero-Trust</span>
            </div>

            <form onsubmit={handleMintConnectToken} class="space-y-4 p-4 text-xs" data-testid="mc-connect-mint-form">
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label for="mc-conn-repo" class="block font-semibold text-gh-fg">Target Repository</label>
                  <select
                    id="mc-conn-repo"
                    bind:value={connectRepoSlug}
                    class="gh-input mt-1 w-full font-mono"
                    data-testid="mc-connect-repo-select"
                  >
                    {#if repos.length === 0}
                      <option value="">No repositories available</option>
                    {:else}
                      {#each repos as r (`${r.owner_slug}/${r.name}`)}
                        <option value={`${r.owner_slug}/${r.name}`}>
                          {r.owner_slug}/{r.name} ({r.default_branch})
                        </option>
                      {/each}
                    {/if}
                  </select>
                </div>

                <div>
                  <label for="mc-conn-agent" class="block font-semibold text-gh-fg">Agent Identity</label>
                  <select
                    id="mc-conn-agent"
                    bind:value={connectAgentId}
                    class="gh-input mt-1 w-full"
                    data-testid="mc-connect-agent-select"
                  >
                    {#if registeredAgents.length === 0}
                      <option value="">No agents registered yet</option>
                    {:else}
                      {#each registeredAgents as ag (ag.id)}
                        <option value={ag.id}>
                          {ag.display_name} ({ag.slug}){ag.is_active ? '' : ' [disabled]'}
                        </option>
                      {/each}
                    {/if}
                  </select>
                </div>
              </div>

              <!-- Presets -->
              <div>
                <div class="font-semibold text-gh-fg">Capability Preset</div>
                <div class="mt-1.5 grid grid-cols-2 gap-2">
                  <button
                    type="button"
                    onclick={() => applyPreset('readonly')}
                    class="mc-preset-btn {connectPreset === 'readonly' ? 'active' : ''}"
                  >
                    <div class="font-semibold text-gh-fg">Safe Read-Only Explorer</div>
                    <div class="text-[11px] text-gh-muted">Read repo + telemetry, 0 write paths</div>
                  </button>
                  <button
                    type="button"
                    onclick={() => applyPreset('standard')}
                    class="mc-preset-btn {connectPreset === 'standard' ? 'active' : ''}"
                  >
                    <div class="font-semibold text-gh-fg">Standard Coding Agent</div>
                    <div class="text-[11px] text-gh-muted">Plan, scoped edits, sandbox verify</div>
                  </button>
                  <button
                    type="button"
                    onclick={() => applyPreset('review_bot')}
                    class="mc-preset-btn {connectPreset === 'review_bot' ? 'active' : ''}"
                  >
                    <div class="font-semibold text-gh-fg">Review Bot</div>
                    <div class="text-[11px] text-gh-muted">Read repo + inline review feedback</div>
                  </button>
                  <button
                    type="button"
                    onclick={() => applyPreset('custom')}
                    class="mc-preset-btn {connectPreset === 'custom' ? 'active' : ''}"
                  >
                    <div class="font-semibold text-gh-fg">Custom Policy</div>
                    <div class="text-[11px] text-gh-muted">Pick individual scopes &amp; limits</div>
                  </button>
                </div>
              </div>

              <!-- Scopes -->
              <div>
                <div class="font-semibold text-gh-fg">Granted Scopes</div>
                <div class="mt-1.5 flex flex-wrap gap-1.5">
                  {#each ALL_SCOPES as scope (scope)}
                    <label
                      class="inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1 font-mono text-[11px] transition-colors {connectScopes.includes(scope)
                        ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                        : 'border-gh-border bg-gh-subtle text-gh-muted hover:text-gh-fg'}"
                    >
                      <input
                        type="checkbox"
                        checked={connectScopes.includes(scope)}
                        onchange={() => toggleConnectScope(scope)}
                        class="h-3 w-3 rounded accent-gh-accent-emphasis"
                      />
                      <span>{scope}</span>
                    </label>
                  {/each}
                </div>
              </div>

              <!-- Path Globs -->
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label for="mc-conn-write" class="block font-semibold text-gh-fg">write_path_globs</label>
                  <textarea
                    id="mc-conn-write"
                    rows="2"
                    bind:value={connectWriteGlobs}
                    placeholder="src/**&#10;tests/**"
                    class="gh-input mt-1 w-full font-mono"
                  ></textarea>
                </div>
                <div>
                  <label for="mc-conn-deny" class="block font-semibold text-gh-fg">deny_path_globs</label>
                  <textarea
                    id="mc-conn-deny"
                    rows="2"
                    bind:value={connectDenyGlobs}
                    placeholder=".env*&#10;secrets/**"
                    class="gh-input mt-1 w-full font-mono"
                  ></textarea>
                </div>
              </div>

              <!-- Budgets & TTL -->
              <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                <div>
                  <label for="mc-conn-tokens" class="block text-[11px] font-medium text-gh-muted">Max Tokens</label>
                  <input
                    id="mc-conn-tokens"
                    type="number"
                    min="1000"
                    bind:value={connectMaxTokens}
                    class="gh-input mt-1 w-full font-mono"
                  />
                </div>
                <div>
                  <label for="mc-conn-cost" class="block text-[11px] font-medium text-gh-muted">Max Cost USD</label>
                  <input
                    id="mc-conn-cost"
                    type="number"
                    step="0.01"
                    min="0"
                    bind:value={connectMaxCostUSD}
                    placeholder="5.00"
                    class="gh-input mt-1 w-full font-mono"
                  />
                </div>
                <div>
                  <label for="mc-conn-ttl" class="block text-[11px] font-medium text-gh-muted">TTL (sec)</label>
                  <input
                    id="mc-conn-ttl"
                    type="number"
                    min="60"
                    bind:value={connectTTLSeconds}
                    class="gh-input mt-1 w-full font-mono"
                  />
                </div>
                <div>
                  <label for="mc-conn-label" class="block text-[11px] font-medium text-gh-muted">Label</label>
                  <input
                    id="mc-conn-label"
                    type="text"
                    bind:value={connectLabel}
                    placeholder="dev-session"
                    class="gh-input mt-1 w-full"
                  />
                </div>
              </div>

              <div class="flex flex-wrap items-center justify-between gap-2 border-t border-gh-border-muted pt-3">
                <div class="flex items-center gap-1">
                  <span class="text-[11px] text-gh-muted">Quick TTL:</span>
                  {#each [{ l: '1h', s: 3600 }, { l: '4h', s: 14400 }, { l: '12h', s: 43200 }, { l: '24h', s: 86400 }] as opt (opt.l)}
                    <button
                      type="button"
                      onclick={() => (connectTTLSeconds = opt.s)}
                      class="gh-btn px-2 py-0.5 font-mono text-[10px] {connectTTLSeconds === opt.s ? 'border-gh-accent-border text-gh-accent' : ''}"
                    >
                      {opt.l}
                    </button>
                  {/each}
                </div>

                <button
                  type="submit"
                  disabled={mintingConnect || !connectRepoSlug || !connectAgentId}
                  class="gh-btn-primary"
                  data-testid="mc-connect-mint-submit"
                >
                  <Icons name="key" size={13} />
                  <span>{mintingConnect ? 'Minting…' : 'Mint vsc_ Capability Token'}</span>
                </button>
              </div>

              {#if mintedConnect}
                <div
                  class="rounded-md border border-gh-success-border bg-gh-success-subtle p-3 text-xs"
                  data-testid="mc-connect-minted-banner"
                >
                  <div class="flex flex-wrap items-center justify-between gap-2 font-semibold text-gh-success">
                    <span>Fresh vsc_ token minted &amp; injected into all snippets!</span>
                    <span class="font-mono text-[11px]">expires {formatUTC(mintedConnect.expires_at)}</span>
                  </div>
                  <div class="mt-2 flex items-center gap-2">
                    <code class="mc-code-inline flex-1 overflow-x-auto">{mintedConnect.plaintext_token}</code>
                    <button
                      type="button"
                      onclick={() => void copyText(mintedConnect!.plaintext_token, 'raw-token', 'vsc_ token')}
                      class="gh-btn-primary shrink-0"
                    >
                      <Icons name={copiedKey === 'raw-token' ? 'check' : 'copy'} size={13} />
                      <span>{copiedKey === 'raw-token' ? 'Copied' : 'Copy'}</span>
                    </button>
                  </div>
                </div>
              {/if}
            </form>
          </section>

          <!-- Right: 5 Copy-Ready Setup Snippets -->
          <section class="gh-card" data-testid="mc-connect-snippets">
            <div class="gh-card-header flex-wrap">
              <div class="flex items-center gap-2">
                <Icons name="terminal" size={15} class="text-gh-done" />
                <span>One-Click MCP &amp; AGit Connect Kit</span>
              </div>
              {#if mintedConnect}
                <span class="gh-pill gh-pill-success">
                  <Icons name="check" size={11} />
                  <span>Live Token Injected ({mintedConnect.token_hint})</span>
                </span>
              {:else}
                <span class="gh-pill">Preview · Mint token to populate</span>
              {/if}
            </div>

            <!-- 5 Snippet Tabs -->
            <div class="gh-tab-bar px-3" role="tablist" aria-label="Agent client setup snippets">
              <button
                type="button"
                role="tab"
                aria-selected={activeSnippetTab === 'claude'}
                onclick={() => (activeSnippetTab = 'claude')}
                class="gh-tab-item text-xs {activeSnippetTab === 'claude' ? 'active' : ''}"
                data-testid="mc-snippet-tab-claude"
              >
                Claude Code
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeSnippetTab === 'cursor'}
                onclick={() => (activeSnippetTab = 'cursor')}
                class="gh-tab-item text-xs {activeSnippetTab === 'cursor' ? 'active' : ''}"
                data-testid="mc-snippet-tab-cursor"
              >
                Cursor / VS Code
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeSnippetTab === 'codex'}
                onclick={() => (activeSnippetTab = 'codex')}
                class="gh-tab-item text-xs {activeSnippetTab === 'codex' ? 'active' : ''}"
                data-testid="mc-snippet-tab-codex"
              >
                Codex / MCP 2026-07-28
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeSnippetTab === 'stdio'}
                onclick={() => (activeSnippetTab = 'stdio')}
                class="gh-tab-item text-xs {activeSnippetTab === 'stdio' ? 'active' : ''}"
                data-testid="mc-snippet-tab-stdio"
              >
                Local Stdio
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={activeSnippetTab === 'agit'}
                onclick={() => (activeSnippetTab = 'agit')}
                class="gh-tab-item text-xs {activeSnippetTab === 'agit' ? 'active' : ''}"
                data-testid="mc-snippet-tab-agit"
              >
                AGit Push
              </button>
            </div>

            <div class="space-y-3 p-4 text-xs">
              <div class="flex flex-wrap items-start justify-between gap-2">
                <div>
                  <h3 class="font-semibold text-gh-fg">{activeSnippet.title}</h3>
                  <p class="mt-0.5 text-gh-muted">{activeSnippet.subtitle}</p>
                </div>
                <button
                  type="button"
                  onclick={() => void copyText(activeSnippet.code, `snippet-${activeSnippetTab}`, activeSnippet.title)}
                  class="gh-btn"
                  data-testid="mc-copy-snippet-btn"
                >
                  <Icons name={copiedKey === `snippet-${activeSnippetTab}` ? 'check' : 'copy'} size={13} />
                  <span>{copiedKey === `snippet-${activeSnippetTab}` ? 'Copied!' : 'Copy Snippet'}</span>
                </button>
              </div>

              {#if activeSnippet.note}
                <div class="rounded-md border border-gh-accent-border bg-gh-accent-subtle px-3 py-2 text-[11px] text-gh-accent">
                  <Icons name="info" size={12} class="mr-1 inline-block" />
                  {activeSnippet.note}
                </div>
              {/if}

              <pre class="mc-code-block" data-testid="mc-snippet-code"><code>{activeSnippet.code}</code></pre>

              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-3 text-[11px] text-gh-muted">
                <div class="font-semibold text-gh-fg">Live Connection Parameters</div>
                <div class="mt-1.5 grid grid-cols-1 gap-1 font-mono sm:grid-cols-2">
                  <div>MCP Endpoint: <span class="text-gh-fg">{originURL}/mcp</span></div>
                  <div>Protocol: <span class="text-gh-fg">2026-07-28 (Stateless)</span></div>
                  <div>Target Repo: <span class="text-gh-fg">{connectRepoSlug || '—'}</span></div>
                  <div>Auth Header: <span class="text-gh-fg">Authorization: Bearer vsc_…</span></div>
                </div>
              </div>
            </div>
          </section>
        </div>
      {/if}
    {/if}
  {/if}
</div>

<style>
  .mc-brand-badge {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 38px;
    height: 38px;
    flex-shrink: 0;
    border-radius: var(--gh-rounded-lg);
    border: 1px solid var(--accent-border);
    background-color: var(--accent-subtle);
    color: var(--accent-fg);
  }

  .mc-kpi-grid {
    display: grid;
    grid-template-columns: repeat(1, minmax(0, 1fr));
    gap: 12px;
  }

  @media (min-width: 640px) {
    .mc-kpi-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }

  @media (min-width: 1024px) {
    .mc-kpi-grid {
      grid-template-columns: repeat(5, minmax(0, 1fr));
    }
  }

  .mc-kpi-interactive {
    cursor: pointer;
    transition: border-color 100ms ease-out, background-color 100ms ease-out;
  }

  .mc-kpi-interactive:hover {
    border-color: var(--accent-emphasis);
    background-color: var(--canvas-subtle);
  }

  .mc-kpi-attention-accent {
    border-color: var(--attention-border);
  }

  .mc-kpi-danger {
    border-color: var(--danger-border);
    background-color: var(--danger-subtle);
  }

  .mc-kpi-danger:hover {
    border-color: var(--danger-emphasis);
    background-color: var(--danger-subtle);
  }

  .mc-kpi-spend-val {
    font-size: 20px;
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
  }

  .mc-overview-grid {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 20px;
    align-items: start;
  }

  @media (min-width: 1024px) {
    .mc-overview-grid {
      grid-template-columns: minmax(0, 1.45fr) minmax(0, 1fr);
    }
  }

  .mc-connect-grid {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 20px;
    align-items: start;
  }

  @media (min-width: 1024px) {
    .mc-connect-grid {
      grid-template-columns: minmax(0, 1fr) minmax(0, 1.15fr);
    }
  }

  .mc-tainted-card {
    border-color: var(--danger-border);
  }

  .mc-bar-accent {
    background-color: var(--accent-emphasis);
  }

  .mc-bar-attention {
    background-color: var(--attention-emphasis);
  }

  .mc-bar-danger {
    background-color: var(--danger-emphasis);
  }

  .mc-preset-btn {
    text-align: left;
    padding: 8px 10px;
    border-radius: var(--gh-rounded-md);
    border: 1px solid var(--border-default);
    background-color: var(--canvas-subtle);
    transition: border-color 100ms ease-out, background-color 100ms ease-out;
  }

  .mc-preset-btn:hover {
    border-color: var(--accent-border);
    background-color: var(--canvas-default);
  }

  .mc-preset-btn.active {
    border-color: var(--accent-emphasis);
    background-color: var(--accent-subtle);
  }

  .mc-code-block {
    margin: 0;
    padding: 12px 14px;
    border-radius: var(--gh-rounded-md);
    border: 1px solid var(--border-default);
    background-color: var(--canvas-inset);
    color: var(--fg-default);
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
    font-size: 11.5px;
    line-height: 1.6;
    overflow-x: auto;
    white-space: pre;
  }

  .mc-code-inline {
    padding: 5px 8px;
    border-radius: var(--gh-rounded-sm);
    border: 1px solid var(--border-default);
    background-color: var(--canvas-default);
    color: var(--fg-default);
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
    font-size: 11px;
  }
</style>
