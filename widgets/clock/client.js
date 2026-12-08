export function render(el, { config, h }) {
  const time = h('div', { class: 'clock-time' });
  const date = h('div', { class: 'clock-date' });
  el.append(h('div', { class: 'clock' }, time, config.showDate !== false ? date : null));
  const tz = config.timezone || undefined;
  const tick = () => {
    const d = new Date();
    try {
      time.textContent = d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: config.showSeconds ? '2-digit' : undefined, hour12: config.hour12 !== false, timeZone: tz });
      date.textContent = d.toLocaleDateString([], { weekday: 'long', month: 'long', day: 'numeric', timeZone: tz });
    } catch {
      time.textContent = 'Bad time zone';
    }
  };
  tick();
  const iv = setInterval(tick, 1000);
  return () => clearInterval(iv);
}
