import { parsePatch, type StructuredPatch } from 'diff';
import hljs from 'highlight.js/lib/core';
import bash from 'highlight.js/lib/languages/bash';
import css from 'highlight.js/lib/languages/css';
import dockerfile from 'highlight.js/lib/languages/dockerfile';
import go from 'highlight.js/lib/languages/go';
import javascript from 'highlight.js/lib/languages/javascript';
import json from 'highlight.js/lib/languages/json';
import makefile from 'highlight.js/lib/languages/makefile';
import markdown from 'highlight.js/lib/languages/markdown';
import python from 'highlight.js/lib/languages/python';
import rust from 'highlight.js/lib/languages/rust';
import sql from 'highlight.js/lib/languages/sql';
import typescript from 'highlight.js/lib/languages/typescript';
import xml from 'highlight.js/lib/languages/xml';
import yaml from 'highlight.js/lib/languages/yaml';

import type { LineAttribution } from './types';

let languagesRegistered = false;

function ensureLanguages(): void {
  if (languagesRegistered) return;
  languagesRegistered = true;
  hljs.registerLanguage('go', go);
  hljs.registerLanguage('golang', go);
  hljs.registerLanguage('typescript', typescript);
  hljs.registerLanguage('ts', typescript);
  hljs.registerLanguage('javascript', javascript);
  hljs.registerLanguage('js', javascript);
  hljs.registerLanguage('svelte', xml);
  hljs.registerLanguage('html', xml);
  hljs.registerLanguage('xml', xml);
  hljs.registerLanguage('css', css);
  hljs.registerLanguage('python', python);
  hljs.registerLanguage('py', python);
  hljs.registerLanguage('rust', rust);
  hljs.registerLanguage('rs', rust);
  hljs.registerLanguage('sql', sql);
  hljs.registerLanguage('bash', bash);
  hljs.registerLanguage('sh', bash);
  hljs.registerLanguage('shell', bash);
  hljs.registerLanguage('yaml', yaml);
  hljs.registerLanguage('yml', yaml);
  hljs.registerLanguage('json', json);
  hljs.registerLanguage('markdown', markdown);
  hljs.registerLanguage('md', markdown);
  hljs.registerLanguage('dockerfile', dockerfile);
  hljs.registerLanguage('makefile', makefile);
}

export function detectLanguage(filePath: string, explicitLang?: string): string {
  ensureLanguages();
  if (explicitLang && hljs.getLanguage(explicitLang.toLowerCase())) {
    return explicitLang.toLowerCase();
  }
  const base = filePath.split('/').pop()?.toLowerCase() ?? '';
  if (base === 'dockerfile' || base.startsWith('dockerfile.')) return 'dockerfile';
  if (base === 'makefile') return 'makefile';
  const ext = base.includes('.') ? base.split('.').pop() ?? '' : '';
  if (ext && hljs.getLanguage(ext)) return ext;
  if (ext === 'tsx' || ext === 'mts' || ext === 'cts') return 'typescript';
  if (ext === 'jsx' || ext === 'mjs' || ext === 'cjs') return 'javascript';
  return '';
}

export function escapeHTML(input: string): string {
  return input
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

export function highlightCodeLine(code: string, language: string): string {
  ensureLanguages();
  if (!code) return '';
  if (!language || !hljs.getLanguage(language)) {
    return escapeHTML(code);
  }
  try {
    return hljs.highlight(code, { language, ignoreIllegals: true }).value;
  } catch {
    return escapeHTML(code);
  }
}

export interface ParsedDiffLine {
  kind: 'add' | 'del' | 'context' | 'meta';
  oldLine: number | null;
  newLine: number | null;
  prefix: '+' | '-' | ' ' | '';
  content: string;
  highlightedHTML: string;
  hunkHash: string;
  attribution: LineAttribution | null;
}

export interface ParsedDiffHunk {
  header: string;
  contextHeader?: string;
  hunkHash: string;
  oldStart: number;
  oldLines: number;
  newStart: number;
  newLines: number;
  lines: ParsedDiffLine[];
}

export interface SplitDiffRow {
  left: ParsedDiffLine | null;
  right: ParsedDiffLine | null;
}

export interface StructuralOutlineItem {
  id: string;
  hunkIndex: number;
  lineNo: number | null;
  kind: 'hunk' | 'function' | 'type' | 'class' | 'section';
  label: string;
}

function syncHunkDigest(text: string): string {
  // Deterministic 64-bit FNV-1a hex digest formatted for anchor_hunk_hash fallback when crypto.subtle is async.
  let h1 = 0x811c9dc5;
  let h2 = 0xcbf29ce4;
  for (let i = 0; i < text.length; i += 1) {
    const ch = text.charCodeAt(i);
    h1 ^= ch;
    h1 = Math.imul(h1, 0x01000193) >>> 0;
    h2 ^= ch ^ (i & 0xff);
    h2 = Math.imul(h2, 0x85ebca6b) >>> 0;
  }
  return `fnv64:${h1.toString(16).padStart(8, '0')}${h2.toString(16).padStart(8, '0')}`;
}

export async function sha256HunkDigest(text: string): Promise<string> {
  if (typeof crypto !== 'undefined' && crypto.subtle && typeof TextEncoder !== 'undefined') {
    try {
      const data = new TextEncoder().encode(text);
      const buf = await crypto.subtle.digest('SHA-256', data);
      const hex = Array.from(new Uint8Array(buf))
        .map((b) => b.toString(16).padStart(2, '0'))
        .join('');
      return `sha256:${hex.slice(0, 32)}`;
    } catch {
      return syncHunkDigest(text);
    }
  }
  return syncHunkDigest(text);
}

function findAttribution(
  lineNo: number | null,
  attributions: LineAttribution[]
): LineAttribution | null {
  if (lineNo === null || attributions.length === 0) return null;
  for (const attr of attributions) {
    if (lineNo >= attr.start_line && lineNo <= attr.end_line) {
      return attr;
    }
  }
  return null;
}

function extractRawHunkContexts(raw: string): string[] {
  const contexts: string[] = [];
  for (const line of raw.split('\n')) {
    const m = line.match(/^@@\s+-\d+(?:,\d+)?\s+\+\d+(?:,\d+)?\s+@@(.*)$/);
    if (m) {
      contexts.push((m[1] ?? '').trim());
    }
  }
  return contexts;
}

export function parseUnifiedFileDiff(
  filePath: string,
  unifiedDiff: string,
  explicitLanguage?: string,
  attributions: LineAttribution[] = []
): ParsedDiffHunk[] {
  const raw = (unifiedDiff ?? '').replace(/\r\n/g, '\n');
  if (!raw.trim()) {
    return [];
  }

  const language = detectLanguage(filePath, explicitLanguage);
  const rawContexts = extractRawHunkContexts(raw);
  const normalizedPatch =
    raw.startsWith('diff --git ') || raw.startsWith('--- ')
      ? raw
      : `--- a/${filePath}\n+++ b/${filePath}\n${raw}`;

  let patches: StructuredPatch[] = [];
  try {
    patches = parsePatch(normalizedPatch);
  } catch {
    patches = [];
  }

  if (!patches || patches.length === 0 || patches.every((p) => !p.hunks || p.hunks.length === 0)) {
    const rawLines = raw.split('\n');
    const hunkHash = syncHunkDigest(raw);
    let oldLine = 1;
    let newLine = 1;
    const lines: ParsedDiffLine[] = rawLines.map((line) => {
      if (line.startsWith('+') && !line.startsWith('+++')) {
        const content = line.slice(1);
        const ln = newLine++;
        return {
          kind: 'add',
          oldLine: null,
          newLine: ln,
          prefix: '+',
          content,
          highlightedHTML: highlightCodeLine(content, language),
          hunkHash,
          attribution: findAttribution(ln, attributions)
        };
      }
      if (line.startsWith('-') && !line.startsWith('---')) {
        const content = line.slice(1);
        const ln = oldLine++;
        return {
          kind: 'del',
          oldLine: ln,
          newLine: null,
          prefix: '-',
          content,
          highlightedHTML: highlightCodeLine(content, language),
          hunkHash,
          attribution: null
        };
      }
      if (line.startsWith('@@')) {
        return {
          kind: 'meta',
          oldLine: null,
          newLine: null,
          prefix: '',
          content: line,
          highlightedHTML: escapeHTML(line),
          hunkHash,
          attribution: null
        };
      }
      const content = line.startsWith(' ') ? line.slice(1) : line;
      const o = oldLine++;
      const n = newLine++;
      return {
        kind: 'context',
        oldLine: o,
        newLine: n,
        prefix: ' ',
        content,
        highlightedHTML: highlightCodeLine(content, language),
        hunkHash,
        attribution: findAttribution(n, attributions)
      };
    });
    return [
      {
        header: '@@ -1 +1 @@',
        contextHeader: rawContexts[0] || undefined,
        hunkHash,
        oldStart: 1,
        oldLines: oldLine - 1,
        newStart: 1,
        newLines: newLine - 1,
        lines
      }
    ];
  }

  const out: ParsedDiffHunk[] = [];
  let hunkCounter = 0;
  for (const patch of patches) {
    for (const hunk of patch.hunks) {
      const ctxSuffix = rawContexts[hunkCounter] || '';
      hunkCounter += 1;
      const headerBase = `@@ -${hunk.oldStart},${hunk.oldLines} +${hunk.newStart},${hunk.newLines} @@`;
      const header = ctxSuffix ? `${headerBase} ${ctxSuffix}` : headerBase;
      const hunkHash = syncHunkDigest(`${headerBase}\n${hunk.lines.join('\n')}`);
      let oldLine = hunk.oldStart;
      let newLine = hunk.newStart;
      const lines: ParsedDiffLine[] = [];

      for (const rawLine of hunk.lines) {
        if (rawLine.startsWith('+')) {
          const content = rawLine.slice(1);
          const n = newLine++;
          lines.push({
            kind: 'add',
            oldLine: null,
            newLine: n,
            prefix: '+',
            content,
            highlightedHTML: highlightCodeLine(content, language),
            hunkHash,
            attribution: findAttribution(n, attributions)
          });
        } else if (rawLine.startsWith('-')) {
          const content = rawLine.slice(1);
          const o = oldLine++;
          lines.push({
            kind: 'del',
            oldLine: o,
            newLine: null,
            prefix: '-',
            content,
            highlightedHTML: highlightCodeLine(content, language),
            hunkHash,
            attribution: null
          });
        } else if (rawLine.startsWith('\\')) {
          lines.push({
            kind: 'meta',
            oldLine: null,
            newLine: null,
            prefix: '',
            content: rawLine,
            highlightedHTML: escapeHTML(rawLine),
            hunkHash,
            attribution: null
          });
        } else {
          const content = rawLine.startsWith(' ') ? rawLine.slice(1) : rawLine;
          const o = oldLine++;
          const n = newLine++;
          lines.push({
            kind: 'context',
            oldLine: o,
            newLine: n,
            prefix: ' ',
            content,
            highlightedHTML: highlightCodeLine(content, language),
            hunkHash,
            attribution: findAttribution(n, attributions)
          });
        }
      }

      out.push({
        header,
        contextHeader: ctxSuffix || undefined,
        hunkHash,
        oldStart: hunk.oldStart,
        oldLines: hunk.oldLines,
        newStart: hunk.newStart,
        newLines: hunk.newLines,
        lines
      });
    }
  }
  return out;
}

/**
 * Pairs unified diff lines into side-by-side split diff rows (base on left, head on right).
 * Consecutive deletion and addition runs are zipped together row-by-row for clean visual comparison.
 */
export function buildSplitRows(lines: ParsedDiffLine[]): SplitDiffRow[] {
  const rows: SplitDiffRow[] = [];
  let i = 0;

  while (i < lines.length) {
    const cur = lines[i];
    if (cur.kind === 'context' || cur.kind === 'meta') {
      rows.push({ left: cur, right: cur });
      i += 1;
      continue;
    }

    if (cur.kind === 'del') {
      const dels: ParsedDiffLine[] = [];
      while (i < lines.length && lines[i].kind === 'del') {
        dels.push(lines[i]);
        i += 1;
      }
      const adds: ParsedDiffLine[] = [];
      while (i < lines.length && lines[i].kind === 'add') {
        adds.push(lines[i]);
        i += 1;
      }
      const count = Math.max(dels.length, adds.length);
      for (let k = 0; k < count; k += 1) {
        rows.push({
          left: dels[k] ?? null,
          right: adds[k] ?? null
        });
      }
      continue;
    }

    // Standalone addition run
    rows.push({ left: null, right: cur });
    i += 1;
  }

  return rows;
}

const SYMBOL_PATTERNS: Array<{ kind: StructuralOutlineItem['kind']; re: RegExp }> = [
  // Go func / method
  { kind: 'function', re: /^\s*func\s+(?:\([^)]+\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\(/ },
  // Go / TS type / interface / struct
  { kind: 'type', re: /^\s*(?:export\s+)?(?:type|interface)\s+([A-Za-z_][A-Za-z0-9_]*)/ },
  // TS / JS function
  { kind: 'function', re: /^\s*(?:export\s+)?(?:async\s+)?function\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(/ },
  // Class (TS / JS / Python)
  { kind: 'class', re: /^\s*(?:export\s+)?(?:abstract\s+)?class\s+([A-Za-z_][A-Za-z0-9_]*)/ },
  // Python def
  { kind: 'function', re: /^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(/ },
  // Rust fn / struct / enum / trait / impl
  { kind: 'function', re: /^\s*(?:pub(?:\([^)]+\))?\s+)?(?:async\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)/ },
  { kind: 'type', re: /^\s*(?:pub(?:\([^)]+\))?\s+)?(?:struct|enum|trait|impl)\s+([A-Za-z_][A-Za-z0-9_<>]*)/ },
  // Markdown section headings
  { kind: 'section', re: /^\s*#{1,3}\s+(.{2,64})$/ }
];

/**
 * Extracts a lightweight structural hunk + symbol outline for a diff file so reviewers
 * can jump directly to modified functions, types, classes, or hunk headers.
 */
export function extractStructuralOutline(
  filePath: string,
  hunks: ParsedDiffHunk[]
): StructuralOutlineItem[] {
  const items: StructuralOutlineItem[] = [];
  const seenLabels = new Set<string>();

  hunks.forEach((hunk, hunkIndex) => {
    const ctx = hunk.contextHeader?.trim();
    if (ctx) {
      const label = ctx.length > 56 ? `${ctx.slice(0, 55)}…` : ctx;
      const dedupKey = `hunk:${hunkIndex}:${label}`;
      if (!seenLabels.has(dedupKey)) {
        seenLabels.add(dedupKey);
        items.push({
          id: `${filePath}::hunk-${hunkIndex}`,
          hunkIndex,
          lineNo: hunk.newStart,
          kind: 'hunk',
          label
        });
      }
    }

    for (const line of hunk.lines) {
      if (line.kind !== 'add' && line.kind !== 'context') continue;
      for (const pat of SYMBOL_PATTERNS) {
        const m = line.content.match(pat.re);
        if (m && m[1]) {
          const symName = m[1].trim();
          const dedupKey = `sym:${pat.kind}:${symName}`;
          if (!seenLabels.has(dedupKey)) {
            seenLabels.add(dedupKey);
            items.push({
              id: `${filePath}::hunk-${hunkIndex}::L${line.newLine ?? hunk.newStart}`,
              hunkIndex,
              lineNo: line.newLine ?? hunk.newStart,
              kind: pat.kind,
              label: symName
            });
          }
          break;
        }
      }
    }

    // Fallback hunk anchor if no context header or symbols were found in this hunk.
    if (!items.some((it) => it.hunkIndex === hunkIndex)) {
      items.push({
        id: `${filePath}::hunk-${hunkIndex}`,
        hunkIndex,
        lineNo: hunk.newStart,
        kind: 'hunk',
        label: `@@ +${hunk.newStart},${hunk.newLines} @@`
      });
    }
  });

  return items;
}
