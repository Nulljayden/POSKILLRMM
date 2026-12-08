// Aggregates applications from all configured app sources (Authentik, manual lists, JSON feeds ...)
// for the launcher menu. Results are cached per user for a few minutes.
import { q, J } from './db.js';
import * as http from './http.js';
import { appSourceTypes } from './registry.js';
import { userGroupIds } from './perms.js';

const cache = new Map();
const TTL = 5 * 60 * 1000;
export const clearAppCache = () => cache.clear();

export async function getAppsForUser(user, { fresh = false } = {}) {
  if (!user) return { apps: [], errors: [] };
  const hit = cache.get(user.id);
  if (!fresh && hit && Date.now() - hit.ts < TTL) return hit.value;
  const groups = userGroupIds(user.id);
  const sources = q.all('SELECT * FROM app_sources WHERE enabled = 1 ORDER BY sort, id');
  const results = await Promise.all(
    sources.map(async (s) => {
      const allowed = J(s.allowed_groups, []);
      if (allowed.length && user.role !== 'admin' && !allowed.some((g) => groups.includes(g))) return { apps: [] };
      const type = appSourceTypes.get(s.type);
      if (!type) return { error: { source: s.name, error: `Unknown source type "${s.type}"` } };
      try {
        const apps = await type.list(J(s.config), { user, http });
        return { apps: apps.map((a) => ({ ...a, category: a.category || s.name, source: s.name, sourceId: s.id })) };
      } catch (e) {
        return { error: { source: s.name, error: e.message } };
      }
    }),
  );
  const value = {
    apps: results.flatMap((r) => r.apps || []),
    errors: results.filter((r) => r.error).map((r) => r.error),
  };
  cache.set(user.id, { ts: Date.now(), value });
  return value;
}

export async function testSource(type, config, user) {
  try {
    const apps = await type.list(config, { user, http });
    return { ok: true, apps };
  } catch (e) {
    return { ok: false, error: e.message };
  }
}
