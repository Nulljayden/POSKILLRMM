// Permission model
//   Global roles:  admin (everything) | user (can create dashboards) | viewer (read-only everywhere)
//   Per-dashboard: owner > manage (edit + share + rename) > edit (widgets/layout) > view
//   Shares can target a user, a group, everyone (any signed-in user) or public (no login, view only).
import { q } from './db.js';

export const RANK = { none: 0, view: 1, edit: 2, manage: 3, owner: 4 };
export const atLeast = (level, need) => RANK[level] >= RANK[need];

export const userGroupIds = (userId) =>
  q.all('SELECT group_id FROM group_members WHERE user_id = ?', userId).map((r) => r.group_id);

export function levelFor(user, dash, shares, groupIds) {
  if (user && (user.role === 'admin' || dash.owner_id === user.id)) return 'owner';
  shares ??= q.all('SELECT * FROM dashboard_shares WHERE dashboard_id = ?', dash.id);
  groupIds ??= user ? userGroupIds(user.id) : [];
  let best = 'none';
  for (const s of shares) {
    let match = false;
    let level = s.level;
    if (s.principal_type === 'public') {
      match = true;
      level = 'view';
    } else if (user) {
      match =
        s.principal_type === 'everyone' ||
        (s.principal_type === 'user' && s.principal_id === user.id) ||
        (s.principal_type === 'group' && groupIds.includes(s.principal_id));
    }
    if (match && RANK[level] > RANK[best]) best = level;
  }
  if (user?.role === 'viewer' && RANK[best] > RANK.view) best = 'view';
  return best;
}
