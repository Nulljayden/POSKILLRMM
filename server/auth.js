import crypto from 'node:crypto';
import { q, J, now } from './db.js';
import { fail } from './errors.js';

const COOKIE = 'portico_session';
const SESSION_MS = 30 * 24 * 3600 * 1000;
const SECURE = process.env.COOKIE_SECURE === 'true';
const PROXY_HEADER = process.env.AUTH_PROXY_HEADER?.toLowerCase();
const PROXY_TRUSTED = (process.env.AUTH_PROXY_TRUSTED || '').split(',').map((s) => s.trim()).filter(Boolean);

export const ROLES = ['admin', 'user', 'viewer'];

export function hashPassword(pw) {
  const salt = crypto.randomBytes(16);
  const hash = crypto.scryptSync(pw, salt, 64);
  return `scrypt$${salt.toString('base64')}$${hash.toString('base64')}`;
}
export function verifyPassword(pw, stored) {
  if (!stored || typeof pw !== 'string') return false;
  const [alg, salt, hash] = stored.split('$');
  if (alg !== 'scrypt') return false;
  const expected = Buffer.from(hash, 'base64');
  const actual = crypto.scryptSync(pw, Buffer.from(salt, 'base64'), 64);
  return expected.length === actual.length && crypto.timingSafeEqual(expected, actual);
}
export function checkPasswordStrength(pw) {
  if (typeof pw !== 'string' || pw.length < 8) fail(400, 'Password must be at least 8 characters');
}

const sha = (s) => crypto.createHash('sha256').update(s).digest('hex');

function setCookie(res, value, maxAgeSec) {
  res.append('Set-Cookie', `${COOKIE}=${value}; Path=/; HttpOnly; SameSite=Lax; Max-Age=${maxAgeSec}${SECURE ? '; Secure' : ''}`);
}
export function createSession(res, userId) {
  const token = crypto.randomBytes(32).toString('base64url');
  q.run('INSERT INTO sessions(token_hash, user_id, expires_at, created_at) VALUES(?,?,?,?)', sha(token), userId, now() + SESSION_MS, now());
  q.run('DELETE FROM sessions WHERE expires_at < ?', now());
  setCookie(res, token, SESSION_MS / 1000);
}
export function destroySession(req, res) {
  const token = parseCookies(req.headers.cookie)[COOKIE];
  if (token) q.run('DELETE FROM sessions WHERE token_hash = ?', sha(token));
  setCookie(res, '', 0);
}
export function parseCookies(header = '') {
  const out = {};
  for (const part of header.split(';')) {
    const i = part.indexOf('=');
    if (i > 0) out[part.slice(0, i).trim()] = decodeURIComponent(part.slice(i + 1).trim());
  }
  return out;
}

export function publicUser(u) {
  if (!u) return null;
  return {
    id: u.id,
    username: u.username,
    displayName: u.display_name || u.username,
    email: u.email || '',
    role: u.role,
    prefs: J(u.prefs),
    sso: !!u.sso_sub,
    hasPassword: !!u.password_hash,
    disabled: !!u.disabled,
    createdAt: u.created_at,
  };
}

export function findOrCreateExternalUser({ username, email, displayName, role = 'user', sub }) {
  let u = sub ? q.get('SELECT * FROM users WHERE sso_sub = ?', sub) : null;
  u ??= q.get('SELECT * FROM users WHERE username = ?', username);
  if (u) {
    if (sub && !u.sso_sub) q.run('UPDATE users SET sso_sub = ? WHERE id = ?', sub, u.id);
    return q.get('SELECT * FROM users WHERE id = ?', u.id);
  }
  const r = q.run(
    'INSERT INTO users(username, display_name, email, role, sso_sub, created_at) VALUES(?,?,?,?,?,?)',
    username, displayName || username, email || null, role, sub || null, now(),
  );
  return q.get('SELECT * FROM users WHERE id = ?', r.lastInsertRowid);
}

// Middleware: attaches req.user from the session cookie (or a trusted reverse-proxy header).
export function loadUser(req, res, next) {
  const token = parseCookies(req.headers.cookie)[COOKIE];
  if (token) {
    const u = q.get(
      'SELECT u.* FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = ? AND s.expires_at > ? AND u.disabled = 0',
      sha(token), now(),
    );
    if (u) req.user = u;
  }
  if (!req.user && PROXY_HEADER) {
    const name = req.headers[PROXY_HEADER];
    const ip = (req.socket.remoteAddress || '').replace(/^::ffff:/, '');
    if (name && (!PROXY_TRUSTED.length || PROXY_TRUSTED.includes(ip))) {
      const u = findOrCreateExternalUser({ username: String(name) });
      if (!u.disabled) req.user = u;
    }
  }
  next();
}

export const requireUser = (req, res, next) => (req.user ? next() : res.status(401).json({ error: 'Sign in required' }));
export const requireAdmin = (req, res, next) =>
  req.user?.role === 'admin' ? next() : res.status(403).json({ error: 'Administrator only' });
export const requireCreator = (req, res, next) =>
  req.user && req.user.role !== 'viewer' ? next() : res.status(403).json({ error: 'Your account is read-only' });

// Very small brute-force guard for the login form.
const attempts = new Map();
export function loginGuard(ip) {
  const a = attempts.get(ip);
  if (a && a.count >= 10 && Date.now() - a.first < 15 * 60 * 1000) fail(429, 'Too many failed attempts, try again in 15 minutes');
}
export function loginFailed(ip) {
  const a = attempts.get(ip);
  if (!a || Date.now() - a.first > 15 * 60 * 1000) attempts.set(ip, { count: 1, first: Date.now() });
  else a.count++;
}
export const loginOk = (ip) => attempts.delete(ip);
