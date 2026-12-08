export default {
  type: 'clock',
  name: 'Clock',
  icon: '🕒',
  description: 'Current time and date, optionally in another time zone.',
  defaultSize: { w: 3, h: 2 },
  schema: [
    { key: 'timezone', label: 'Time zone', type: 'text', placeholder: 'Blank = your browser. e.g. America/Chicago, Europe/London' },
    { key: 'hour12', label: '12-hour clock', type: 'checkbox', default: true },
    { key: 'showSeconds', label: 'Show seconds', type: 'checkbox', default: false },
    { key: 'showDate', label: 'Show date', type: 'checkbox', default: true },
  ],
};
