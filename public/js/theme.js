// Theme presets and application. A theme is { preset, accent, bg, surface, text, muted, radius, background, bgDim, blur, surfaceAlpha }.
export const PRESETS = {
  midnight: { name: 'Midnight', bg: '#0f1218', surface: '#1a1f29', text: '#e6e9ef', muted: '#8b93a3', accent: '#4f8cff', dark: true },
  graphite: { name: 'Graphite', bg: '#161616', surface: '#222222', text: '#ececec', muted: '#9a9a9a', accent: '#e0a43c', dark: true },
  forest: { name: 'Forest', bg: '#0e1813', surface: '#16241c', text: '#e3efe6', muted: '#8aa595', accent: '#4cc38a', dark: true },
  ember: { name: 'Ember', bg: '#1a1210', surface: '#271b17', text: '#f2e8e4', muted: '#a8928a', accent: '#ff7a45', dark: true },
  ocean: { name: 'Ocean', bg: '#0a1a24', surface: '#112634', text: '#e2f1f8', muted: '#86a6b8', accent: '#2fc1d8', dark: true },
  violet: { name: 'Violet', bg: '#14111f', surface: '#1f1a30', text: '#ebe7f7', muted: '#9890b0', accent: '#a07cff', dark: true },
  light: { name: 'Light', bg: '#f2f4f7', surface: '#ffffff', text: '#1b1f27', muted: '#636b7a', accent: '#2f6fed', dark: false },
  sand: { name: 'Sand', bg: '#f4efe6', surface: '#fffaf2', text: '#2d2a24', muted: '#7d7464', accent: '#c4622d', dark: false },
};

export function resolveTheme(siteDefault = {}, userTheme = {}, dashTheme = {}) {
  const layers = [siteDefault || {}, userTheme || {}];
  if (dashTheme?.mode === 'custom') layers.push(dashTheme);
  const merged = {};
  for (const l of layers) for (const [k, v] of Object.entries(l)) if (v !== '' && v != null) merged[k] = v;
  const base = PRESETS[merged.preset] || PRESETS.midnight;
  // Explicit colour overrides only count if they were set on the same or a later layer than the preset.
  return { ...base, ...pickOverrides(layers), preset: merged.preset || 'midnight', radius: merged.radius, background: merged.background, bgDim: merged.bgDim, blur: merged.blur, surfaceAlpha: merged.surfaceAlpha };
}
function pickOverrides(layers) {
  const out = {};
  for (const l of layers) {
    if (l.preset) for (const k of ['bg', 'surface', 'text', 'muted', 'accent']) delete out[k];
    for (const k of ['bg', 'surface', 'text', 'muted', 'accent']) if (l[k]) out[k] = l[k];
  }
  return out;
}

export function applyTheme(t) {
  const r = document.documentElement.style;
  r.setProperty('--bg', t.bg);
  r.setProperty('--surface', t.surface);
  r.setProperty('--text', t.text);
  r.setProperty('--muted', t.muted);
  r.setProperty('--accent', t.accent);
  r.setProperty('--radius', (t.radius ?? 14) + 'px');
  r.setProperty('--surface-alpha', t.surfaceAlpha ?? (t.background ? 0.72 : 1));
  r.setProperty('--blur', (t.blur ?? (t.background ? 12 : 0)) + 'px');
  r.setProperty('--bg-dim', t.bgDim ?? 0);
  document.documentElement.style.colorScheme = isDark(t.bg) ? 'dark' : 'light';
  const bg = document.getElementById('bg');
  bg.style.backgroundImage = t.background ? `url("${String(t.background).replace(/"/g, '%22')}")` : '';
}
function isDark(hex = '#000') {
  const m = hex.replace('#', '').match(/.{2}/g);
  if (!m) return true;
  const [r, g, b] = m.map((x) => parseInt(x, 16));
  return 0.299 * r + 0.587 * g + 0.114 * b < 140;
}

// The schema used for theme editors (profile, dashboard, site default).
export const themeSchema = [
  { key: 'preset', label: 'Base theme', type: 'theme-preset' },
  { key: 'accent', label: 'Accent color', type: 'color', help: 'Leave blank to use the base theme colors.' },
  { key: 'bg', label: 'Background color', type: 'color' },
  { key: 'surface', label: 'Widget color', type: 'color' },
  { key: 'text', label: 'Text color', type: 'color' },
  { key: 'background', label: 'Background image URL', type: 'url', placeholder: 'https://… (optional wallpaper)' },
  { key: 'bgDim', label: 'Darken wallpaper (0 – 0.9)', type: 'number', step: 0.05, min: 0, max: 0.9, placeholder: '0' },
  { key: 'surfaceAlpha', label: 'Widget opacity (0.1 – 1)', type: 'number', step: 0.05, min: 0.1, max: 1, placeholder: 'auto' },
  { key: 'blur', label: 'Glass blur (px)', type: 'number', min: 0, max: 40, placeholder: 'auto' },
  { key: 'radius', label: 'Corner roundness (px)', type: 'number', min: 0, max: 40, placeholder: '14' },
];
