/** @type {import('tailwindcss').Config} */
module.exports = {
  content: ['./src/**/*.{html,js,svelte,ts}'],
  darkMode: 'class',
  theme: {
    extend: {
      fontFamily: {
        sans: [
          '-apple-system',
          'BlinkMacSystemFont',
          '"Segoe UI"',
          '"Noto Sans"',
          'Helvetica',
          'Arial',
          'sans-serif'
        ],
        mono: [
          'ui-monospace',
          'SFMono-Regular',
          '"SF Mono"',
          'Menlo',
          'Consolas',
          '"Liberation Mono"',
          'monospace'
        ]
      },
      colors: {
        gh: {
          canvas: 'var(--canvas-default)',
          subtle: 'var(--canvas-subtle)',
          inset: 'var(--canvas-inset)',
          fg: 'var(--fg-default)',
          muted: 'var(--fg-muted)',
          'on-emphasis': 'var(--fg-on-emphasis)',
          border: 'var(--border-default)',
          'border-muted': 'var(--border-muted)',
          accent: 'var(--accent-fg)',
          'accent-emphasis': 'var(--accent-emphasis)',
          'accent-subtle': 'var(--accent-subtle)',
          'accent-border': 'var(--accent-border)',
          success: 'var(--success-fg)',
          'success-emphasis': 'var(--success-emphasis)',
          'success-subtle': 'var(--success-subtle)',
          'success-border': 'var(--success-border)',
          danger: 'var(--danger-fg)',
          'danger-emphasis': 'var(--danger-emphasis)',
          'danger-subtle': 'var(--danger-subtle)',
          'danger-border': 'var(--danger-border)',
          attention: 'var(--attention-fg)',
          'attention-emphasis': 'var(--attention-emphasis)',
          'attention-subtle': 'var(--attention-subtle)',
          'attention-border': 'var(--attention-border)',
          done: 'var(--done-fg)',
          'done-emphasis': 'var(--done-emphasis)',
          'done-subtle': 'var(--done-subtle)',
          'done-border': 'var(--done-border)',
          'tab-indicator': 'var(--tab-indicator)',
          'btn-bg': 'var(--btn-bg)',
          'btn-hover': 'var(--btn-hover-bg)',
          'diff-add': 'var(--diff-add-bg)',
          'diff-add-num': 'var(--diff-add-num-bg)',
          'diff-del': 'var(--diff-del-bg)',
          'diff-del-num': 'var(--diff-del-num-bg)',
          'diff-hunk': 'var(--diff-hunk-bg)'
        }
      },
      borderRadius: {
        gh: 'var(--gh-rounded-md)'
      }
    }
  },
  plugins: []
};
