export default {
  type: 'search',
  name: 'Search Bar',
  icon: '🔎',
  description: 'Web search box. Press / anywhere to focus it.',
  defaultSize: { w: 6, h: 1 },
  schema: [
    { key: 'engine', label: 'Search engine', type: 'select', default: 'duckduckgo', options: [['duckduckgo', 'DuckDuckGo'], ['google', 'Google'], ['bing', 'Bing'], ['startpage', 'Startpage'], ['searxng', 'SearXNG / custom']] },
    { key: 'customUrl', label: 'Search URL (%s = query)', type: 'url', placeholder: 'https://searx.local/search?q=%s', showIf: { engine: 'searxng' } },
    { key: 'placeholder', label: 'Placeholder', type: 'text', default: 'Search…' },
    { key: 'newTab', label: 'Open results in new tab', type: 'checkbox', default: false },
  ],
};
