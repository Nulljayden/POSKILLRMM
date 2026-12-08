export default {
  type: 'iframe',
  name: 'Embed (iframe)',
  icon: '🪟',
  description: 'Embed another web page, e.g. a Grafana panel or camera stream. The site must allow embedding.',
  defaultSize: { w: 6, h: 4 },
  schema: [
    { key: 'url', label: 'URL', type: 'url', required: true },
    { key: 'reload', label: 'Reload every (minutes, 0 = never)', type: 'number', default: 0, min: 0 },
    { key: 'scrolling', label: 'Allow scrolling', type: 'checkbox', default: true },
  ],
};
