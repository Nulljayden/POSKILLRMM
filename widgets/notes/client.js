const esc = (s) => s.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);
const inline = (s) =>
  esc(s)
    .replace(/`([^`]+)`/g, '<code>$1</code>')
    .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
    .replace(/\*([^*]+)\*/g, '<em>$1</em>')
    .replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+|\/[^)\s]*)\)/g, '<a href="$2" target="_blank" rel="noopener">$1</a>');

export function markdown(text = '') {
  const out = [];
  let list = null;
  for (const line of text.split('\n')) {
    const li = line.match(/^\s*[-*]\s+(.*)/);
    if (li) {
      if (!list) out.push((list = []));
      list.push(`<li>${inline(li[1])}</li>`);
      continue;
    }
    list = null;
    const hd = line.match(/^(#{1,3})\s+(.*)/);
    if (hd) out.push(`<h${hd[1].length + 2}>${inline(hd[2])}</h${hd[1].length + 2}>`);
    else if (line.trim()) out.push(`<p>${inline(line)}</p>`);
  }
  return out.map((b) => (Array.isArray(b) ? `<ul>${b.join('')}</ul>` : b)).join('');
}

export function render(el, { config, h }) {
  const div = h('div', { class: `notes notes-${config.size || 'md'}`, style: { textAlign: config.align || 'left' } });
  div.innerHTML = markdown(config.text || '');
  el.append(div);
}
