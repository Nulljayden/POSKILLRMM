export function render(el, { data, h, fmt, meter }) {
  if (!data) return;
  const memUsed = data.mem.total - data.mem.free;
  const rows = [
    ['CPU', data.cpu == null ? null : data.cpu, data.cpu == null ? '…' : `${data.cpu.toFixed(0)}% · load ${data.load[0].toFixed(2)}`],
    ['Memory', (memUsed / data.mem.total) * 100, `${fmt.bytes(memUsed)} / ${fmt.bytes(data.mem.total)}`],
  ];
  if (data.disk) {
    const used = data.disk.total - data.disk.free;
    rows.push(['Disk', (used / data.disk.total) * 100, `${fmt.bytes(used)} / ${fmt.bytes(data.disk.total)}`]);
  }
  el.append(h('div', { class: 'hs' },
    rows.map(([label, pct, text]) => h('div', { class: 'hs-row' },
      h('div', { class: 'hs-top' }, h('span', {}, label), h('span', { class: 'hs-val' }, text)),
      meter(pct))),
    h('div', { class: 'hs-foot' }, `${data.hostname} · ${data.cores} cores · up ${fmt.duration(data.uptime)}`),
  ));
}
