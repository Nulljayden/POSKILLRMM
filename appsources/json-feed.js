// Generic: any URL that returns a JSON list of apps. Lets you plug in other IdPs or scripts.
export default {
  type: 'json-feed',
  name: 'JSON feed (generic)',
  description: 'Any HTTP endpoint returning a JSON array of apps. Map the field names below. "{username}" and "{email}" in the URL are replaced with the signed-in user.',
  schema: [
    { key: 'url', label: 'URL', type: 'url', required: true, placeholder: 'https://idp.local/api/apps?user={username}' },
    { key: 'authType', label: 'Authentication', type: 'select', default: 'none', options: [['none', 'None'], ['bearer', 'Bearer token'], ['basic', 'Basic'], ['header', 'Custom header']] },
    { key: 'authUser', label: 'Username', type: 'text', showIf: { authType: 'basic' } },
    { key: 'authHeaderName', label: 'Header name', type: 'text', showIf: { authType: 'header' } },
    { key: 'authSecret', label: 'Secret', type: 'secret', showIf: { authType: ['bearer', 'basic', 'header'] } },
    { key: 'listPath', label: 'Path to the list', type: 'text', placeholder: 'results (blank if the response is the list)' },
    { key: 'nameField', label: 'Name field', type: 'text', default: 'name' },
    { key: 'urlField', label: 'URL field', type: 'text', default: 'url' },
    { key: 'iconField', label: 'Icon field', type: 'text', default: 'icon' },
    { key: 'categoryField', label: 'Category field', type: 'text', default: 'category' },
    { key: 'descriptionField', label: 'Description field', type: 'text', default: 'description' },
    { key: 'insecure', label: 'Ignore TLS certificate errors', type: 'checkbox', default: false },
  ],
  async list(c, { user, http }) {
    const url = (c.url || '').replaceAll('{username}', encodeURIComponent(user?.username || '')).replaceAll('{email}', encodeURIComponent(user?.email || ''));
    const r = await http.request(url, { headers: http.authHeaders(c), insecure: !!c.insecure });
    if (!r.ok) throw new Error(`HTTP ${r.status}`);
    const list = http.getPath(r.json, c.listPath || '');
    if (!Array.isArray(list)) throw new Error('Response (at the list path) is not an array');
    const g = (o, k) => (k ? http.getPath(o, k) : undefined);
    return list.map((a) => ({
      name: g(a, c.nameField || 'name'),
      url: g(a, c.urlField || 'url'),
      icon: g(a, c.iconField || 'icon') || '',
      category: g(a, c.categoryField || 'category') || '',
      description: g(a, c.descriptionField || 'description') || '',
    })).filter((a) => a.name && a.url);
  },
};
