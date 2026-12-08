// Uses Open-Meteo (free, no API key).
export default {
  type: 'weather',
  name: 'Weather',
  icon: '⛅',
  description: 'Current conditions and a short forecast (Open-Meteo, no API key needed).',
  defaultSize: { w: 3, h: 3 },
  refresh: 900,
  schema: [
    { key: 'label', label: 'Location name', type: 'text', placeholder: 'Home' },
    { key: 'latitude', label: 'Latitude', type: 'number', required: true, step: 'any', placeholder: '40.71' },
    { key: 'longitude', label: 'Longitude', type: 'number', required: true, step: 'any', placeholder: '-74.00' },
    { key: 'units', label: 'Units', type: 'select', default: 'imperial', options: [['imperial', '°F, mph'], ['metric', '°C, km/h']] },
    { key: 'days', label: 'Forecast days', type: 'number', default: 4, min: 0, max: 7 },
  ],
  async fetch(c, { http }) {
    if (c.latitude === undefined || c.latitude === '' || c.longitude === undefined || c.longitude === '') throw new Error('Set latitude and longitude');
    const u = new URL('https://api.open-meteo.com/v1/forecast');
    u.search = new URLSearchParams({
      latitude: c.latitude, longitude: c.longitude, timezone: 'auto', forecast_days: String(Math.min(7, Math.max(1, Number(c.days ?? 4) + 1))),
      current: 'temperature_2m,apparent_temperature,relative_humidity_2m,weather_code,wind_speed_10m,is_day',
      daily: 'weather_code,temperature_2m_max,temperature_2m_min',
      ...(c.units !== 'metric' ? { temperature_unit: 'fahrenheit', wind_speed_unit: 'mph' } : {}),
    });
    const r = await http.request(u.toString());
    if (!r.ok || !r.json) throw new Error(`Weather service error (HTTP ${r.status})`);
    return r.json;
  },
};
