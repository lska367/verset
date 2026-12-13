<script lang="ts">
  import type { AuditEvent } from '../types';
  import * as api from '../api';
  import { formatUTC, shortID, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';

  interface Props {
    owner: string;
    repo: string;
    isAdmin?: boolean;
    events: AuditEvent[];
    nextCursor: string | null;
    loadingMore: boolean;
    onLoadMore: () => Promise<void>;
    onRefresh: () => Promise<void>;
    onNotify?: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    isAdmin = false,
    events,
    nextCursor,
    loadingMore,
    onLoadMore,
    onRefresh,
    onNotify
  }: Props = $props();

  let severityFilter = $state('');
  let query = $state('');
  let sinceDate = $state('');
  let untilDate = $state('');
  let globalMode = $state(false);

  // Local server-filtered override when date range or global admin mode is active
  let customEvents = $state<AuditEvent[] | null>(null);
  let customNextCursor = $state<string | null>(null);
  let loadingCustom = $state(false);
  let exporting = $state(false);

  const usingCustomQuery = $derived(globalMode || Boolean(sinceDate) || Boolean(untilDate));

  const activeEvents = $derived(usingCustomQuery ? (customEvents ?? []) : events);
  const activeNextCursor = $derived(usingCustomQuery ? customNextCursor : nextCursor);

  function toISOStart(d: string): string | undefined {
    if (!d) return undefined;
    return d.includes('T') ? d : `${d}T00:00:00Z`;
  }

  function toISOEnd(d: string): string | undefined {
    if (!d) return undefined;
    return d.includes('T') ? d : `${d}T23:59:59Z`;
  }

  async function fetchCustomEvents(cursor: string | null = null) {
    loadingCustom = true;
    try {
      const opts = {
        cursor,
        since: toISOStart(sinceDate),
        until: toISOEnd(untilDate),
        severity: severityFilter || undefined,
        limit: 50
      };
      const res = globalMode
        ? await api.listGlobalAuditEvents(opts)
        : await api.listAuditEvents(owner, repo, opts);
      customEvents = cursor ? [...(customEvents ?? []), ...res.items] : res.items;
      customNextCursor = res.next_cursor;
    } catch (err) {
      onNotify?.('error', err instanceof Error ? err.message : 'Failed to load audit events');
    } finally {
      loadingCustom = false;
    }
  }

  $effect(() => {
    if (usingCustomQuery) {
      void fetchCustomEvents(null);
    } else {
      customEvents = null;
      customNextCursor = null;
    }
  });

  async function handleReload() {
    if (usingCustomQuery) {
      await fetchCustomEvents(null);
    } else {
      await onRefresh();
    }
  }

  async function handleLoadMoreClick() {
    if (usingCustomQuery) {
      if (customNextCursor) await fetchCustomEvents(customNextCursor);
    } else {
      await onLoadMore();
    }
  }

  async function handleExport(format: 'csv' | 'json') {
    exporting = true;
    try {
      const url = api.auditExportURL(owner, repo, {
        global: globalMode,
        format,
        since: toISOStart(sinceDate),
        until: toISOEnd(untilDate),
        severity: severityFilter || undefined
      });
      const prefix = globalMode ? 'global-audit-events' : `${repo}-audit-events`;
      await api.downloadAuthenticatedFile(url, `${prefix}.${format}`);
      onNotify?.('success', `Exported audit ledger (${format.toUpperCase()})`);
    } catch (err) {
      onNotify?.('error', err instanceof Error ? err.message : `Failed to export ${format.toUpperCase()}`);
    } finally {
      exporting = false;
    }
  }

  const filteredEvents = $derived(
    activeEvents.filter((ev) => {
      if (severityFilter && ev.severity !== severityFilter) return false;
      if (query.trim()) {
        const q = query.trim().toLowerCase();
        return (
          ev.event_type.toLowerCase().includes(q) ||
          ev.resource_type.toLowerCase().includes(q) ||
          (ev.resource_id ?? '').toLowerCase().includes(q) ||
          ev.metadata_json.toLowerCase().includes(q)
        );
      }
      return true;
    })
  );
</script>

<section class="space-y-4" data-testid="audit-panel">
  <!-- GitHub Organization Audit Log Header & Filter Bar -->
  <div class="flex flex-wrap items-end justify-between gap-3">
    <div>
      <h1 class="text-xl font-semibold tracking-tight text-gh-fg">Audit log</h1>
      <p class="mt-0.5 text-xs text-gh-muted">
        {#if globalMode}
          Global append-only security, taint, HITL gate, and merge ledger across all repositories (Admin)
        {:else}
          Append-only security, taint, HITL gate, and merge ledger for <code class="font-mono text-gh-fg">{owner}/{repo}</code>
        {/if}
      </p>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      {#if isAdmin}
        <label class="inline-flex cursor-pointer items-center gap-1.5 rounded-md border border-gh-border bg-gh-canvas px-2.5 py-1.5 text-xs font-medium text-gh-fg">
          <input
            type="checkbox"
            bind:checked={globalMode}
            data-testid="audit-global-toggle"
            class="h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
          />
          <span>Global Admin Ledger</span>
        </label>
      {/if}

      <button
        type="button"
        disabled={exporting}
        data-testid="audit-export-csv"
        onclick={() => handleExport('csv')}
        class="gh-btn"
      >
        <Icons name="download" size={13} class="text-gh-muted" />
        <span>Export CSV</span>
      </button>
      <button
        type="button"
        disabled={exporting}
        data-testid="audit-export-json"
        onclick={() => handleExport('json')}
        class="gh-btn"
      >
        <Icons name="download" size={13} class="text-gh-muted" />
        <span>Export JSON</span>
      </button>
      <button type="button" onclick={handleReload} class="gh-btn">
        <Icons name="sync" size={13} class="text-gh-muted" />
        <span>Reload</span>
      </button>
    </div>
  </div>

  <!-- Filter Toolbar -->
  <div class="gh-box flex flex-wrap items-center gap-2 p-3 text-xs">
    <div class="relative flex min-w-[220px] flex-1 items-center">
      <Icons name="search" size={14} class="pointer-events-none absolute left-2.5 text-gh-muted" />
      <input
        type="search"
        bind:value={query}
        data-testid="audit-search-input"
        placeholder="Filter event_type, resource, metadata…"
        class="gh-input w-full pl-8"
      />
    </div>
    <select
      bind:value={severityFilter}
      data-testid="audit-severity-filter"
      aria-label="Filter by audit severity"
      class="gh-input"
    >
      <option value="">All severities</option>
      <option value="info">info</option>
      <option value="warning">warning</option>
      <option value="security_block">security_block</option>
      <option value="critical">critical</option>
    </select>
    <div class="flex items-center gap-1.5">
      <label for="audit-since" class="text-[11px] font-medium text-gh-muted">Since</label>
      <input
        id="audit-since"
        type="date"
        bind:value={sinceDate}
        data-testid="audit-since-input"
        class="gh-input font-mono text-[11px]"
      />
    </div>
    <div class="flex items-center gap-1.5">
      <label for="audit-until" class="text-[11px] font-medium text-gh-muted">Until</label>
      <input
        id="audit-until"
        type="date"
        bind:value={untilDate}
        data-testid="audit-until-input"
        class="gh-input font-mono text-[11px]"
      />
    </div>
    {#if sinceDate || untilDate}
      <button
        type="button"
        onclick={() => {
          sinceDate = '';
          untilDate = '';
        }}
        class="gh-btn py-1 text-[11px]"
      >
        Clear Dates
      </button>
    {/if}
  </div>

  <!-- Primer Bordered Audit Ledger Box -->
  <div class="gh-box overflow-hidden" data-testid="audit-table">
    <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-2.5 text-xs">
      <div class="flex items-center gap-2 font-semibold text-gh-fg">
        <Icons name="history" size={14} class="text-gh-muted" />
        <span>Immutable Events</span>
        <span class="gh-counter">{filteredEvents.length}</span>
      </div>
      <span class="font-mono text-[11px] text-gh-muted">SQLite append-only trigger protected</span>
    </div>

    {#if loadingCustom && filteredEvents.length === 0}
      <div class="p-8 text-center text-xs text-gh-muted">Loading filtered audit events…</div>
    {:else if filteredEvents.length === 0}
      <div class="p-8 text-center text-xs text-gh-muted">
        No audit events recorded (or Maintainer/Admin session required).
      </div>
    {:else}
      <div class="overflow-x-auto">
        <table class="w-full border-collapse text-left text-xs">
          <thead>
            <tr class="border-b border-gh-border bg-gh-subtle/60 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
              <th class="px-4 py-2">Timestamp</th>
              <th class="px-3 py-2">Event Type</th>
              <th class="px-3 py-2">Severity</th>
              <th class="px-3 py-2">Outcome</th>
              <th class="px-3 py-2">Resource</th>
              <th class="px-3 py-2">Actors / Token</th>
              <th class="px-4 py-2">Metadata</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gh-border-muted">
            {#each filteredEvents as ev (ev.id)}
              <tr class="align-top transition-colors hover:bg-gh-subtle/60" data-testid="audit-row">
                <td class="whitespace-nowrap px-4 py-2.5 font-mono text-[11px] text-gh-muted">{formatUTC(ev.created_at)}</td>
                <td class="whitespace-nowrap px-3 py-2.5 font-mono font-semibold text-gh-fg">{ev.event_type}</td>
                <td class="whitespace-nowrap px-3 py-2.5">
                  <span class="gh-label border uppercase {statusBadgeClasses(ev.severity)}">
                    {ev.severity}
                  </span>
                </td>
                <td class="whitespace-nowrap px-3 py-2.5">
                  <span class="gh-label border uppercase {statusBadgeClasses(ev.outcome)}">
                    {ev.outcome}
                  </span>
                </td>
                <td class="whitespace-nowrap px-3 py-2.5 font-mono text-[11px] text-gh-fg">
                  {ev.resource_type}{#if ev.resource_id}:{shortID(ev.resource_id, 10)}{/if}
                </td>
                <td class="whitespace-nowrap px-3 py-2.5 font-mono text-[11px] text-gh-muted">
                  {#if ev.actor_user_id}u:{shortID(ev.actor_user_id)} {/if}
                  {#if ev.actor_agent_id}a:{shortID(ev.actor_agent_id)} {/if}
                  {#if ev.capability_token_id}tok:{shortID(ev.capability_token_id)}{/if}
                </td>
                <td class="max-w-md px-4 py-2.5 font-mono text-[11px] text-gh-muted">
                  <span class="break-all">{ev.metadata_json}</span>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </div>

  {#if activeNextCursor}
    <div class="flex justify-center">
      <button
        type="button"
        disabled={loadingMore || loadingCustom}
        data-testid="audit-load-more"
        onclick={handleLoadMoreClick}
        class="gh-btn px-4"
      >
        {loadingMore || loadingCustom ? 'Loading…' : 'Load Older Events'}
      </button>
    </div>
  {/if}
</section>
