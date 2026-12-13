/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  darkMode: ['selector', '[data-theme="dark"]'],
  theme: {
    extend: {
      colors: {
        canvas: 'rgb(var(--owl-bg-canvas) / <alpha-value>)',
        rail: 'rgb(var(--owl-bg-rail) / <alpha-value>)',
        sidebar: 'rgb(var(--owl-bg-sidebar) / <alpha-value>)',
        panel: 'rgb(var(--owl-bg-panel) / <alpha-value>)',
        elevated: 'rgb(var(--owl-bg-elevated) / <alpha-value>)',
        hover: 'var(--owl-bg-hover)',
        active: 'var(--owl-bg-active)',
        hairline: 'var(--owl-border)',
        'hairline-strong': 'var(--owl-border-strong)',
        ink: 'rgb(var(--owl-text-primary) / <alpha-value>)',
        'ink-secondary': 'rgb(var(--owl-text-secondary) / <alpha-value>)',
        'ink-muted': 'rgb(var(--owl-text-muted) / <alpha-value>)',
        accent: 'rgb(var(--owl-accent) / <alpha-value>)',
        'accent-fg': 'rgb(var(--owl-accent-fg) / <alpha-value>)',
        'accent-hover': 'rgb(var(--owl-accent-hover) / <alpha-value>)',
        'accent-soft': 'var(--owl-accent-soft)',
        send: 'rgb(var(--owl-send) / <alpha-value>)',
      },
      fontFamily: {
        sans: [
          '-apple-system',
          'BlinkMacSystemFont',
          '"SF Pro Text"',
          '"Inter"',
          '"PingFang SC"',
          '"Hiragino Sans GB"',
          '"Microsoft YaHei"',
          'sans-serif',
        ],
        mono: [
          '"JetBrains Mono"',
          '"SF Mono"',
          'ui-monospace',
          'SFMono-Regular',
          'Menlo',
          'Monaco',
          'Consolas',
          'monospace',
        ],
      },
      fontSize: {
        '2xs': ['0.75rem', { lineHeight: '1.1rem' }],
      },
    },
  },
  plugins: [],
};
