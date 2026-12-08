// Pulls applications from Authentik, filtered to the ones the signed-in user is allowed to open.
export default {
  type: 'authentik',
  name: 'Authentik',
  description: 'Reads applications from Authentik. Each user only sees apps their Authentik policies allow.',
  schema: [
    { key: 'url', label: 'Authentik URL', type: 'url', required: true, placeholder: 'https://auth.example.com' },
    { key: 'token', label: 'API token', type: 'secret', required: true, help: 'Authentik → Directory → Tokens & App passwords → create an "API Token" for a user that can view applications and users (an admin service account is easiest).' },
    { key: 'perUser', label: 'Filter apps per signed-in user', type: 'checkbox', default: true, help: 'Looks up the Portico username (or email) in Authentik and only shows apps that user can access. Turn off to show every app the token can see.' },
    { key: 'matchBy', label: 'Match Portico users to Authentik by', type: 'select', default: 'username', options: [['username', 'Username'], ['email', 'Email']], showIf: { perUser: true } },
    { key: 'insecure', label: 'Ignore TLS certificate errors', type: 'checkbox', default: false },
  ],
  async list(c, { user, http }) {
    const base = (c.url || '').replace(/\/$/, '');
    if (!base || !c.token) throw new Error('URL and token are required');
    const get = async (path) => {
      const r = await http.request(base + path, { headers: { Authorization: `Bearer ${c.token}` }, insecure: !!c.insecure });
      if (!r.ok) throw new Error(`Authentik returned HTTP ${r.status} for ${path.split('?')[0]}`);
      return r.json;
    };
    let qs = 'page_size=500&ordering=name';
    if (c.perUser !== false && user) {
      const field = c.matchBy === 'email' ? 'email' : 'username';
      const value = field === 'email' ? user.email : user.username;
      if (!value) return [];
      const users = await get(`/api/v3/core/users/?${field}=${encodeURIComponent(value)}`);
      const pk = users.results?.[0]?.pk;
      if (pk === undefined) return [];
      qs += `&for_user=${pk}`;
    }
    const apps = await get(`/api/v3/core/applications/?${qs}`);
    return (apps.results || [])
      .filter((a) => a.launch_url && !a.launch_url.startsWith('blank://'))
      .map((a) => ({
        name: a.name,
        url: a.launch_url,
        icon: a.meta_icon ? (a.meta_icon.startsWith('/') ? base + a.meta_icon : a.meta_icon) : '',
        description: a.meta_description || '',
        category: a.group || '',
      }));
  },
};
