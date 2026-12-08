// Resource usage of the machine Portico runs on. (In Docker this is the host kernel's CPU/RAM.)
import os from 'node:os';
import fs from 'node:fs';

let prev = null;
function cpuPercent() {
  const t = os.cpus().reduce((acc, c) => {
    for (const [k, v] of Object.entries(c.times)) acc[k] = (acc[k] || 0) + v;
    return acc;
  }, {});
  const total = Object.values(t).reduce((a, b) => a + b, 0);
  const cur = { idle: t.idle, total };
  const p = prev;
  prev = cur;
  if (!p || cur.total === p.total) return null;
  return Math.max(0, Math.min(100, 100 * (1 - (cur.idle - p.idle) / (cur.total - p.total))));
}

export default {
  type: 'host-stats',
  name: 'Server Resources',
  icon: '🖥️',
  description: 'CPU, memory, disk and uptime of the server Portico runs on.',
  defaultSize: { w: 3, h: 3 },
  refresh: 10,
  schema: [
    { key: 'diskPath', label: 'Disk path to measure', type: 'text', default: '/', placeholder: '/' },
    { key: 'refresh', label: 'Refresh every (seconds)', type: 'number', default: 10, min: 5 },
  ],
  async fetch(config) {
    let disk = null;
    try {
      const s = fs.statfsSync(config.diskPath || '/');
      disk = { total: s.blocks * s.bsize, free: s.bavail * s.bsize };
    } catch {}
    let cpu = cpuPercent();
    if (cpu === null) {
      await new Promise((r) => setTimeout(r, 250));
      cpu = cpuPercent();
    }
    return {
      hostname: os.hostname(),
      cpu,
      cores: os.cpus().length,
      load: os.loadavg(),
      mem: { total: os.totalmem(), free: os.freemem() },
      disk,
      uptime: os.uptime(),
    };
  },
};
