// Optional OpenID Connect login (Authentik, Authelia, Keycloak, Zitadel, Pocket ID, ...).
// Configured entirely with environment variables – see README.
import crypto from 'node:crypto';
import { q, now } from './db.js';
import { request } from './http.js';
import { createSession, findOrCreateExternalUser } from './auth.js';

const env = process.env;
const cfg = {
  issuer: (env.OIDC_ISSUER || '').replace(/\/$/, ''),
  clientId: env.OIDC_CLIENT_ID,
  clientSecret: env.OIDC_CLIENT_SECRET || '',
  redirectUri: env.OIDC_REDIRECT_URI,
  scopes: env.OIDC_SCOPES || 'openid profile email groups',
  label: env.OIDC_LABEL || 'Sign in with SSO',
  autoCreate: env.OIDC_AUTO_CREATE !== 'false',
  adminGroup: env.OIDC_ADMIN_GROUP,
  defaultRole: env.OIDC_DEFAULT_ROLE || 'user',
  syncGroups: env.OIDC_SYNC_GROUPS === 'true',
  insecure: env.OIDC_INSECURE_TLS === 'true',
};
export const enabled = !!(cfg.issuer && cfg.clientId);
export const label = cfg.label;

let discovery;
async function discover() {
  if (discovery) return discovery;
  const r = await request(`${cfg.issuer}/.well-known/openid-configuration`, { insecure: cfg.insecure });
  if (!r.ok || !r.json) throw new Error(`OIDC discovery failed (HTTP ${r.status})`);
  return (discovery = r.json);
}

const pending = new Map();
const b64url = (buf) => buf.toString('base64url');
const redirectUri = (req) => cfg.redirectUri || `${req.protocol}://${req.get('host')}/auth/oidc/callback`;

export async function start(req, res) {
  const d = await discover();
  const state = b64url(crypto.randomBytes(16));
  const verifier = b64url(crypto.randomBytes(32));
  for (const [k, v] of pending) if (Date.now() - v.ts > 10 * 60 * 1000) pending.delete(k);
  pending.set(state, { verifier, ts: Date.now() });
  const u = new URL(d.authorization_endpoint);
  u.search = new URLSearchParams({
    response_type: 'code',
    client_id: cfg.clientId,
    redirect_uri: redirectUri(req),
    scope: cfg.scopes,
    state,
    code_challenge: b64url(crypto.createHash('sha256').update(verifier).digest()),
    code_challenge_method: 'S256',
  });
  res.redirect(u.toString());
}

export async function callback(req, res) {
  const back = (msg) => res.redirect(`/#/login?error=${encodeURIComponent(msg)}`);
  const { code, state, error, error_description } = req.query;
  if (error) return back(error_description || error);
  const p = pending.get(state);
  if (!p) return back('Login expired, please try again');
  pending.delete(state);
  const d = await discover();
  const tr = await request(d.token_endpoint, {
    method: 'POST',
    insecure: cfg.insecure,
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: new URLSearchParams({
      grant_type: 'authorization_code',
      code,
      redirect_uri: redirectUri(req),
      client_id: cfg.clientId,
      client_secret: cfg.clientSecret,
      code_verifier: p.verifier,
    }).toString(),
  });
  if (!tr.ok || !tr.json?.access_token) return back(`Token exchange failed (HTTP ${tr.status})`);
  const ui = await request(d.userinfo_endpoint, { insecure: cfg.insecure, headers: { Authorization: `Bearer ${tr.json.access_token}` } });
  if (!ui.ok || !ui.json?.sub) return back('Could not read user info from identity provider');
  const info = ui.json;
  const groups = Array.isArray(info.groups) ? info.groups.map(String) : [];
  const username = info.preferred_username || info.email || info.sub;
  const isAdmin = cfg.adminGroup && groups.includes(cfg.adminGroup);

  const existing = q.get('SELECT * FROM users WHERE sso_sub = ? OR username = ?', info.sub, username);
  if (!existing && !cfg.autoCreate) return back('No account exists for you here. Ask an administrator.');
  let user = findOrCreateExternalUser({
    username, email: info.email, displayName: info.name, sub: info.sub,
    role: isAdmin ? 'admin' : cfg.defaultRole,
  });
  if (user.disabled) return back('Your account is disabled');
  if (isAdmin && user.role !== 'admin') q.run("UPDATE users SET role = 'admin' WHERE id = ?", user.id);

  if (cfg.syncGroups) {
    for (const g of groups) q.run("INSERT INTO user_groups(name, source) VALUES(?, 'oidc') ON CONFLICT(name) DO NOTHING", g);
    const wanted = new Set(groups.map((g) => g.toLowerCase()));
    for (const g of q.all('SELECT * FROM user_groups')) {
      if (wanted.has(g.name.toLowerCase())) q.run('INSERT OR IGNORE INTO group_members(group_id, user_id) VALUES(?, ?)', g.id, user.id);
      else if (g.source === 'oidc') q.run('DELETE FROM group_members WHERE group_id = ? AND user_id = ?', g.id, user.id);
    }
  }
  createSession(res, user.id);
  res.redirect('/');
}
