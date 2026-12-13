<script lang="ts">
  import type { Release, TagInfo } from '../types';
  import * as api from '../api';
  import { formatBytes, formatUTC, shortID } from '../format';
  import { renderMarkdownSafe } from '../markdown';
  import Icons from './Icons.svelte';

  interface Props {
    owner: string;
    repo: string;
    defaultBranch: string;
    onReleasesChanged?: (count: number) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let { owner, repo, defaultBranch, onReleasesChanged, onNotify }: Props = $props();

  let releases = $state<Release[]>([]);
  let tags = $state<TagInfo[]>([]);
  let loading = $state(false);

  // Create release form
  let showCreateRelease = $state(false);
  let relTagName = $state('');
  let relTarget = $state('');
  let relName = $state('');
  let relBody = $state('');
  let relDraft = $state(false);
  let relPrerelease = $state(false);
  let creatingRelease = $state(false);

  // Create tag form
  let showCreateTag = $state(false);
  let tagName = $state('');
  let tagTarget = $state('');
  let tagMessage = $state('');
  let creatingTag = $state(false);

  // Per-release busy flags
  let lockingReleaseId = $state<string | null>(null);
  let confirmLockId = $state<string | null>(null);
  let uploadingReleaseId = $state<string | null>(null);
  let publishingReleaseId = $state<string | null>(null);

  $effect(() => {
    const o = owner;
    const r = repo;
    if (!o || !r) return;
    relTarget = defaultBranch || 'main';
    tagTarget = defaultBranch || 'main';
    void refreshAll(o, r);
  });

  async function refreshAll(o = owner, r = repo) {
    loading = true;
    try {
      const [relList, tagList] = await Promise.all([
        api.listReleases(o, r).catch(() => [] as Release[]),
        api.listTags(o, r).catch(() => [] as TagInfo[])
      ]);
      releases = relList;
      tags = tagList;
      onReleasesChanged?.(relList.length);
    } finally {
      loading = false;
    }
  }

  async function handleCreateRelease(e: SubmitEvent) {
    e.preventDefault();
    if (!relTagName.trim()) return;
    creatingRelease = true;
    try {
      const created = await api.createRelease(owner, repo, {
        tag_name: relTagName.trim(),
        target_commitish: relTarget.trim() || defaultBranch || 'main',
        name: relName.trim() || relTagName.trim(),
        body_markdown: relBody,
        is_draft: relDraft,
        is_prerelease: relPrerelease
      });
      relTagName = '';
      relName = '';
      relBody = '';
      relDraft = false;
      relPrerelease = false;
      showCreateRelease = false;
      await refreshAll();
      onNotify('success', `Created release ${created.name} (${created.tag_name})`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create release');
    } finally {
      creatingRelease = false;
    }
  }

  async function handlePublishDraft(rel: Release) {
    publishingReleaseId = rel.release_id;
    try {
      await api.updateRelease(owner, repo, rel.release_id, { is_draft: false });
      await refreshAll();
      onNotify('success', `Published release ${rel.name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to publish release');
    } finally {
      publishingReleaseId = null;
    }
  }

  async function handleLockRelease(rel: Release) {
    lockingReleaseId = rel.release_id;
    try {
      const res = await api.lockRelease(owner, repo, rel.release_id);
      confirmLockId = null;
      await refreshAll();
      onNotify(
        'success',
        `Locked release ${rel.tag_name} as immutable (DSSE sha256:${shortID(res.attestation_blob_sha256, 12)})`
      );
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to lock immutable release');
    } finally {
      lockingReleaseId = null;
    }
  }

  async function handleDeleteRelease(rel: Release) {
    try {
      await api.deleteRelease(owner, repo, rel.release_id);
      await refreshAll();
      onNotify('success', `Deleted release ${rel.name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete release');
    }
  }

  async function handleUploadAsset(rel: Release, e: Event) {
    const input = e.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) return;
    uploadingReleaseId = rel.release_id;
    try {
      const asset = await api.uploadReleaseAsset(owner, repo, rel.release_id, file);
      input.value = '';
      await refreshAll();
      onNotify('success', `Uploaded asset ${asset.name} (${formatBytes(asset.size_bytes)})`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to upload release asset');
    } finally {
      uploadingReleaseId = null;
    }
  }

  async function handleDownloadAsset(rel: Release, assetId: string, name: string) {
    try {
      await api.downloadAuthenticatedFile(
        api.releaseAssetDownloadURL(owner, repo, rel.release_id, assetId),
        name
      );
      await refreshAll();
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to download release asset');
    }
  }

  async function handleDeleteAsset(rel: Release, assetId: string, name: string) {
    try {
      await api.deleteReleaseAsset(owner, repo, rel.release_id, assetId);
      await refreshAll();
      onNotify('success', `Removed asset ${name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete release asset');
    }
  }

  async function handleCreateTag(e: SubmitEvent) {
    e.preventDefault();
    if (!tagName.trim()) return;
    creatingTag = true;
    try {
      const created = await api.createTag(owner, repo, {
        name: tagName.trim(),
        target_ref: tagTarget.trim() || defaultBranch || 'main',
        message: tagMessage.trim() || undefined
      });
      tagName = '';
      tagMessage = '';
      showCreateTag = false;
      await refreshAll();
      onNotify('success', `Created tag ${created.name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create tag');
    } finally {
      creatingTag = false;
    }
  }

  async function handleDeleteTag(name: string) {
    try {
      await api.deleteTag(owner, repo, name);
      await refreshAll();
      onNotify('success', `Deleted tag ${name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete tag');
    }
  }
</script>

<section class="grid grid-cols-1 gap-6 lg:grid-cols-12" data-testid="releases-panel">
  <!-- Main Column: Releases -->
  <div class="space-y-4 lg:col-span-8">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold tracking-tight text-gh-fg">Releases</h1>
        <p class="mt-0.5 text-xs text-gh-muted">
          Signed release artifacts &amp; Ed25519 DSSE immutable locks for <code class="font-mono text-gh-fg">{owner}/{repo}</code>
        </p>
      </div>
      <div class="flex items-center gap-2">
        <button type="button" onclick={() => refreshAll()} class="gh-btn">
          <Icons name="sync" size={13} class="text-gh-muted" />
          <span>Reload</span>
        </button>
        <button
          type="button"
          data-testid="toggle-create-release-btn"
          onclick={() => (showCreateRelease = !showCreateRelease)}
          class="gh-btn-primary"
        >
          <Icons name={showCreateRelease ? 'x' : 'plus'} size={13} />
          <span>{showCreateRelease ? 'Close' : 'Draft a new release'}</span>
        </button>
      </div>
    </div>

    {#if showCreateRelease}
      <form
        onsubmit={handleCreateRelease}
        data-testid="create-release-form"
        class="gh-box overflow-hidden"
      >
        <div class="gh-box-header px-4 py-2.5 text-xs font-semibold text-gh-fg">
          Create Release
        </div>
        <div class="space-y-3 p-4 text-xs">
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label for="rel-tag" class="block font-semibold text-gh-fg">Tag Name</label>
              <input
                id="rel-tag"
                required
                bind:value={relTagName}
                data-testid="release-tag-input"
                placeholder="v1.0.0"
                class="gh-input mt-1 w-full font-mono"
              />
            </div>
            <div>
              <label for="rel-target" class="block font-semibold text-gh-fg">Target Branch / Commit</label>
              <input
                id="rel-target"
                bind:value={relTarget}
                placeholder={defaultBranch || 'main'}
                class="gh-input mt-1 w-full font-mono"
              />
            </div>
          </div>
          <div>
            <label for="rel-name" class="block font-semibold text-gh-fg">Release Title</label>
            <input
              id="rel-name"
              bind:value={relName}
              data-testid="release-name-input"
              placeholder="Release v1.0.0"
              class="gh-input mt-1 w-full"
            />
          </div>
          <div>
            <label for="rel-body" class="block font-semibold text-gh-fg">Release Notes (Markdown)</label>
            <textarea
              id="rel-body"
              rows="4"
              bind:value={relBody}
              data-testid="release-body-input"
              placeholder="## Highlights&#10;- Added DSSE verified release locking"
              class="gh-input mt-1 w-full"
            ></textarea>
          </div>
          <div class="flex flex-wrap items-center gap-4">
            <label class="inline-flex items-center gap-1.5">
              <input type="checkbox" bind:checked={relDraft} class="h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
              <span>Save as Draft</span>
            </label>
            <label class="inline-flex items-center gap-1.5">
              <input type="checkbox" bind:checked={relPrerelease} class="h-3.5 w-3.5 rounded accent-gh-attention-emphasis" />
              <span>Pre-release</span>
            </label>
          </div>
          <div class="border-t border-gh-border-muted pt-3">
            <button type="submit" disabled={creatingRelease} data-testid="create-release-submit" class="gh-btn-primary">
              {creatingRelease ? 'Publishing…' : relDraft ? 'Save Draft Release' : 'Publish Release'}
            </button>
          </div>
        </div>
      </form>
    {/if}

    {#if loading && releases.length === 0}
      <div class="gh-box p-8 text-center text-xs text-gh-muted">Loading releases…</div>
    {:else if releases.length === 0}
      <div class="gh-box border-dashed p-10 text-center text-xs text-gh-muted">
        No releases created for <code class="font-mono">{owner}/{repo}</code> yet.
      </div>
    {:else}
      <div class="space-y-4">
        {#each releases as rel (rel.release_id)}
          <article class="gh-box overflow-hidden" data-testid="release-card-{rel.release_id}">
            <div class="gh-box-header flex flex-wrap items-start justify-between gap-2 px-4 py-3">
              <div class="space-y-1">
                <div class="flex flex-wrap items-center gap-2">
                  <Icons name="package" size={16} class={rel.is_immutable ? 'text-gh-done' : 'text-gh-success'} />
                  <h2 class="text-base font-semibold text-gh-fg">{rel.name}</h2>
                  <span class="rounded border border-gh-border bg-gh-canvas px-2 py-0.5 font-mono text-xs font-semibold text-gh-fg">
                    <Icons name="tag" size={11} class="mr-1 inline" />{rel.tag_name}
                  </span>
                  {#if rel.is_draft}
                    <span class="gh-label border border-gh-border bg-gh-subtle uppercase text-gh-muted">Draft</span>
                  {/if}
                  {#if rel.is_prerelease}
                    <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle uppercase text-gh-attention">
                      Pre-release
                    </span>
                  {/if}
                  {#if rel.is_immutable}
                    <span
                      data-testid="release-immutable-badge"
                      class="gh-label border border-gh-done-border bg-gh-done-subtle text-gh-done"
                    >
                      <Icons name="shield-check" size={11} />
                      Immutable (DSSE Verified)
                    </span>
                  {/if}
                </div>
                <div class="flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
                  <span>target:{rel.target_commitish}</span>
                  <span>{rel.published_at ? `published ${formatUTC(rel.published_at)}` : `created ${formatUTC(rel.created_at)}`}</span>
                  {#if rel.attestation_blob_sha256}
                    <span class="text-gh-done">dsse:{shortID(rel.attestation_blob_sha256, 12)}</span>
                  {/if}
                </div>
              </div>

              <div class="flex flex-wrap items-center gap-1.5">
                {#if rel.is_draft && !rel.is_immutable}
                  <button
                    type="button"
                    disabled={publishingReleaseId === rel.release_id}
                    onclick={() => handlePublishDraft(rel)}
                    class="gh-btn-primary py-1 text-[11px]"
                  >
                    Publish
                  </button>
                {/if}
                {#if !rel.is_immutable}
                  <button
                    type="button"
                    data-testid="lock-release-btn-{rel.release_id}"
                    onclick={() => (confirmLockId = confirmLockId === rel.release_id ? null : rel.release_id)}
                    class="gh-btn py-1 text-[11px]"
                  >
                    <Icons name="lock" size={12} class="text-gh-done" />
                    <span>Lock Immutable</span>
                  </button>
                  <button
                    type="button"
                    onclick={() => handleDeleteRelease(rel)}
                    class="gh-btn-danger py-1 text-[11px]"
                  >
                    <Icons name="trash" size={12} />
                    <span>Delete</span>
                  </button>
                {/if}
              </div>
            </div>

            {#if confirmLockId === rel.release_id && !rel.is_immutable}
              <div class="flex flex-wrap items-center justify-between gap-2 border-b border-gh-done-border bg-gh-done-subtle px-4 py-2.5 text-xs">
                <span class="font-medium text-gh-done">
                  Irreversible: signing and locking <strong>{rel.tag_name}</strong> creates an Ed25519 in-toto DSSE attestation and blocks future edits, asset changes, or tag deletion.
                </span>
                <div class="flex items-center gap-2">
                  <button type="button" onclick={() => (confirmLockId = null)} class="gh-btn py-1 text-[11px]">Cancel</button>
                  <button
                    type="button"
                    data-testid="confirm-lock-release-btn"
                    disabled={lockingReleaseId === rel.release_id}
                    onclick={() => handleLockRelease(rel)}
                    class="gh-btn-primary py-1 text-[11px]"
                  >
                    {lockingReleaseId === rel.release_id ? 'Signing…' : 'Confirm Sign & Lock'}
                  </button>
                </div>
              </div>
            {/if}

            <div class="space-y-4 p-4">
              {#if rel.body_markdown}
                <div class="gh-markdown">
                  {@html renderMarkdownSafe(rel.body_markdown)}
                </div>
              {:else}
                <p class="text-xs text-gh-muted">No release notes provided.</p>
              {/if}

              <!-- Release Assets -->
              <div class="overflow-hidden rounded-md border border-gh-border">
                <div class="flex flex-wrap items-center justify-between gap-2 border-b border-gh-border bg-gh-subtle px-3 py-2 text-xs">
                  <div class="flex items-center gap-2 font-semibold text-gh-fg">
                    <span>Assets</span>
                    <span class="gh-counter">{rel.assets?.length ?? 0}</span>
                  </div>
                  {#if !rel.is_immutable}
                    <label class="gh-btn cursor-pointer py-0.5 text-[11px]">
                      <Icons name="upload" size={12} />
                      <span>{uploadingReleaseId === rel.release_id ? 'Uploading…' : 'Upload Asset'}</span>
                      <input
                        type="file"
                        class="hidden"
                        disabled={uploadingReleaseId === rel.release_id}
                        onchange={(e) => handleUploadAsset(rel, e)}
                      />
                    </label>
                  {/if}
                </div>

                {#if (rel.assets?.length ?? 0) === 0}
                  <div class="px-3 py-2.5 text-xs text-gh-muted">No binary assets attached.</div>
                {:else}
                  <div class="divide-y divide-gh-border-muted">
                    {#each rel.assets ?? [] as asset (asset.asset_id)}
                      <div class="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs hover:bg-gh-subtle/50">
                        <div class="flex min-w-0 items-center gap-2">
                          <Icons name="file" size={14} class="text-gh-muted" />
                          <button
                            type="button"
                            onclick={() => handleDownloadAsset(rel, asset.asset_id, asset.name)}
                            class="truncate font-mono font-semibold text-gh-accent hover:underline"
                          >
                            {asset.name}
                          </button>
                          <span class="hidden font-mono text-[10px] text-gh-muted sm:inline">
                            sha256:{shortID(asset.blob_sha256, 10)}
                          </span>
                        </div>
                        <div class="flex items-center gap-3 font-mono text-[11px] text-gh-muted">
                          <span>{formatBytes(asset.size_bytes)}</span>
                          <span>{asset.download_count} dl{asset.download_count === 1 ? '' : 's'}</span>
                          <button
                            type="button"
                            onclick={() => handleDownloadAsset(rel, asset.asset_id, asset.name)}
                            class="gh-btn px-2 py-0.5 text-[11px]"
                          >
                            <Icons name="download" size={11} />
                          </button>
                          {#if !rel.is_immutable}
                            <button
                              type="button"
                              onclick={() => handleDeleteAsset(rel, asset.asset_id, asset.name)}
                              class="gh-btn-danger px-2 py-0.5 text-[11px]"
                            >
                              <Icons name="trash" size={11} />
                            </button>
                          {/if}
                        </div>
                      </div>
                    {/each}
                  </div>
                {/if}
              </div>
            </div>
          </article>
        {/each}
      </div>
    {/if}
  </div>

  <!-- Right Column: Git Tags Management -->
  <aside class="space-y-4 lg:col-span-4">
    <section class="gh-box overflow-hidden" data-testid="tags-panel">
      <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-2.5 text-xs">
        <div class="flex items-center gap-2 font-semibold text-gh-fg">
          <Icons name="tag" size={14} class="text-gh-muted" />
          <span>Git Tags</span>
          <span class="gh-counter">{tags.length}</span>
        </div>
        <button
          type="button"
          data-testid="toggle-create-tag-btn"
          onclick={() => (showCreateTag = !showCreateTag)}
          class="gh-btn py-0.5 text-[11px]"
        >
          <Icons name={showCreateTag ? 'x' : 'plus'} size={12} />
          <span>{showCreateTag ? 'Close' : 'New Tag'}</span>
        </button>
      </div>

      {#if showCreateTag}
        <form onsubmit={handleCreateTag} class="space-y-2.5 border-b border-gh-border bg-gh-subtle p-3 text-xs" data-testid="create-tag-form">
          <input required bind:value={tagName} placeholder="v1.0.0" class="gh-input w-full font-mono" />
          <input bind:value={tagTarget} placeholder={defaultBranch || 'main'} class="gh-input w-full font-mono" />
          <input bind:value={tagMessage} placeholder="Optional annotated tag message…" class="gh-input w-full" />
          <button type="submit" disabled={creatingTag} class="gh-btn-primary w-full">
            {creatingTag ? 'Creating Tag…' : 'Create Tag'}
          </button>
        </form>
      {/if}

      {#if tags.length === 0}
        <div class="p-6 text-center text-xs text-gh-muted">No Git tags found.</div>
      {:else}
        <div class="divide-y divide-gh-border-muted">
          {#each tags as tg (tg.name)}
            <div class="px-4 py-2.5 text-xs hover:bg-gh-subtle/50">
              <div class="flex items-center justify-between gap-2">
                <div class="flex min-w-0 items-center gap-1.5">
                  <Icons name="tag" size={13} class="text-gh-accent" />
                  <span class="truncate font-mono font-semibold text-gh-fg">{tg.name}</span>
                  {#if tg.is_annotated}
                    <span class="rounded border border-gh-border bg-gh-subtle px-1 py-0 text-[10px] text-gh-muted">annotated</span>
                  {/if}
                </div>
                <button
                  type="button"
                  onclick={() => handleDeleteTag(tg.name)}
                  title="Delete tag (blocked if locked by immutable release)"
                  class="gh-btn-danger px-1.5 py-0.5 text-[10px]"
                >
                  <Icons name="trash" size={11} />
                </button>
              </div>
              <div class="mt-1 flex flex-wrap items-center gap-2 font-mono text-[11px] text-gh-muted">
                <span>commit:{shortID(tg.commit_sha, 10)}</span>
                {#if tg.tagged_at}<span>{formatUTC(tg.tagged_at)}</span>{/if}
              </div>
              {#if tg.message}
                <p class="mt-1 text-[11px] text-gh-muted">{tg.message}</p>
              {/if}
            </div>
          {/each}
        </div>
      {/if}
    </section>
  </aside>
</section>
