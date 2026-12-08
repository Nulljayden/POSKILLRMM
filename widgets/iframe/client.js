export function render(el, { config, h }) {
  if (!config.url) return el.append(h('div', { class: 'empty-hint' }, 'Set a URL to embed.'));
  const frame = h('iframe', { src: config.url, class: 'embed-frame', loading: 'lazy', scrolling: config.scrolling === false ? 'no' : 'auto', allow: 'fullscreen', referrerpolicy: 'no-referrer' });
  el.classList.add('no-pad');
  el.append(frame);
  const mins = Number(config.reload) || 0;
  if (mins > 0) {
    const iv = setInterval(() => { frame.src = config.url; }, mins * 60000);
    return () => clearInterval(iv);
  }
}
