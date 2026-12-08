const ENGINES = {
  duckduckgo: 'https://duckduckgo.com/?q=%s',
  google: 'https://www.google.com/search?q=%s',
  bing: 'https://www.bing.com/search?q=%s',
  startpage: 'https://www.startpage.com/do/search?q=%s',
};
export function render(el, { config, h }) {
  const input = h('input', { type: 'search', class: 'search-input', placeholder: config.placeholder || 'Search…', 'data-search-widget': '1' });
  const form = h('form', {
    class: 'search-form',
    onsubmit: (e) => {
      e.preventDefault();
      const q = input.value.trim();
      if (!q) return;
      if (/^https?:\/\//i.test(q)) return window.open(q, config.newTab ? '_blank' : '_self');
      const tpl = (config.engine === 'searxng' && config.customUrl) || ENGINES[config.engine] || ENGINES.duckduckgo;
      window.open(tpl.replace('%s', encodeURIComponent(q)), config.newTab ? '_blank' : '_self');
    },
  }, h('span', { class: 'search-ico' }, '🔎'), input);
  el.append(form);
}
