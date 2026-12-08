// Loads widget types and app-source types from disk.
//   Built-in:  ./widgets/<type>/index.js (+ client.js, style.css)   ./appsources/<type>.js
//   Plugins:   $DATA_DIR/plugins/widgets/<type>/...                 $DATA_DIR/plugins/appsources/<type>.js
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { DATA_DIR } from './db.js';

export const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
export const widgetTypes = new Map();
export const appSourceTypes = new Map();
export const MASK = '__portico_secret__';

const subdirs = (d) => (fs.existsSync(d) ? fs.readdirSync(d, { withFileTypes: true }).filter((e) => e.isDirectory()).map((e) => path.join(d, e.name)) : []);
const jsFiles = (d) => (fs.existsSync(d) ? fs.readdirSync(d).filter((f) => f.endsWith('.js')).map((f) => path.join(d, f)) : []);

export async function loadRegistry() {
  for (const dir of [...subdirs(path.join(ROOT, 'widgets')), ...subdirs(path.join(DATA_DIR, 'plugins', 'widgets'))]) {
    const file = path.join(dir, 'index.js');
    if (!fs.existsSync(file)) continue;
    try {
      const mod = (await import(pathToFileURL(file))).default;
      if (!mod?.type) throw new Error('missing "type"');
      mod.dir = dir;
      mod.hasCss = fs.existsSync(path.join(dir, 'style.css'));
      widgetTypes.set(mod.type, mod);
    } catch (e) {
      console.error(`[widgets] failed to load ${dir}: ${e.message}`);
    }
  }
  for (const file of [...jsFiles(path.join(ROOT, 'appsources')), ...jsFiles(path.join(DATA_DIR, 'plugins', 'appsources'))]) {
    try {
      const mod = (await import(pathToFileURL(file))).default;
      if (!mod?.type) throw new Error('missing "type"');
      appSourceTypes.set(mod.type, mod);
    } catch (e) {
      console.error(`[appsources] failed to load ${file}: ${e.message}`);
    }
  }
  console.log(`Loaded ${widgetTypes.size} widget types, ${appSourceTypes.size} app source types`);
}

export const publicWidgetType = (t) => ({
  type: t.type,
  name: t.name || t.type,
  description: t.description || '',
  icon: t.icon || '🧩',
  defaultSize: t.defaultSize || { w: 4, h: 3 },
  minSize: t.minSize || { w: 1, h: 1 },
  schema: t.schema || [],
  presets: t.presets || [],
  refresh: t.refresh || 0,
  hasFetch: typeof t.fetch === 'function',
  testable: !!t.testable,
  css: t.hasCss,
});
export const publicSourceType = (t) => ({ type: t.type, name: t.name || t.type, description: t.description || '', schema: t.schema || [] });

// Secret fields never leave the server; the browser sees a placeholder instead.
export function maskConfig(config, schema = []) {
  const out = { ...config };
  for (const f of schema) if (f.type === 'secret' && out[f.key]) out[f.key] = MASK;
  return out;
}
// A kept (masked) secret is only re-used if every URL field still points at the same origin –
// otherwise someone with edit rights could redirect the stored token to a server they control.
const origin = (u) => {
  try {
    return new URL(String(u).replaceAll('{username}', '').replaceAll('{email}', '')).origin;
  } catch {
    return '';
  }
};
export function mergeSecrets(incoming, stored = {}, schema = []) {
  const out = { ...incoming };
  const sameTarget = schema.filter((f) => f.type === 'url').every((f) => origin(out[f.key]) === origin(stored[f.key]));
  for (const f of schema) {
    if (f.type === 'secret' && out[f.key] === MASK) out[f.key] = sameTarget ? stored[f.key] ?? '' : '';
  }
  return out;
}
export const stripSecrets = (config, schema = []) => {
  const out = { ...config };
  for (const f of schema) if (f.type === 'secret') out[f.key] = '';
  return out;
};
