import { escapeHTML, highlightCodeLine } from './diff';

function sanitizeHref(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed || /[<>"']/.test(trimmed)) return null;
  // Strip control characters and whitespace that could disguise schemes.
  const normalized = trimmed.replace(/[\u0000-\u001f\u007f\s]+/g, '').toLowerCase();
  if (
    normalized.startsWith('http://') ||
    normalized.startsWith('https://') ||
    normalized.startsWith('mailto:')
  ) {
    return trimmed;
  }
  return null;
}

function renderInline(raw: string): string {
  // 1. Escape all raw HTML first (zero-trust XSS protection).
  let s = escapeHTML(raw);

  // 2. Protect inline code spans so formatting markers inside code are untouched.
  const codeTokens: string[] = [];
  s = s.replace(/`([^`\n]+)`/g, (_match, code: string) => {
    const idx = codeTokens.length;
    codeTokens.push(`<code>${code}</code>`);
    return `\uE000CODE${idx}\uE001`;
  });

  // 3. Links [label](url) — strictly http://, https://, mailto:
  s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_match, label: string, urlRaw: string) => {
    // urlRaw is already HTML-escaped; unescape &amp; only for scheme check, keep escaped in attribute.
    const decodedForCheck = urlRaw.replaceAll('&amp;', '&');
    const safe = sanitizeHref(decodedForCheck);
    if (!safe) {
      return label;
    }
    const safeAttr = escapeHTML(safe);
    return `<a href="${safeAttr}" target="_blank" rel="noopener noreferrer">${label}</a>`;
  });

  // 4. Bold (**text** or __text__), strikethrough (~~text~~), italic (*text* or _text_)
  s = s.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>');
  s = s.replace(/__([^_\n]+)__/g, '<strong>$1</strong>');
  s = s.replace(/~~([^~\n]+)~~/g, '<del>$1</del>');
  s = s.replace(/(^|[^*])\*([^*\n]+)\*(?!\*)/g, '$1<em>$2</em>');
  s = s.replace(/(^|[^\w])_([^_\n]+)_(?!\w)/g, '$1<em>$2</em>');

  // 5. Restore protected inline code spans.
  s = s.replace(/\uE000CODE(\d+)\uE001/g, (_m, idxStr: string) => codeTokens[Number(idxStr)] ?? '');
  return s;
}

/**
 * Extracts the first fenced ```suggestion ... ``` code block payload from markdown, if present.
 */
export function extractSuggestedPatch(markdown: string): string | null {
  if (!markdown) return null;
  const normalized = markdown.replace(/\r\n/g, '\n');
  const match = normalized.match(/```suggestion[ \t]*\n([\s\S]*?)```/);
  if (!match) return null;
  return match[1].replace(/\n$/, '');
}

/**
 * Zero-dependency, XSS-safe Markdown-to-HTML renderer.
 * Escapes all raw HTML first and restricts link schemes strictly to http://, https://, and mailto:.
 */
export function renderMarkdownSafe(markdown?: string | null): string {
  if (!markdown || !markdown.trim()) {
    return '';
  }

  const lines = markdown.replace(/\r\n/g, '\n').split('\n');
  const out: string[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    // Blank line
    if (!line.trim()) {
      i += 1;
      continue;
    }

    // Fenced code block (``` or ~~~)
    const fenceMatch = line.match(/^\s*(```+|~~~+)\s*([A-Za-z0-9_+-]*)\s*$/);
    if (fenceMatch) {
      const fenceMarker = fenceMatch[1][0];
      const fenceLen = fenceMatch[1].length;
      const lang = (fenceMatch[2] || '').toLowerCase();
      const bodyLines: string[] = [];
      i += 1;
      while (i < lines.length) {
        const closeRe = new RegExp(`^\\s*${fenceMarker === '`' ? '`' : '~'}{${fenceLen},}\\s*$`);
        if (closeRe.test(lines[i])) {
          i += 1;
          break;
        }
        bodyLines.push(lines[i]);
        i += 1;
      }
      const codeBody = bodyLines.join('\n');
      if (lang === 'suggestion') {
        const renderedLines = bodyLines
          .map((cl) => `<div class="gh-md-suggestion-line"><span class="gh-md-suggestion-plus">+</span>${escapeHTML(cl) || '&nbsp;'}</div>`)
          .join('');
        out.push(
          `<div class="gh-md-suggestion"><div class="gh-md-suggestion-header">Suggested change</div><div class="gh-md-suggestion-body">${renderedLines}</div></div>`
        );
      } else {
        const highlighted = lang
          ? bodyLines.map((cl) => highlightCodeLine(cl, lang)).join('\n')
          : escapeHTML(codeBody);
        const langAttr = lang ? ` data-lang="${escapeHTML(lang)}"` : '';
        out.push(`<pre class="gh-md-pre"${langAttr}><code>${highlighted}</code></pre>`);
      }
      continue;
    }

    // Horizontal rule
    if (/^\s*(?:---+|___+|\*\*\*+)\s*$/.test(line)) {
      out.push('<hr />');
      i += 1;
      continue;
    }

    // ATX Headings (# ... ######)
    const headingMatch = line.match(/^\s*(#{1,6})\s+(.+?)\s*#*$/);
    if (headingMatch) {
      const level = headingMatch[1].length;
      out.push(`<h${level}>${renderInline(headingMatch[2])}</h${level}>`);
      i += 1;
      continue;
    }

    // Blockquote (> ...)
    if (/^\s*>\s?/.test(line)) {
      const quoteLines: string[] = [];
      while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
        quoteLines.push(lines[i].replace(/^\s*>\s?/, ''));
        i += 1;
      }
      out.push(`<blockquote>${renderMarkdownSafe(quoteLines.join('\n'))}</blockquote>`);
      continue;
    }

    // Unordered list (- , * , + ) & Tasklist (- [ ] , - [x] )
    if (/^\s*[-*+]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
        const itemText = lines[i].replace(/^\s*[-*+]\s+/, '');
        const taskMatch = itemText.match(/^\[([ xX])\]\s+(.*)$/);
        if (taskMatch) {
          const checked = taskMatch[1].toLowerCase() === 'x';
          items.push(
            `<li class="gh-md-task-item"><input type="checkbox" disabled${checked ? ' checked' : ''} /><span>${renderInline(taskMatch[2])}</span></li>`
          );
        } else {
          items.push(`<li>${renderInline(itemText)}</li>`);
        }
        i += 1;
      }
      out.push(`<ul>${items.join('')}</ul>`);
      continue;
    }

    // Ordered list (1. )
    if (/^\s*\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        const itemText = lines[i].replace(/^\s*\d+\.\s+/, '');
        items.push(`<li>${renderInline(itemText)}</li>`);
        i += 1;
      }
      out.push(`<ol>${items.join('')}</ol>`);
      continue;
    }

    // Paragraph (collect consecutive plain lines)
    const paraLines: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() !== '' &&
      !/^\s*(```+|~~~+)/.test(lines[i]) &&
      !/^\s*#{1,6}\s+/.test(lines[i]) &&
      !/^\s*>\s?/.test(lines[i]) &&
      !/^\s*[-*+]\s+/.test(lines[i]) &&
      !/^\s*\d+\.\s+/.test(lines[i]) &&
      !/^\s*(?:---+|___+|\*\*\*+)\s*$/.test(lines[i])
    ) {
      paraLines.push(lines[i]);
      i += 1;
    }
    if (paraLines.length > 0) {
      out.push(`<p>${paraLines.map((pl) => renderInline(pl)).join('<br />')}</p>`);
    }
  }

  return out.join('\n');
}
