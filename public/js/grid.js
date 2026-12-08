// Free-form grid layout with drag-to-move and drag-to-resize (edit mode only).
// Items: { id, x, y, w, h, el, minW, minH }. Positions are in grid cells.

export function place(it) {
  it.el.style.gridColumn = `${it.x + 1} / span ${it.w}`;
  it.el.style.gridRow = `${it.y + 1} / span ${it.h}`;
  it.el.style.setProperty('--h', it.h);
  it.el.style.order = String(it.y * 1000 + it.x);
}

const overlap = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

// Places `moved` where requested and pushes anything it overlaps further down.
export function resolve(items, moved) {
  const out = [{ ...moved }];
  const others = items.filter((i) => i.id !== moved.id).map((i) => ({ ...i })).sort((a, b) => a.y - b.y || a.x - b.x);
  for (const it of others) {
    while (out.some((p) => overlap(p, it))) it.y++;
    out.push(it);
  }
  return out;
}

// First free spot for a new item of size w×h.
export function findSpot(items, w, h, cols) {
  for (let y = 0; y < 1000; y++)
    for (let x = 0; x + w <= cols; x++) if (!items.some((i) => overlap(i, { x, y, w, h }))) return { x, y };
  return { x: 0, y: 0 };
}

export function attachGrid(gridEl, { getItems, cols, onChange }) {
  let filler = null;
  const updateFiller = () => {
    if (!gridEl.classList.contains('editing-grid')) return filler?.remove();
    const maxY = Math.max(0, ...getItems().map((i) => i.y + i.h));
    filler ??= document.createElement('div');
    filler.className = 'grid-filler';
    filler.style.gridColumn = '1 / span 1';
    filler.style.gridRow = `${maxY + 1} / span 4`;
    if (!filler.isConnected) gridEl.append(filler);
  };

  const metrics = () => {
    const cs = getComputedStyle(gridEl);
    const gap = parseFloat(cs.columnGap) || 0;
    const rowH = parseFloat(cs.gridAutoRows) || 80;
    const width = gridEl.clientWidth;
    return { colStep: (width + gap) / cols, rowStep: rowH + gap };
  };

  gridEl.addEventListener('pointerdown', (e) => {
    if (!gridEl.classList.contains('editing-grid') || window.innerWidth <= 720 || e.button !== 0) return;
    const wEl = e.target.closest('.widget');
    if (!wEl || e.target.closest('button, a, input, select, textarea')) return;
    const items = getItems();
    const item = items.find((i) => i.el === wEl);
    if (!item) return;
    const resizing = !!e.target.closest('.resize-handle');
    e.preventDefault();
    const { colStep, rowStep } = metrics();
    const start = { px: e.clientX, py: e.clientY };
    const base = items.map((i) => ({ ...i }));
    const orig = { ...item };
    let current = base;
    let ghost = null;
    wEl.setPointerCapture(e.pointerId);
    wEl.classList.add('dragging');
    if (!resizing) {
      ghost = document.createElement('div');
      ghost.className = 'grid-ghost';
      gridEl.append(ghost);
    }

    const move = (ev) => {
      const dx = ev.clientX - start.px;
      const dy = ev.clientY - start.py;
      const target = { ...orig };
      if (resizing) {
        target.w = Math.max(orig.minW || 1, Math.min(cols - orig.x, orig.w + Math.round(dx / colStep)));
        target.h = Math.max(orig.minH || 1, orig.h + Math.round(dy / rowStep));
      } else {
        target.x = Math.max(0, Math.min(cols - orig.w, orig.x + Math.round(dx / colStep)));
        target.y = Math.max(0, orig.y + Math.round(dy / rowStep));
        wEl.style.transform = `translate(${dx}px, ${dy}px)`;
      }
      current = resolve(base, target);
      for (const c of current) {
        const live = items.find((i) => i.id === c.id);
        Object.assign(live, { x: c.x, y: c.y, w: c.w, h: c.h });
        if (live.el !== wEl || resizing) place(live);
      }
      if (ghost) Object.assign(ghost.style, { gridColumn: `${target.x + 1} / span ${target.w}`, gridRow: `${target.y + 1} / span ${target.h}` });
      updateFiller();
    };
    const up = () => {
      wEl.removeEventListener('pointermove', move);
      wEl.removeEventListener('pointerup', up);
      wEl.removeEventListener('pointercancel', up);
      wEl.classList.remove('dragging');
      wEl.style.transform = '';
      ghost?.remove();
      place(item);
      updateFiller();
      const changed = items.filter((i) => {
        const b = base.find((x) => x.id === i.id);
        return b.x !== i.x || b.y !== i.y || b.w !== i.w || b.h !== i.h;
      });
      if (changed.length) onChange(changed);
    };
    wEl.addEventListener('pointermove', move);
    wEl.addEventListener('pointerup', up);
    wEl.addEventListener('pointercancel', up);
  });

  return {
    setEditing(on) {
      gridEl.classList.toggle('editing-grid', on);
      updateFiller();
    },
    refresh: updateFiller,
  };
}
