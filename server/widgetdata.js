// Runs a widget type's server-side fetch() with caching, so many viewers don't hammer the upstream API.
import { q, J } from './db.js';
import * as http from './http.js';
import { getAppsForUser } from './apps.js';

// Context handed to every widget's fetch(config, ctx).
const ctxBase = { http, getApps: getAppsForUser };

const cache = new Map();
const inflight = new Map();

export const clearWidgetCache = (id) => {
  for (const k of cache.keys()) if (k === String(id) || k.startsWith(`${id}:`)) cache.delete(k);
};

export function makeHistory(widgetId, enabled = true) {
  return {
    push(value) {
      if (!enabled || !Number.isFinite(value)) return;
      q.run('INSERT INTO stat_history(widget_id, ts, value) VALUES(?,?,?)', widgetId, Date.now(), value);
      q.run(
        'DELETE FROM stat_history WHERE widget_id = ? AND ts < (SELECT ts FROM stat_history WHERE widget_id = ? ORDER BY ts DESC LIMIT 1 OFFSET 299)',
        widgetId, widgetId,
      );
    },
    get(limit = 60) {
      if (!enabled) return [];
      return q.all('SELECT ts, value FROM stat_history WHERE widget_id = ? ORDER BY ts DESC LIMIT ?', widgetId, limit).reverse();
    },
  };
}

export async function getWidgetData(widget, type, user) {
  const config = J(widget.config);
  const refresh = Math.max(5, Number(config.refresh) || type.refresh || 60);
  const key = type.perUser ? `${widget.id}:${user?.id ?? 0}` : String(widget.id);
  const hit = cache.get(key);
  if (hit && Date.now() - hit.ts < refresh * 900) return hit.result;
  if (inflight.has(key)) return inflight.get(key);
  const p = (async () => {
    let result;
    try {
      const data = await type.fetch(config, { ...ctxBase, user, widget, history: makeHistory(widget.id), test: false });
      result = { data, ts: Date.now() };
    } catch (e) {
      result = { error: e.message || String(e), ts: Date.now() };
    }
    cache.set(key, { ts: Date.now(), result });
    return result;
  })().finally(() => inflight.delete(key));
  inflight.set(key, p);
  return p;
}

export async function testWidget(type, config, user) {
  try {
    const data = await type.fetch(config, { ...ctxBase, user, widget: { id: 0 }, history: makeHistory(0, false), test: true });
    return { ok: true, data };
  } catch (e) {
    return { ok: false, error: e.message || String(e) };
  }
}
