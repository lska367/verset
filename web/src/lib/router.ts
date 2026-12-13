export type OrgTab = 'repos' | 'people' | 'teams' | 'settings';
export type ProfileTab = 'overview' | 'repos' | 'orgs' | 'teams';
export type AgentsTab = 'overview' | 'queue' | 'taint' | 'fleet' | 'connect';
export type AccountSettingsTab = 'profile' | 'ssh' | 'tokens';
export type RepoTab =
  | 'code'
  | 'intents'
  | 'stacks'
  | 'runs'
  | 'releases'
  | 'security'
  | 'settings'
  | 'audit';

export type AppRoute =
  | { kind: 'home' }
  | {
      kind: 'repositories';
      q: string;
      visibility: string;
      org: string;
      archived: string;
      sort: string;
    }
  | {
      kind: 'search';
      q: string;
      type: string;
      visibility: string;
      org: string;
    }
  | { kind: 'orgs'; q: string }
  | { kind: 'org'; org: string; tab: OrgTab }
  | { kind: 'people'; q: string; role: string; status: string }
  | { kind: 'profile'; username: string; tab: ProfileTab }
  | { kind: 'agents'; tab: AgentsTab }
  | { kind: 'notifications' }
  | { kind: 'settings'; tab: AccountSettingsTab }
  | { kind: 'audit' }
  | {
      kind: 'repo';
      owner: string;
      repo: string;
      tab: RepoTab;
      stackId?: string;
      intentId?: string;
      changeId?: string;
      ref?: string;
      path?: string;
    };

export const NAVIGATE_EVENT = 'verset:navigate';

const RESERVED_TOP_LEVEL = new Set([
  'repositories',
  'explore',
  'search',
  'orgs',
  'people',
  'agents',
  'notifications',
  'settings',
  'audit',
  'repos',
  'api',
  'mcp',
  'metrics'
]);

function safeDecode(seg: string): string {
  try {
    return decodeURIComponent(seg);
  } catch {
    return seg;
  }
}

export function normalizeOrgTab(raw: string | null | undefined): OrgTab {
  switch ((raw || '').toLowerCase()) {
    case 'people':
    case 'members':
      return 'people';
    case 'teams':
      return 'teams';
    case 'settings':
      return 'settings';
    default:
      return 'repos';
  }
}

export function normalizeProfileTab(raw: string | null | undefined): ProfileTab {
  switch ((raw || '').toLowerCase()) {
    case 'repos':
    case 'repositories':
      return 'repos';
    case 'orgs':
    case 'organizations':
      return 'orgs';
    case 'teams':
      return 'teams';
    default:
      return 'overview';
  }
}

export function normalizeAgentsTab(raw: string | null | undefined): AgentsTab {
  switch ((raw || '').toLowerCase()) {
    case 'queue':
      return 'queue';
    case 'taint':
    case 'tokens':
      return 'taint';
    case 'fleet':
      return 'fleet';
    case 'connect':
      return 'connect';
    default:
      return 'overview';
  }
}

export function normalizeAccountSettingsTab(raw: string | null | undefined): AccountSettingsTab {
  switch ((raw || '').toLowerCase()) {
    case 'ssh':
    case 'keys':
      return 'ssh';
    case 'tokens':
    case 'pat':
      return 'tokens';
    default:
      return 'profile';
  }
}

export function normalizeRepoTab(raw: string | null | undefined): RepoTab | undefined {
  switch ((raw || '').toLowerCase()) {
    case 'code':
    case 'tree':
    case 'blob':
      return 'code';
    case 'intents':
      return 'intents';
    case 'stacks':
    case 'pulls':
      return 'stacks';
    case 'runs':
    case 'actions':
      return 'runs';
    case 'releases':
    case 'tags':
      return 'releases';
    case 'security':
      return 'security';
    case 'settings':
    case 'repos':
      return 'settings';
    case 'audit':
      return 'audit';
    default:
      return undefined;
  }
}

function parseRepoSegments(
  owner: string,
  repo: string,
  rest: string[],
  q: URLSearchParams
): Extract<AppRoute, { kind: 'repo' }> {
  let tab: RepoTab | undefined;
  let stackId = q.get('stack') || undefined;
  let intentId = q.get('intent') || undefined;
  const changeId = q.get('change') || undefined;
  let ref = q.get('ref') || undefined;
  let path = q.get('path') ?? undefined;

  if (rest.length > 0) {
    const seg = safeDecode(rest[0]);
    const fromSeg = normalizeRepoTab(seg);
    if (fromSeg) {
      tab = fromSeg;
    }
    if (fromSeg === 'stacks' && rest.length >= 2) {
      stackId = safeDecode(rest[1]);
    } else if (fromSeg === 'intents' && rest.length >= 2) {
      intentId = safeDecode(rest[1]);
    } else if (fromSeg === 'code' && rest.length >= 2) {
      ref = safeDecode(rest[1]);
      if (rest.length >= 3) {
        path = rest.slice(2).map(safeDecode).join('/');
      }
    }
  }

  const qTab = normalizeRepoTab(q.get('tab'));
  if (qTab) tab = qTab;

  if (!tab) {
    if (stackId || changeId) {
      tab = 'stacks';
    } else if (intentId) {
      tab = 'intents';
    } else {
      tab = 'code';
    }
  }

  return {
    kind: 'repo',
    owner,
    repo,
    tab,
    stackId,
    intentId,
    changeId,
    ref,
    path: path === null ? undefined : path
  };
}

export function parseRoute(url: URL | Location): AppRoute {
  const pathname = url.pathname || '/';
  const q = new URLSearchParams(url.search || '');
  const parts = pathname.split('/').filter(Boolean);

  // Backwards-compat: /?repo=owner/name&tab=...
  if (parts.length === 0) {
    const legacyRepo = q.get('repo');
    if (legacyRepo && legacyRepo.includes('/')) {
      const [rawOwner, rawRepo] = legacyRepo.split('/');
      if (rawOwner && rawRepo) {
        return parseRepoSegments(safeDecode(rawOwner), safeDecode(rawRepo), [], q);
      }
    }
    return { kind: 'home' };
  }

  const first = safeDecode(parts[0]).toLowerCase();

  // Backwards-compat: /repos/:owner/:repo/...
  if (first === 'repos' && parts.length >= 3) {
    return parseRepoSegments(safeDecode(parts[1]), safeDecode(parts[2]), parts.slice(3), q);
  }

  if (first === 'repositories' || first === 'explore') {
    return {
      kind: 'repositories',
      q: q.get('q') || '',
      visibility: q.get('visibility') || '',
      org: q.get('org') || '',
      archived: q.get('archived') || '',
      sort: q.get('sort') || 'updated'
    };
  }

  if (first === 'search') {
    return {
      kind: 'search',
      q: q.get('q') || '',
      type: q.get('type') || 'all',
      visibility: q.get('visibility') || '',
      org: q.get('org') || ''
    };
  }

  if (first === 'orgs') {
    if (parts.length >= 2) {
      const org = safeDecode(parts[1]);
      const tab = normalizeOrgTab(parts[2] ? safeDecode(parts[2]) : q.get('tab'));
      return { kind: 'org', org, tab };
    }
    return { kind: 'orgs', q: q.get('q') || '' };
  }

  if (first === 'people') {
    if (parts.length >= 2) {
      const username = safeDecode(parts[1]);
      const tab = normalizeProfileTab(parts[2] ? safeDecode(parts[2]) : q.get('tab'));
      return { kind: 'profile', username, tab };
    }
    return {
      kind: 'people',
      q: q.get('q') || '',
      role: q.get('role') || '',
      status: q.get('status') || ''
    };
  }

  if (first === 'agents') {
    const tab = normalizeAgentsTab(parts[1] ? safeDecode(parts[1]) : q.get('tab'));
    return { kind: 'agents', tab };
  }

  if (first === 'notifications') {
    return { kind: 'notifications' };
  }

  if (first === 'settings') {
    const tab = normalizeAccountSettingsTab(parts[1] ? safeDecode(parts[1]) : q.get('tab'));
    return { kind: 'settings', tab };
  }

  if (first === 'audit') {
    return { kind: 'audit' };
  }

  // Repository route: /:owner/:repo(/:tab/...)
  if (parts.length >= 2 && !RESERVED_TOP_LEVEL.has(first)) {
    return parseRepoSegments(safeDecode(parts[0]), safeDecode(parts[1]), parts.slice(2), q);
  }

  return { kind: 'home' };
}

export function repoTabPath(
  owner: string,
  repo: string,
  tab: RepoTab = 'code',
  query?: {
    stackId?: string;
    intentId?: string;
    changeId?: string;
    ref?: string;
    path?: string;
  }
): string {
  const base = `/${encodeURIComponent(owner)}/${encodeURIComponent(repo)}`;
  const params = new URLSearchParams();

  if (tab === 'stacks' && query?.stackId) {
    if (query.changeId) params.set('change', query.changeId);
    const qs = params.toString();
    return `${base}/stacks/${encodeURIComponent(query.stackId)}${qs ? `?${qs}` : ''}`;
  }

  if (tab === 'intents' && query?.intentId) {
    return `${base}/intents/${encodeURIComponent(query.intentId)}`;
  }

  if (tab === 'code') {
    if (query?.ref) params.set('ref', query.ref);
    if (query?.path) params.set('path', query.path);
    const qs = params.toString();
    return qs ? `${base}/code?${qs}` : base;
  }

  return `${base}/${tab}`;
}

export function buildPath(route: AppRoute): string {
  switch (route.kind) {
    case 'home':
      return '/';

    case 'repositories': {
      const qs = new URLSearchParams();
      if (route.q) qs.set('q', route.q);
      if (route.visibility) qs.set('visibility', route.visibility);
      if (route.org) qs.set('org', route.org);
      if (route.archived) qs.set('archived', route.archived);
      if (route.sort && route.sort !== 'updated') qs.set('sort', route.sort);
      const s = qs.toString();
      return s ? `/repositories?${s}` : '/repositories';
    }

    case 'search': {
      const qs = new URLSearchParams();
      if (route.q) qs.set('q', route.q);
      if (route.type && route.type !== 'all') qs.set('type', route.type);
      if (route.visibility) qs.set('visibility', route.visibility);
      if (route.org) qs.set('org', route.org);
      const s = qs.toString();
      return s ? `/search?${s}` : '/search';
    }

    case 'orgs': {
      const qs = new URLSearchParams();
      if (route.q) qs.set('q', route.q);
      const s = qs.toString();
      return s ? `/orgs?${s}` : '/orgs';
    }

    case 'org': {
      const base = `/orgs/${encodeURIComponent(route.org)}`;
      return route.tab === 'repos' ? base : `${base}/${route.tab}`;
    }

    case 'people': {
      const qs = new URLSearchParams();
      if (route.q) qs.set('q', route.q);
      if (route.role) qs.set('role', route.role);
      if (route.status) qs.set('status', route.status);
      const s = qs.toString();
      return s ? `/people?${s}` : '/people';
    }

    case 'profile': {
      const base = `/people/${encodeURIComponent(route.username)}`;
      return route.tab === 'overview' ? base : `${base}/${route.tab}`;
    }

    case 'agents':
      return route.tab === 'overview' ? '/agents' : `/agents/${route.tab}`;

    case 'notifications':
      return '/notifications';

    case 'settings':
      return route.tab === 'profile' ? '/settings' : `/settings/${route.tab}`;

    case 'audit':
      return '/audit';

    case 'repo':
      return repoTabPath(route.owner, route.repo, route.tab, {
        stackId: route.stackId,
        intentId: route.intentId,
        changeId: route.changeId,
        ref: route.ref,
        path: route.path
      });
  }
}

export function navigate(path: string, replace = false): void {
  if (typeof window === 'undefined') return;
  const target = path.startsWith('/') ? path : `/${path}`;
  const current = `${window.location.pathname}${window.location.search}`;
  try {
    if (target !== current) {
      if (replace) {
        window.history.replaceState({}, '', target);
      } else {
        window.history.pushState({}, '', target);
      }
    }
  } catch {
    // ignore history errors in sandboxed frames
  }
  window.dispatchEvent(new CustomEvent(NAVIGATE_EVENT, { detail: { path: target } }));
}
