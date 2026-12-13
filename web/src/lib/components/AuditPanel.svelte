<script lang="ts">
  import type { AuditEvent } from '../types';
  import { formatUTC, shortID, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';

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

<section class="space-y-4" data-testid="audit-panel">
  <!-- GitHub Organization Audit Log Header & Filter Bar -->
  <div class="flex flex-wrap items-end justify-between gap-3">
    <div>
      <h1 class="text-xl font-semibold tracking-tight text-gh-fg">Audit log</h1>
      <p class="mt-0.5 text-xs text-gh-muted">
        Append-only security, taint, HITL gate, and merge ledger for <code class="font-mono text-gh-fg">{owner}/{repo}</code>
      </p>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <div class="relative flex items-center">
        <Icons name="search" size={14} class="pointer-events-none absolute left-2.5 text-gh-muted" />
        <input
          type="search"
          bind:value={query}
          data-testid="audit-search-input"
          placeholder="Filter event_type, resource, metadata…"
          class="gh-input min-w-[250px] pl-8"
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
      <button type="button" onclick={onRefresh} class="gh-btn">
        <Icons name="sync" size={13} class="text-gh-muted" />
        <span>Reload</span>
      </button>
    </div>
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

    {#if filteredEvents.length === 0}
      <div class="p-8 text-center text-xs text-gh-muted">
        No audit events recorded (or Maintainer Human PAT required).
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

  {#if nextCursor}
    <div class="flex justify-center">
      <button
        type="button"
        disabled={loadingMore}
        data-testid="audit-load-more"
        onclick={onLoadMore}
        class="gh-btn px-4"
      >
        {loadingMore ? 'Loading…' : 'Load Older Events'}
      </button>
    </div>
  {/if}
</section>
