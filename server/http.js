// Outbound HTTP helper used by widgets and app sources.
import { Agent, fetch } from 'undici';

const insecureAgent = new Agent({ connect: { rejectUnauthorized: false } });

export async function request(url, { method = 'GET', headers = {}, body, insecure = false, timeout = 10000 } = {}) {
  let u;
  try {
    u = new URL(url);
  } catch {
    throw new Error(`Invalid URL: ${url}`);
  }
  if (!['http:', 'https:'].includes(u.protocol)) throw new Error('Only http:// and https:// URLs are allowed');
  const start = performance.now();
  let res;
  try {
    res = await fetch(u, {
      method,
      headers: { 'User-Agent': 'Portico-Dashboard', Accept: 'application/json, */*', ...headers },
      body,
      signal: AbortSignal.timeout(timeout),
      dispatcher: insecure ? insecureAgent : undefined,
      redirect: 'follow',
    });
  } catch (e) {
    const cause = e.cause?.code || e.cause?.message || e.message;
    throw new Error(e.name === 'TimeoutError' ? `Timed out after ${timeout / 1000}s` : `Request failed: ${cause}`);
  }
  const text = await res.text();
  const ms = Math.round(performance.now() - start);
  let json;
  try {
    json = JSON.parse(text);
  } catch {}
  return { ok: res.ok, status: res.status, ms, text, json };
}

// Simple up/down check. Anything that answers with < 500 counts as "up" (401/403 = alive behind auth).
export async function ping(url, { insecure = false, timeout = 8000 } = {}) {
  try {
    const r = await request(url, { insecure, timeout });
    return { up: r.status < 500, status: r.status, ms: r.ms };
  } catch (e) {
    return { up: false, error: e.message };
  }
}

// Builds request headers from the common auth fields used by the API widgets.
export function authHeaders(c = {}) {
  const headers = {};
  for (const [k, v] of Object.entries(c.headers || {})) if (k) headers[k] = String(v);
  const secret = c.authSecret || '';
  if (c.authType === 'bearer' && secret) headers.Authorization = `Bearer ${secret}`;
  if (c.authType === 'basic') headers.Authorization = 'Basic ' + Buffer.from(`${c.authUser || ''}:${secret}`).toString('base64');
  if (c.authType === 'header' && c.authHeaderName) headers[c.authHeaderName] = secret;
  return headers;
}

// Tiny path language for pulling values out of JSON:
//   data.cpu            → property
//   items[0].name       → array index
//   items.*.size        → map over array/object values
//   items.length / .$count / .$sum / .$avg / .$min / .$max / .$first / .$last
export function getPath(obj, path) {
  if (!path) return obj;
  const parts = String(path)
    .trim()
    .replace(/^\$\.?/, '')
    .replace(/\[(\d+|\*|"[^"]*"|'[^']*')\]/g, (_, k) => '.' + k.replace(/^["']|["']$/g, ''))
    .split('.')
    .filter(Boolean);
  return walk(obj, parts);
}
function walk(cur, parts) {
  if (!parts.length) return cur;
  if (cur == null) return undefined;
  const [p, ...rest] = parts;
  if (p === '*') {
    const arr = Array.isArray(cur) ? cur : typeof cur === 'object' ? Object.values(cur) : [];
    // Map the segments up to the next aggregate ($sum, length, …) over each element, then aggregate.
    const aggAt = rest.findIndex((r) => r.startsWith('$') || r === 'length');
    const inner = aggAt === -1 ? rest : rest.slice(0, aggAt);
    const mapped = arr.map((v) => walk(v, inner));
    return aggAt === -1 ? mapped : walk(mapped, rest.slice(aggAt));
  }
  if (Array.isArray(cur)) {
    const nums = () => cur.map(Number).filter((n) => !Number.isNaN(n));
    switch (p) {
      case 'length':
      case '$count': return walk(cur.length, rest);
      case '$sum': return walk(nums().reduce((a, b) => a + b, 0), rest);
      case '$avg': { const n = nums(); return walk(n.length ? n.reduce((a, b) => a + b, 0) / n.length : null, rest); }
      case '$min': return walk(Math.min(...nums()), rest);
      case '$max': return walk(Math.max(...nums()), rest);
      case '$first': return walk(cur[0], rest);
      case '$last': return walk(cur[cur.length - 1], rest);
    }
  }
  if (typeof cur !== 'object') return undefined;
  return walk(cur[p], rest);
}
