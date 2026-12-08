// A hand-maintained list of applications.
export default {
  type: 'manual',
  name: 'Manual list',
  description: 'Type in applications yourself. Use "Visible to groups" to show different lists to different people.',
  schema: [
    {
      key: 'apps', label: 'Applications', type: 'list', addLabel: 'Add application',
      fields: [
        { key: 'name', label: 'Name', type: 'text', required: true },
        { key: 'url', label: 'URL', type: 'url', required: true },
        { key: 'icon', label: 'Icon', type: 'icon' },
        { key: 'category', label: 'Category', type: 'text' },
        { key: 'description', label: 'Description', type: 'text' },
      ],
    },
  ],
  async list(config) {
    return (config.apps || []).filter((a) => a.name && a.url);
  },
};
