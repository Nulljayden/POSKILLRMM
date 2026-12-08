export default {
  type: 'app-launcher',
  name: 'SSO App Launcher',
  icon: '🧭',
  description: 'Shows the applications each viewer can access, pulled from your SSO provider (Authentik etc.) and other app sources.',
  defaultSize: { w: 6, h: 3 },
  refresh: 300,
  perUser: true, // each viewer sees their own apps
  schema: [
    { key: 'category', label: 'Only show category / source', type: 'text', placeholder: 'Blank = all apps', help: 'Comma-separated. Matches the app group in your IdP or the source name.' },
    { key: 'groupByCategory', label: 'Group by category', type: 'checkbox', default: false },
    { key: 'showDescription', label: 'Show descriptions', type: 'checkbox', default: false },
    { key: 'newTab', label: 'Open in new tab', type: 'checkbox', default: true },
  ],
  async fetch(config, { user, getApps }) {
    const { apps, errors } = await getApps(user);
    const cats = (config.category || '').split(',').map((s) => s.trim().toLowerCase()).filter(Boolean);
    return {
      apps: cats.length ? apps.filter((a) => cats.includes((a.category || '').toLowerCase()) || cats.includes((a.source || '').toLowerCase())) : apps,
      errors,
      signedIn: !!user,
    };
  },
};
