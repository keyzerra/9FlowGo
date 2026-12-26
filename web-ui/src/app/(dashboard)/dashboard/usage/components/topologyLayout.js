// Geometry of the provider map: where each provider sits and how its pipe runs
// from the hub. Coordinates are centers, with the hub at 0,0.

export const HUB_RADIUS = 42; // well under the 56px disc, which shrinks and leans as it pumps
export const CARD = { w: 192, h: 62 };
export const POD = 76;

// Above this many providers the cards shrink to icon pods on rings. The rings
// are close to round, so they fill the map beside the recent requests.
const MAX_CARDS = 10;
export const isCrowded = (count) => count > MAX_CARDS;

function cardLayout(count) {
  const rx = Math.max(280, (228 * count) / (2 * Math.PI));
  const ry = Math.max(172, rx * 0.62);
  // Even counts start half a step off the vertical, so pipes get room to bend.
  const start = count === 1 ? 0 : count === 2 ? Math.PI : -Math.PI / 2 + (count % 2 === 0 ? Math.PI / count : 0);
  return Array.from({ length: count }, (_, i) => {
    const angle = start + (2 * Math.PI * i) / count;
    const x = rx * Math.cos(angle);
    const y = ry * Math.sin(angle);
    const len = Math.hypot(x, y);
    const bn = Math.abs(x) > CARD.w * 0.75 ? { x: -Math.sign(x), y: 0 } : { x: 0, y: -Math.sign(y) };
    return {
      x, y, bn,
      an: { x: x / len, y: y / len },
      b: { x: x + (bn.x * CARD.w) / 2, y: y + (bn.y * CARD.h) / 2 },
    };
  });
}

const PITCH = 126;
const ringSize = (k) => ({ rx: 270 + k * 165, ry: 215 + k * 145 });

// Points spaced evenly along the ellipse itself; even angles would bunch the
// pods up at its narrow ends.
function ellipsePoints(rx, ry, count, shift) {
  const steps = 720;
  const lengths = [0];
  const at = (i) => { const t = (2 * Math.PI * i) / steps - Math.PI / 2; return [rx * Math.cos(t), ry * Math.sin(t)]; };
  for (let i = 1; i <= steps; i++) {
    const [x0, y0] = at(i - 1);
    const [x1, y1] = at(i);
    lengths.push(lengths[i - 1] + Math.hypot(x1 - x0, y1 - y0));
  }
  const total = lengths[steps];
  let i = 0;
  return Array.from({ length: count }, (_, n) => {
    const target = ((n + shift) / count) * total;
    while (i < steps && lengths[i] < target) i++;
    const [x, y] = at(i);
    return { x, y };
  });
}

function ringCapacity(k) {
  const { rx, ry } = ringSize(k);
  const h = ((rx - ry) / (rx + ry)) ** 2;
  return Math.floor((Math.PI * (rx + ry) * (1 + (3 * h) / (10 + Math.sqrt(4 - 3 * h)))) / PITCH);
}

// Turn a ring until its pods look past the ones further in, so no pipe has to
// run underneath another provider.
function clearestRing(rx, ry, count, inner) {
  if (inner.length === 0) return ellipsePoints(rx, ry, count, 0.5);
  const blockers = inner.map((p) => Math.atan2(p.y, p.x));
  let best = null;
  let bestGap = -1;
  for (let i = 0; i < 24; i++) {
    const ring = ellipsePoints(rx, ry, count, i / 24);
    let gap = 0;
    for (const p of ring) {
      const dir = Math.atan2(p.y, p.x);
      // Near misses count most: 1/x-like penalty instead of the plain minimum.
      for (const b of blockers) gap -= 1 / (0.02 + Math.abs(Math.atan2(Math.sin(dir - b), Math.cos(dir - b)))) ** 2;
    }
    if (best === null || gap > bestGap) { best = ring; bestGap = gap; }
  }
  return best;
}

function podLayout(count) {
  const caps = [];
  for (let sum = 0; sum < count; sum += caps[caps.length - 1]) caps.push(ringCapacity(caps.length));
  const room = caps.reduce((a, b) => a + b, 0);
  // Every ring gets its share, so the outer one never looks half empty.
  let left = count;
  const points = [];
  caps.forEach((cap, k) => {
    const n = k === caps.length - 1 ? left : Math.min(cap, Math.round((count * cap) / room));
    left -= n;
    const { rx, ry } = ringSize(k);
    points.push(...clearestRing(rx, ry, n, points));
  });

  // Hub sockets are spread evenly around the rim in the order of the pods'
  // directions, which keeps the pipes fanned out instead of on top of each other.
  const order = points.map((p, i) => ({ i, dir: Math.atan2(p.y, p.x) })).sort((a, b) => a.dir - b.dir);
  const step = (2 * Math.PI) / count;
  let sin = 0;
  let cos = 0;
  order.forEach(({ dir }, n) => { sin += Math.sin(dir - n * step); cos += Math.cos(dir - n * step); });
  const offset = Math.atan2(sin, cos);
  const slots = [];
  order.forEach(({ i }, n) => { slots[i] = offset + n * step; });

  return points.map(({ x, y }, i) => {
    const len = Math.hypot(x, y);
    const bn = { x: -x / len, y: -y / len };
    return {
      x, y, bn,
      an: { x: Math.cos(slots[i]), y: Math.sin(slots[i]) },
      b: { x: x + bn.x * (POD / 2 + 3), y: y + bn.y * (POD / 2 + 3) },
    };
  });
}

// One entry per provider: center plus pipe { a, an, b, bn } where an/bn point
// out of the hub and out of the card.
export function layoutProviders(count) {
  const crowded = isCrowded(count);
  return (crowded ? podLayout(count) : cardLayout(count)).map((p) => ({
    position: { x: p.x, y: p.y },
    pipe: { a: { x: p.an.x * HUB_RADIUS, y: p.an.y * HUB_RADIUS }, an: p.an, b: p.b, bn: p.bn, thin: crowded },
  }));
}
