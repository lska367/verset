<script lang="ts">
  export type IconName =
    | 'verset'
    | 'repo'
    | 'lock'
    | 'globe'
    | 'git-pull-request'
    | 'git-merge'
    | 'git-commit'
    | 'git-branch'
    | 'git-compare'
    | 'checklist'
    | 'shield-check'
    | 'shield-alert'
    | 'key'
    | 'terminal'
    | 'comment'
    | 'check-circle'
    | 'x-circle'
    | 'alert'
    | 'clock'
    | 'file-diff'
    | 'sun'
    | 'moon'
    | 'sync'
    | 'plus'
    | 'copy'
    | 'search'
    | 'sparkle'
    | 'chevron-down'
    | 'chevron-right'
    | 'sliders'
    | 'history'
    | 'book'
    | 'x'
    | 'bell'
    | 'code'
    | 'folder'
    | 'file'
    | 'tag'
    | 'package'
    | 'users'
    | 'building'
    | 'webhook'
    | 'trash'
    | 'archive'
    | 'download'
    | 'upload'
    | 'log-out'
    | 'log-in'
    | 'split'
    | 'brain'
    | 'award'
    | 'reply'
    | 'check'
    | 'edit'
    | 'eye'
    | 'external-link'
    | 'menu'
    | 'home'
    | 'org'
    | 'people'
    | 'team'
    | 'bot'
    | 'activity'
    | 'compare'
    | 'play'
    | 'shield'
    | 'external'
    | 'command'
    | 'inbox'
    | 'bookmark'
    | 'sparkles'
    | 'user'
    | 'arrow-right'
    | 'filter'
    | 'cpu'
    | 'dollar'
    | 'layers'
    | 'zap'
    | 'info';

  interface Props {
    name: IconName;
    size?: number;
    class?: string;
  }

  let { name, size = 16, class: className = '' }: Props = $props();
</script>

<svg
  xmlns="http://www.w3.org/2000/svg"
  width={size}
  height={size}
  viewBox="0 0 16 16"
  fill="none"
  stroke="currentColor"
  stroke-width="1.45"
  stroke-linecap="round"
  stroke-linejoin="round"
  aria-hidden="true"
  class="shrink-0 {className}"
>
  {#if name === 'verset'}
    <path d="M5.2 4.2L8 8.8L10.8 4.2" stroke="var(--fg-muted)" stroke-width="1.25" opacity="0.85" />
    <path d="M2.8 4.2L8 12.8" stroke="var(--accent-fg)" stroke-width="1.75" />
    <path d="M13.2 4.2L8 12.8" stroke="var(--done-fg)" stroke-width="1.75" />
    <circle cx="2.8" cy="4.2" r="1.4" fill="var(--canvas-default)" stroke="var(--accent-fg)" stroke-width="1.2" />
    <circle cx="13.2" cy="4.2" r="1.4" fill="var(--canvas-default)" stroke="var(--done-fg)" stroke-width="1.2" />
    <circle cx="8" cy="12.8" r="1.6" fill="var(--canvas-default)" stroke="var(--success-fg)" stroke-width="1.3" />
  {:else if name === 'repo'}
    <path d="M3 2.5A1.5 1.5 0 0 1 4.5 1h8A1.5 1.5 0 0 1 14 2.5v10a1.5 1.5 0 0 1-1.5 1.5H4.5A1.5 1.5 0 0 1 3 12.5v-10Z" />
    <path d="M3 11.5h11" />
    <path d="M6 4.5h5" />
    <path d="M6 7.5h3.5" />
  {:else if name === 'lock'}
    <rect x="3.5" y="7" width="9" height="6.5" rx="1.5" />
    <path d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2" />
  {:else if name === 'globe'}
    <circle cx="8" cy="8" r="6" />
    <path d="M2.2 8h11.6" />
    <path d="M8 2a9.2 9.2 0 0 1 2.4 6A9.2 9.2 0 0 1 8 14a9.2 9.2 0 0 1-2.4-6A9.2 9.2 0 0 1 8 2Z" />
  {:else if name === 'git-pull-request'}
    <circle cx="4.5" cy="3.5" r="1.75" />
    <circle cx="4.5" cy="12.5" r="1.75" />
    <circle cx="11.5" cy="12.5" r="1.75" />
    <path d="M4.5 5.25v5.5" />
    <path d="M8.5 3.5h1.25A1.75 1.75 0 0 1 11.5 5.25v5.5" />
    <path d="M9.75 2L8 3.5L9.75 5" />
  {:else if name === 'git-merge'}
    <circle cx="4.5" cy="3.5" r="1.75" />
    <circle cx="4.5" cy="12.5" r="1.75" />
    <circle cx="11.5" cy="9.5" r="1.75" />
    <path d="M4.5 5.25v5.5" />
    <path d="M4.5 5.25c0 2.6 2 4.25 5.25 4.25" />
  {:else if name === 'git-commit'}
    <circle cx="8" cy="8" r="2.5" />
    <path d="M1.5 8h4" />
    <path d="M10.5 8h4" />
  {:else if name === 'git-branch'}
    <circle cx="4.5" cy="3.5" r="1.75" />
    <circle cx="4.5" cy="12.5" r="1.75" />
    <circle cx="11.5" cy="5.5" r="1.75" />
    <path d="M4.5 5.25v5.5" />
    <path d="M11.5 7.25c0 2.2-1.8 3.5-7 3.5" />
  {:else if name === 'git-compare'}
    <circle cx="4" cy="4" r="1.6" />
    <circle cx="12" cy="12" r="1.6" />
    <path d="M4 5.75v4.5A1.75 1.75 0 0 0 5.75 12H8" />
    <path d="M6.75 10.5L8.25 12l-1.5 1.5" />
    <path d="M12 10.25v-4.5A1.75 1.75 0 0 0 10.25 4H8" />
    <path d="M9.25 2.5L7.75 4l1.5 1.5" />
  {:else if name === 'checklist'}
    <path d="M2.5 4.25L4 5.75L6.5 3.25" />
    <path d="M8.5 4.5h5" />
    <path d="M2.5 8.25L4 9.75L6.5 7.25" />
    <path d="M8.5 8.5h5" />
    <path d="M2.5 12.25L4 13.75L6.5 11.25" />
    <path d="M8.5 12.5h5" />
  {:else if name === 'shield-check'}
    <path d="M8 1.75L2.75 3.75v4c0 3.2 2.2 5.45 5.25 6.5 3.05-1.05 5.25-3.3 5.25-6.5v-4L8 1.75Z" />
    <path d="M5.75 8L7.25 9.5L10.5 6.25" />
  {:else if name === 'shield-alert'}
    <path d="M8 1.75L2.75 3.75v4c0 3.2 2.2 5.45 5.25 6.5 3.05-1.05 5.25-3.3 5.25-6.5v-4L8 1.75Z" />
    <path d="M8 5.25v3" />
    <path d="M8 10.75h.01" />
  {:else if name === 'key'}
    <circle cx="5.25" cy="7.5" r="2.75" />
    <path d="M7.5 9.5L13.5 13.5" />
    <path d="M11 11.75L12.5 10.25" />
    <path d="M12.5 12.75L14 11.25" />
  {:else if name === 'terminal'}
    <rect x="1.75" y="2.5" width="12.5" height="11" rx="1.75" />
    <path d="M4.5 6.25L6.75 8L4.5 9.75" />
    <path d="M8.25 10h3.25" />
  {:else if name === 'comment'}
    <path d="M2.5 3.5A1.5 1.5 0 0 1 4 2h8a1.5 1.5 0 0 1 1.5 1.5v6.5a1.5 1.5 0 0 1-1.5 1.5H6.5L3.25 14v-2.5H4A1.5 1.5 0 0 1 2.5 10V3.5Z" />
  {:else if name === 'check-circle'}
    <circle cx="8" cy="8" r="6" />
    <path d="M5.5 8.1L7.2 9.8L10.7 6.3" />
  {:else if name === 'x-circle'}
    <circle cx="8" cy="8" r="6" />
    <path d="M5.75 5.75L10.25 10.25" />
    <path d="M10.25 5.75L5.75 10.25" />
  {:else if name === 'alert'}
    <path d="M7.15 2.55a1 1 0 0 1 1.7 0l5.2 9.25A1 1 0 0 1 13.2 13.25H2.8a1 1 0 0 1-.85-1.45l5.2-9.25Z" />
    <path d="M8 6v3" />
    <path d="M8 11.25h.01" />
  {:else if name === 'clock'}
    <circle cx="8" cy="8" r="6" />
    <path d="M8 4.75V8l2.25 1.5" />
  {:else if name === 'file-diff'}
    <path d="M4 1.75h5.25L13 5.5v8.75A1 1 0 0 1 12 15.25H4a1 1 0 0 1-1-1V2.75a1 1 0 0 1 1-1Z" />
    <path d="M9 1.75V5.5h4" />
    <path d="M8 7.5v3" />
    <path d="M6.5 9h3" />
    <path d="M6.5 12.25h3" />
  {:else if name === 'sun'}
    <circle cx="8" cy="8" r="3" />
    <path d="M8 1.5v1.5M8 13v1.5M1.5 8H3M13 8h1.5M3.4 3.4l1.1 1.1M11.5 11.5l1.1 1.1M12.6 3.4l-1.1 1.1M4.5 11.5l-1.1 1.1" />
  {:else if name === 'moon'}
    <path d="M13 9.7A5.5 5.5 0 0 1 6.3 3a5.75 5.75 0 1 0 6.7 6.7Z" />
  {:else if name === 'sync'}
    <path d="M13.25 6.25A5.5 5.5 0 0 0 3.7 4.4L2.5 5.5" />
    <path d="M2.5 2.75V5.5h2.75" />
    <path d="M2.75 9.75a5.5 5.5 0 0 0 9.55 1.85l1.2-1.1" />
    <path d="M13.5 13.25V10.5h-2.75" />
  {:else if name === 'plus'}
    <path d="M8 3v10M3 8h10" />
  {:else if name === 'copy'}
    <rect x="5.5" y="5.5" width="8" height="8" rx="1.25" />
    <path d="M3.5 10.5H3A1.25 1.25 0 0 1 1.75 9.25V3A1.25 1.25 0 0 1 3 1.75h6.25A1.25 1.25 0 0 1 10.5 3v.5" />
  {:else if name === 'search'}
    <circle cx="7" cy="7" r="4.5" />
    <path d="M10.5 10.5L14 14" />
  {:else if name === 'sparkle'}
    <path d="M8 2L9.4 6.6L14 8L9.4 9.4L8 14L6.6 9.4L2 8L6.6 6.6L8 2Z" />
  {:else if name === 'chevron-down'}
    <path d="M4 6l4 4 4-4" />
  {:else if name === 'chevron-right'}
    <path d="M6 4l4 4-4 4" />
  {:else if name === 'sliders'}
    <path d="M2.5 4h11M2.5 8h11M2.5 12h11" />
    <circle cx="5.5" cy="4" r="1.35" fill="currentColor" />
    <circle cx="10.5" cy="8" r="1.35" fill="currentColor" />
    <circle cx="6.5" cy="12" r="1.35" fill="currentColor" />
  {:else if name === 'history'}
    <path d="M2.5 8A5.5 5.5 0 1 0 4.2 4L2.5 5.5" />
    <path d="M2.5 2.75V5.5h2.75" />
    <path d="M8 5v3.25l2.25 1.25" />
  {:else if name === 'book'}
    <path d="M2.25 3.25A1.5 1.5 0 0 1 3.75 1.75h3.5A1.75 1.75 0 0 1 9 3.5v10.25A1.25 1.25 0 0 0 7.75 12.5h-4a1.5 1.5 0 0 1-1.5-1.5V3.25Z" />
    <path d="M13.75 3.25a1.5 1.5 0 0 0-1.5-1.5h-3.5A1.75 1.75 0 0 0 7 3.5v10.25A1.25 1.25 0 0 1 8.25 12.5h4a1.5 1.5 0 0 0 1.5-1.5V3.25Z" />
  {:else if name === 'x'}
    <path d="M4 4l8 8M12 4l-8 8" />
  {:else if name === 'bell'}
    <path d="M8 2a3.75 3.75 0 0 0-3.75 3.75v2.4L3 10.5h10l-1.25-2.35v-2.4A3.75 3.75 0 0 0 8 2Z" />
    <path d="M6.5 12.5a1.5 1.5 0 0 0 3 0" />
  {:else if name === 'code'}
    <path d="M5.25 4.25L1.75 8l3.5 3.75" />
    <path d="M10.75 4.25L14.25 8l-3.5 3.75" />
    <path d="M9.25 2.75l-2.5 10.5" />
  {:else if name === 'folder'}
    <path d="M2 4a1.25 1.25 0 0 1 1.25-1.25h3l1.5 1.5h5A1.25 1.25 0 0 1 14 5.5v6.75a1.25 1.25 0 0 1-1.25 1.25h-9.5A1.25 1.25 0 0 1 2 12.25V4Z" />
  {:else if name === 'file'}
    <path d="M4 1.75h5.25L13 5.5v8.25a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-11a1 1 0 0 1 1-1Z" />
    <path d="M9 1.75V5.5h4" />
  {:else if name === 'tag'}
    <path d="M2.25 2.75h4.75l6.5 6.5a1.25 1.25 0 0 1 0 1.75l-2.5 2.5a1.25 1.25 0 0 1-1.75 0l-6.5-6.5V2.75Z" />
    <circle cx="5.25" cy="5.75" r="0.85" fill="currentColor" />
  {:else if name === 'package'}
    <path d="M8 1.75L13.5 4.75v6.5L8 14.25 2.5 11.25v-6.5L8 1.75Z" />
    <path d="M2.5 4.75L8 7.75l5.5-3" />
    <path d="M8 7.75v6.5" />
  {:else if name === 'users'}
    <circle cx="6" cy="5.5" r="2.25" />
    <path d="M2 13c0-2.2 1.8-3.5 4-3.5s4 1.3 4 3.5" />
    <circle cx="11.25" cy="6.25" r="1.65" />
    <path d="M11.5 9.75c1.5 0 2.75 1 2.75 2.75" />
  {:else if name === 'building'}
    <rect x="2.75" y="2" width="10.5" height="12" rx="1" />
    <path d="M5.5 5h1M9.5 5h1M5.5 8h1M9.5 8h1M6.75 14v-3h2.5v3" />
  {:else if name === 'webhook'}
    <circle cx="8" cy="3.5" r="1.75" />
    <circle cx="4" cy="11.5" r="1.75" />
    <circle cx="12" cy="11.5" r="1.75" />
    <path d="M7.2 5.1L4.8 9.9M8.8 5.1l2.4 4.8M5.75 11.5h4.5" />
  {:else if name === 'trash'}
    <path d="M2.75 4.5h10.5" />
    <path d="M5.75 4.5V3a1 1 0 0 1 1-1h2.5a1 1 0 0 1 1 1v1.5" />
    <path d="M4.25 4.5l.75 9a1 1 0 0 0 1 .9h4a1 1 0 0 0 1-.9l.75-9" />
  {:else if name === 'archive'}
    <rect x="2" y="2.5" width="12" height="3" rx="0.75" />
    <path d="M3.25 5.5v7.25a1 1 0 0 0 1 1h7.5a1 1 0 0 0 1-1V5.5" />
    <path d="M6.25 8.5h3.5" />
  {:else if name === 'download'}
    <path d="M8 2.25v7.5" />
    <path d="M5 7l3 3 3-3" />
    <path d="M2.75 12.25v1a1 1 0 0 0 1 1h8.5a1 1 0 0 0 1-1v-1" />
  {:else if name === 'upload'}
    <path d="M8 10.25v-7.5" />
    <path d="M5 5.5l3-3 3 3" />
    <path d="M2.75 12.25v1a1 1 0 0 0 1 1h8.5a1 1 0 0 0 1-1v-1" />
  {:else if name === 'log-out'}
    <path d="M6.25 2.5h-2.5a1.25 1.25 0 0 0-1.25 1.25v8.5a1.25 1.25 0 0 0 1.25 1.25h2.5" />
    <path d="M10.5 5.25L13.5 8l-3 2.75" />
    <path d="M13.5 8H6.25" />
  {:else if name === 'log-in'}
    <path d="M9.75 2.5h2.5a1.25 1.25 0 0 1 1.25 1.25v8.5a1.25 1.25 0 0 1-1.25 1.25h-2.5" />
    <path d="M7.5 5.25L10.5 8l-3 2.75" />
    <path d="M10.5 8H2.5" />
  {:else if name === 'split'}
    <rect x="2" y="2.5" width="12" height="11" rx="1.25" />
    <path d="M8 2.5v11" />
  {:else if name === 'brain'}
    <path d="M6 2.5a2.25 2.25 0 0 0-2.25 2.25c0 .3.06.58.17.84A2.25 2.25 0 0 0 3 9.25a2.25 2.25 0 0 0 1.5 2.12V12a1.75 1.75 0 0 0 3.5 0V2.5H6Z" />
    <path d="M10 2.5a2.25 2.25 0 0 1 2.25 2.25c0 .3-.06.58-.17.84A2.25 2.25 0 0 1 13 9.25a2.25 2.25 0 0 1-1.5 2.12V12a1.75 1.75 0 0 1-3.5 0V2.5h2Z" />
  {:else if name === 'award'}
    <circle cx="8" cy="6" r="3.75" />
    <path d="M6 9.5l-1 4.75L8 12.75l3 1.5-1-4.75" />
  {:else if name === 'reply'}
    <path d="M6.25 4.25L2.75 7.5l3.5 3.25" />
    <path d="M2.75 7.5h6.5A4 4 0 0 1 13.25 11.5v1.25" />
  {:else if name === 'check'}
    <path d="M3 8.5l3.25 3.25L13 4.75" />
  {:else if name === 'edit'}
    <path d="M11.25 2.25l2.5 2.5L5.5 13H3v-2.5l8.25-8.25Z" />
  {:else if name === 'eye'}
    <path d="M1.5 8s2.5-4.25 6.5-4.25S14.5 8 14.5 8s-2.5 4.25-6.5 4.25S1.5 8 1.5 8Z" />
    <circle cx="8" cy="8" r="1.75" />
  {:else if name === 'external-link' || name === 'external'}
    <path d="M9.5 2.5h4v4" />
    <path d="M13.5 2.5L7.5 8.5" />
    <path d="M12 8.75v3.5a1.25 1.25 0 0 1-1.25 1.25h-7a1.25 1.25 0 0 1-1.25-1.25v-7A1.25 1.25 0 0 1 3.75 4h3.5" />
  {:else if name === 'menu'}
    <path d="M2.25 4h11.5" />
    <path d="M2.25 8h11.5" />
    <path d="M2.25 12h11.5" />
  {:else if name === 'home'}
    <path d="M2.25 7.25L8 2.25l5.75 5" />
    <path d="M3.75 6.25v6.5a1 1 0 0 0 1 1h2.25V10h2v3.75h2.25a1 1 0 0 0 1-1v-6.5" />
  {:else if name === 'org'}
    <rect x="2.5" y="2" width="11" height="12" rx="1.25" />
    <path d="M5.5 5h1.25M9.25 5h1.25M5.5 8h1.25M9.25 8h1.25M6.5 14v-3h3v3" />
  {:else if name === 'people'}
    <circle cx="5.75" cy="5.25" r="2.25" />
    <path d="M1.75 13.25c0-2.25 1.75-3.75 4-3.75s4 1.5 4 3.75" />
    <circle cx="11.25" cy="6" r="1.75" />
    <path d="M11.25 9.75c1.75 0 3 1.15 3 3.25" />
  {:else if name === 'team'}
    <circle cx="8" cy="4.5" r="2" />
    <path d="M4.75 11.75c0-1.9 1.45-3.25 3.25-3.25s3.25 1.35 3.25 3.25" />
    <circle cx="3.25" cy="6.5" r="1.4" />
    <path d="M1.5 12.25c0-1.3.75-2.25 2-2.5" />
    <circle cx="12.75" cy="6.5" r="1.4" />
    <path d="M14.5 12.25c0-1.3-.75-2.25-2-2.5" />
  {:else if name === 'bot'}
    <path d="M8 2v2" />
    <rect x="2.5" y="4" width="11" height="8.5" rx="2" />
    <circle cx="5.75" cy="8.25" r="1" fill="currentColor" stroke="none" />
    <circle cx="10.25" cy="8.25" r="1" fill="currentColor" stroke="none" />
    <path d="M5.75 10.5h4.5" />
    <path d="M1.25 7.5v2M14.75 7.5v2" />
  {:else if name === 'activity'}
    <path d="M1.5 8h2.75l1.75-4.5L9.5 12.5 11.5 8h3" />
  {:else if name === 'compare'}
    <circle cx="4" cy="4" r="1.6" />
    <circle cx="12" cy="12" r="1.6" />
    <path d="M4 5.75v4.5A1.75 1.75 0 0 0 5.75 12H8" />
    <path d="M6.75 10.5L8.25 12l-1.5 1.5" />
    <path d="M12 10.25v-4.5A1.75 1.75 0 0 0 10.25 4H8" />
    <path d="M9.25 2.5L7.75 4l1.5 1.5" />
  {:else if name === 'play'}
    <path d="M4.5 3.25l8.25 4.75-8.25 4.75V3.25Z" />
  {:else if name === 'shield'}
    <path d="M8 1.75L2.75 3.75v4c0 3.2 2.2 5.45 5.25 6.5 3.05-1.05 5.25-3.3 5.25-6.5v-4L8 1.75Z" />
  {:else if name === 'command'}
    <path d="M4.5 6a1.75 1.75 0 1 1 1.75-1.75v7.5a1.75 1.75 0 1 1-1.75-1.75h7a1.75 1.75 0 1 1-1.75 1.75v-7.5A1.75 1.75 0 1 1 11.5 6h-7Z" />
  {:else if name === 'inbox'}
    <path d="M2.25 9.5L3.5 3.25a1 1 0 0 1 1-.75h7a1 1 0 0 1 1 .75l1.25 6.25" />
    <path d="M2.25 9.5h3.25l1 1.75h3l1-1.75h3.25v3a1 1 0 0 1-1 1h-9.5a1 1 0 0 1-1-1v-3Z" />
  {:else if name === 'bookmark'}
    <path d="M3.75 2.5A1.25 1.25 0 0 1 5 1.25h6a1.25 1.25 0 0 1 1.25 1.25v11.75L8 11.25l-4.25 3V2.5Z" />
  {:else if name === 'sparkles'}
    <path d="M6.5 2L7.7 5.8L11.5 7L7.7 8.2L6.5 12L5.3 8.2L1.5 7L5.3 5.8L6.5 2Z" />
    <path d="M12.25 9.5L12.9 11.35L14.75 12L12.9 12.65L12.25 14.5L11.6 12.65L9.75 12L11.6 11.35L12.25 9.5Z" />
  {:else if name === 'user'}
    <circle cx="8" cy="5.25" r="2.75" />
    <path d="M2.75 13.75c0-2.5 2.35-4 5.25-4s5.25 1.5 5.25 4" />
  {:else if name === 'arrow-right'}
    <path d="M3 8h10" />
    <path d="M9.25 4.25L13 8l-3.75 3.75" />
  {:else if name === 'filter'}
    <path d="M2 3.25h12L9.5 8.5v4l-3 1.5V8.5L2 3.25Z" />
  {:else if name === 'cpu'}
    <rect x="4.25" y="4.25" width="7.5" height="7.5" rx="1" />
    <path d="M6 1.75v2.5M10 1.75v2.5M6 11.75v2.5M10 11.75v2.5M1.75 6h2.5M1.75 10h2.5M11.75 6h2.5M11.75 10h2.5" />
  {:else if name === 'dollar'}
    <path d="M8 1.75v12.5" />
    <path d="M10.75 4.75c0-1.15-1.2-2-2.75-2s-2.75.85-2.75 2c0 2.5 5.5 1.5 5.5 4.5 0 1.2-1.2 2-2.75 2s-2.75-.85-2.75-2" />
  {:else if name === 'layers'}
    <path d="M8 2L14 5.25 8 8.5 2 5.25 8 2Z" />
    <path d="M2 8.25L8 11.5l6-3.25" />
    <path d="M2 11.25L8 14.5l6-3.25" />
  {:else if name === 'zap'}
    <path d="M8.75 1.75L3 9h4.5l-.75 5.25L13 7H8.5l.25-5.25Z" />
  {:else if name === 'info'}
    <circle cx="8" cy="8" r="6" />
    <path d="M8 7.25v4" />
    <circle cx="8" cy="5" r="0.7" fill="currentColor" stroke="none" />
  {/if}
</svg>
