<script lang="ts">
  import type { AuditEvent } from '../types';
  import { formatUTC, shortID, statusBadgeClasses } from '../format';

  interface Props {
    owner: string;
    repo: string;
    events: AuditEvent[];
    nextCursor: string | null;
    loadingMore: boolean;
    onLoadMore: () => Promise<void>;
    onRefresh: () => Promise<void>;
  }

  let { owner, repo, events, nextCursor, loadingMore, onLoadMore, onRefresh }: Props = $props();

  let severityFilter = $state('');
  let query = $state('');

  const filteredEvents = $derived(
    events.filter((ev) => {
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

<section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="audit-panel">
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div>
      <h2 class="text-sm font-semibold text-slate-900 dark:text-white">Immutable Audit Ledger</h2>
      <p class="text-xs text-slate-500 dark:text-slate-400">
        Append-only security, taint, HITL gate, and merge events for <code class="font-mono">{owner}/{repo}</code>
      </p>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <input
        type="search"
        bind:value={query}
        data-testid="audit-search-input"
        placeholder="Filter event_type, resource, metadata..."
        class="rounded-md border border-slate-300 bg-white px-2.5 py-1 text-xs dark:border-slate-700 dark:bg-slate-950"
      />
      <select
        bind:value={severityFilter}
        data-testid="audit-severity-filter"
        aria-label="Filter by audit severity"
        class="rounded-md border border-slate-300 bg-white px-2 py-1 text-xs dark:border-slate-700 dark:bg-slate-950"
      >
        <option value="">All severities</option>
        <option value="info">info</option>
        <option value="warning">warning</option>
        <option value="security_block">security_block</option>
        <option value="critical">critical</option>
      </select>
      <button
        type="button"
        onclick={onRefresh}
        class="rounded-md border border-slate-300 bg-white px-2.5 py-1 text-xs font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-200"
      >
        Reload
      </button>
    </div>
  </div>

  <div class="mt-3 overflow-x-auto" data-testid="audit-table">
    {#if filteredEvents.length === 0}
      <div class="rounded-md border border-dashed border-slate-300 p-6 text-center text-xs text-slate-500 dark:border-slate-700">
        No audit events recorded (or Maintainer Human PAT required).
      </div>
    {:else}
      <table class="w-full border-collapse text-left text-xs">
        <thead>
          <tr class="border-b border-slate-200 text-[11px] uppercase text-slate-500 dark:border-slate-800">
            <th class="py-2 pr-3">Timestamp</th>
            <th class="py-2 pr-3">Event Type</th>
            <th class="py-2 pr-3">Severity</th>
            <th class="py-2 pr-3">Outcome</th>
            <th class="py-2 pr-3">Resource</th>
            <th class="py-2 pr-3">Actors / Token</th>
            <th class="py-2">Metadata</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-slate-200/70 dark:divide-slate-800/70">
          {#each filteredEvents as ev (ev.id)}
            <tr class="align-top hover:bg-slate-50 dark:hover:bg-slate-800/40" data-testid="audit-row">
              <td class="whitespace-nowrap py-2 pr-3 font-mono text-[11px] text-slate-500">{formatUTC(ev.created_at)}</td>
              <td class="whitespace-nowrap py-2 pr-3 font-mono font-semibold text-slate-900 dark:text-slate-100">{ev.event_type}</td>
              <td class="whitespace-nowrap py-2 pr-3">
                <span class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(ev.severity)}">
                  {ev.severity}
                </span>
              </td>
              <td class="whitespace-nowrap py-2 pr-3">
                <span class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(ev.outcome)}">
                  {ev.outcome}
                </span>
              </td>
              <td class="whitespace-nowrap py-2 pr-3 font-mono text-[11px] text-slate-600 dark:text-slate-300">
                {ev.resource_type}{#if ev.resource_id}:{shortID(ev.resource_id, 10)}{/if}
              </td>
              <td class="whitespace-nowrap py-2 pr-3 font-mono text-[11px] text-slate-500">
                {#if ev.actor_user_id}u:{shortID(ev.actor_user_id)} {/if}
                {#if ev.actor_agent_id}a:{shortID(ev.actor_agent_id)} {/if}
                {#if ev.capability_token_id}tok:{shortID(ev.capability_token_id)}{/if}
              </td>
              <td class="max-w-md py-2 font-mono text-[11px] text-slate-600 dark:text-slate-400">
                <span class="break-all">{ev.metadata_json}</span>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    {/if}
  </div>

  {#if nextCursor}
    <div class="mt-3 flex justify-center">
      <button
        type="button"
        disabled={loadingMore}
        data-testid="audit-load-more"
        onclick={onLoadMore}
        class="rounded-md border border-slate-300 bg-white px-4 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-100 disabled:opacity-50 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-200"
      >
        {loadingMore ? 'Loading...' : 'Load Older Events'}
      </button>
    </div>
  {/if}
</section>
