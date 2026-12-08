const CODES = {
  0: ['☀️', 'Clear'], 1: ['🌤️', 'Mostly clear'], 2: ['⛅', 'Partly cloudy'], 3: ['☁️', 'Overcast'], 45: ['🌫️', 'Fog'], 48: ['🌫️', 'Fog'],
  51: ['🌦️', 'Drizzle'], 53: ['🌦️', 'Drizzle'], 55: ['🌧️', 'Drizzle'], 61: ['🌧️', 'Rain'], 63: ['🌧️', 'Rain'], 65: ['🌧️', 'Heavy rain'],
  66: ['🌧️', 'Freezing rain'], 67: ['🌧️', 'Freezing rain'], 71: ['🌨️', 'Snow'], 73: ['🌨️', 'Snow'], 75: ['❄️', 'Heavy snow'], 77: ['🌨️', 'Snow grains'],
  80: ['🌦️', 'Showers'], 81: ['🌧️', 'Showers'], 82: ['⛈️', 'Heavy showers'], 85: ['🌨️', 'Snow showers'], 86: ['🌨️', 'Snow showers'],
  95: ['⛈️', 'Thunderstorm'], 96: ['⛈️', 'Thunderstorm'], 99: ['⛈️', 'Thunderstorm'],
};
const code = (c, day = 1) => { const v = CODES[c] || ['🌡️', '']; return day || c > 2 ? v : ['🌙', v[1]]; };

export function render(el, { config, data, h }) {
  if (!data?.current) return;
  const c = data.current;
  const u = data.current_units || {};
  const [ico, desc] = code(c.weather_code, c.is_day);
  el.append(
    h('div', { class: 'wx-now' },
      h('div', { class: 'wx-ico' }, ico),
      h('div', {},
        h('div', { class: 'wx-temp' }, `${Math.round(c.temperature_2m)}${u.temperature_2m || '°'}`),
        h('div', { class: 'wx-desc' }, `${desc}${config.label ? ' · ' + config.label : ''}`),
        h('div', { class: 'wx-meta' }, `Feels ${Math.round(c.apparent_temperature)}° · 💧${c.relative_humidity_2m}% · 💨${Math.round(c.wind_speed_10m)} ${u.wind_speed_10m || ''}`),
      ),
    ),
  );
  const days = Number(config.days ?? 4);
  if (days > 0 && data.daily) {
    const d = data.daily;
    el.append(h('div', { class: 'wx-days' }, d.time.slice(1, days + 1).map((t, i) =>
      h('div', { class: 'wx-day' },
        h('div', { class: 'wx-dname' }, new Date(t + 'T12:00').toLocaleDateString([], { weekday: 'short' })),
        h('div', {}, code(d.weather_code[i + 1])[0]),
        h('div', { class: 'wx-range' }, `${Math.round(d.temperature_2m_max[i + 1])}° / ${Math.round(d.temperature_2m_min[i + 1])}°`),
      ))));
  }
}
