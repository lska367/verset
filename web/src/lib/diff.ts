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
  hunkHash: string;
  oldStart: number;
  oldLines: number;
  newStart: number;
  newLines: number;
  lines: ParsedDiffLine[];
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
    // Fallback manual line presentation if diff header wasn't parseable as unified hunks.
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
  for (const patch of patches) {
    for (const hunk of patch.hunks) {
      const header = `@@ -${hunk.oldStart},${hunk.oldLines} +${hunk.newStart},${hunk.newLines} @@`;
      const hunkHash = syncHunkDigest(`${header}\n${hunk.lines.join('\n')}`);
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
