// Motion engine of the provider map. The water of the Keyzerra logo runs through
// it: a request sends water down the pipe to its provider, which swallows it
// gulp by gulp while it answers; when it is done the water flows back into the
// K. The disc of the K is a pump: every push leans and stretches it towards the
// provider it feeds. A provider that fails is left with a dripping, red end of
// pipe. One rAF loop draws it all, and only while something is moving; the water in the cards and the K is
// plain CSS (globals.css, "Provider map"), steered by --level.

const SVG = "http://www.w3.org/2000/svg";
const SAMPLES = 56;
const WAVE = 54; // px from one swell in a pipe to the next
const OUT_SECONDS = 0.95; // hub to provider
const BACK_SECONDS = 1.05;
const HOLD_SECONDS = 0.6; // a very short answer is still seen
const LEAK_AT = 0.76; // the leaking end of the pipe starts here
const HUB_IDLE = 0.34; // as high as the logo's water
const CARD_LEVEL = 0.38; // after the first gulp; the next ones add to it
const CARD_FULL = 0.62;
const GULP_EVERY = 0.95; // seconds between two gulps
const GULP_RUN = 0.8; // how long one travels down the pipe
const LEAK_LEVEL = 0.2;
const DROP = "M0 -8C1.6 -3.6 4 -1 4 2.4A4 4 0 1 1 -4 2.4C-4 -1 -1.6 -3.6 0 -8Z";
const MAX_DROPS = 48;
const GRAVITY = 420; // px/s²
// The disc of the K: a damped spring, held within these limits.
const PUMP_STIFF = 190;
const PUMP_DAMP = 11;
const PUMP_LEAN = 5; // px
const PUMP_STRETCH = 0.1;

const lerp = (a, b, t) => a + (b - a) * t;
const GULP = [
  { transform: "scale(1, 1)", easing: "cubic-bezier(.2,.7,.4,1)" },
  { transform: "scale(1.16, .88)", offset: 0.24, easing: "ease-in-out" },
  { transform: "scale(.93, 1.09)", offset: 0.52, easing: "ease-in-out" },
  { transform: "scale(1.04, .975)", offset: 0.77, easing: "ease-out" },
  { transform: "scale(1, 1)" },
];
const HOP = [0, -9, 0, -3, 0].map((y) => ({ translate: `0 ${y}px`, easing: "ease-in-out" }));
const SHAKE = [0, -9, 8, -6, 4, -2, 0].map((x) => ({ transform: `translateX(${x}px)` }));
const clamp01 = (v) => Math.min(1, Math.max(0, v));
const ease = (t) => (t < 0.5 ? 2 * t * t : 1 - (-2 * t + 2) ** 2 / 2);

function make(name, cls, parent) {
  const el = document.createElementNS(SVG, name);
  if (cls) el.setAttribute("class", cls);
  parent?.appendChild(el);
  return el;
}

// The center line of a pipe, as points with their normals.
function centerLine({ a, an, b, bn }) {
  const span = Math.hypot(b.x - a.x, b.y - a.y);
  const reach = span * 0.42;
  const p1 = { x: a.x + an.x * reach, y: a.y + an.y * reach };
  const p2 = { x: b.x + bn.x * reach, y: b.y + bn.y * reach };
  const points = [];
  let length = 0;
  for (let i = 0; i <= SAMPLES; i++) {
    const s = i / SAMPLES;
    const u = 1 - s;
    const x = u * u * u * a.x + 3 * u * u * s * p1.x + 3 * u * s * s * p2.x + s * s * s * b.x;
    const y = u * u * u * a.y + 3 * u * u * s * p1.y + 3 * u * s * s * p2.y + s * s * s * b.y;
    const dx = 3 * u * u * (p1.x - a.x) + 6 * u * s * (p2.x - p1.x) + 3 * s * s * (b.x - p2.x);
    const dy = 3 * u * u * (p1.y - a.y) + 6 * u * s * (p2.y - p1.y) + 3 * s * s * (b.y - p2.y);
    const len = Math.hypot(dx, dy) || 1;
    if (i) length += Math.hypot(x - points[i - 1].x, y - points[i - 1].y);
    points.push({ x, y, nx: -dy / len, ny: dx / len });
  }
  const f = (v) => v.toFixed(1);
  return { points, length, d: `M${f(a.x)} ${f(a.y)}C${f(p1.x)} ${f(p1.y)} ${f(p2.x)} ${f(p2.y)} ${f(b.x)} ${f(b.y)}` };
}

export default class TopologyEngine {
  constructor() {
    this.pipes = new Map();
    this.cards = new Map();
    this.wanted = new Map(); // last requested state per provider
    this.clock = 0;
    this.frame = 0;
    this.hub = null;
    this.drops = [];
    this.pump = this.restingPump();
    this.reduced = false;
  }

  // ---- wiring -------------------------------------------------------------
  mount(pipeRoot, dropRoot) {
    this.pipeRoot = pipeRoot;
    this.dropRoot = dropRoot;
    const query = window.matchMedia("(prefers-reduced-motion: reduce)");
    this.reduced = query.matches;
    const onChange = () => { this.reduced = query.matches; };
    query.addEventListener("change", onChange);
    this.unwatch = () => query.removeEventListener("change", onChange);
  }

  destroy() {
    cancelAnimationFrame(this.frame);
    this.frame = 0;
    this.unwatch?.();
    this.pipeRoot?.replaceChildren();
    this.dropRoot?.replaceChildren();
    this.drops = [];
    this.pipes.clear();
    this.pipeRoot = null;
    this.dropRoot = null;
  }

  registerHub(el) { this.hub = el; this.fillHub(); }
  registerCard(id, parts) {
    if (parts) this.cards.set(id, parts);
    else this.cards.delete(id);
  }

  setPipes(list) {
    this.pipeRoot.replaceChildren();
    this.pipes.clear();
    for (const def of list) {
      const root = make("g", `kzp ${def.thin ? "is-thin" : ""}`, this.pipeRoot);
      const line = centerLine(def);
      make("path", "kzp-wall", root).setAttribute("d", line.d);
      make("path", "kzp-bore", root).setAttribute("d", line.d);
      const water = make("path", "kzp-water", root);
      const leak = make("path", "kzp-leak", root);
      this.pipes.set(def.id, {
        ...def, ...line, root, water, leak, radius: def.thin ? 2.5 : 3,
        state: "idle",
        stage: "dry", // dry, out, flowing, back
        t: 0, // progress of out and back
        head: 0, // the water reaches from the hub to here
        leaking: 0, // 0..1, how much of the leaking end shows
        phase: 0, drift: 1, since: 0, startedAt: 0,
        gulps: [], nextGulp: 0, level: 0, nextDrop: 0,
      });
    }
    // States can arrive before the pipes are on screen.
    for (const [id, state] of this.wanted) this.setState(id, state);
  }

  // ---- events -------------------------------------------------------------
  setState(id, state) {
    this.wanted.set(id, state);
    const p = this.pipes.get(id);
    if (!p || p.state === state) return;
    p.state = state;
    if (state === "active") p.startedAt = performance.now();
    this.fillHub();
    if (this.reduced) { this.settle(p); return; }
    if (state === "error") p.nextDrop = this.clock + 0.7;

    if (state === "active" && p.stage !== "out" && p.stage !== "flowing") this.send(p);
    else if (state === "error") {
      if (p.stage !== "dry") this.drain(p);
      this.fillCard(id, LEAK_LEVEL);
      this.cards.get(id)?.el.animate(SHAKE, { duration: 520, easing: "ease-out" });
    } else if (state === "idle") {
      if (p.stage === "dry" || p.stage === "back") this.fillCard(id, 0);
      // Water on its way out arrives first; flowing() then sends it back.
    }
    this.wake();
  }

  // Without motion the map just shows the state.
  settle(p) {
    p.stage = p.state === "active" ? "flowing" : "dry";
    p.head = p.state === "active" ? 1 : 0;
    p.leaking = p.state === "error" ? 1 : 0;
    this.fillCard(p.id, p.state === "active" ? CARD_LEVEL : p.state === "error" ? LEAK_LEVEL : 0);
    this.draw(p);
  }

  send(p) {
    // Caught on its way back, the water turns around where it is.
    p.t = p.stage === "back" ? p.head : 0;
    p.stage = "out";
    p.drift = 1;
    this.push(p, 1);
  }

  drain(p) {
    p.t = 1 - p.head;
    p.stage = "back";
    p.gulps = [];
    if (p.state !== "error") this.fillCard(p.id, 0);
  }

  fillCard(id, level) { this.cards.get(id)?.el.style.setProperty("--level", level); }

  // The busier the router, the fuller the K.
  fillHub() {
    let busy = 0;
    for (const p of this.pipes.values()) if (p.state === "active") busy++;
    const level = busy ? Math.min(1, 0.6 + busy * 0.1) : HUB_IDLE;
    this.hub?.style.setProperty("--level", level);
  }

  // The box bulges as the water goes down, and stands a little fuller after it.
  swallow(p) {
    const el = this.cards.get(p.id)?.el;
    el?.animate(GULP, { duration: 620 });
    el?.querySelector(".kz-node-icon")?.animate(HOP, { duration: 620 });
    p.level = Math.min(CARD_FULL, p.level ? p.level + 0.05 : CARD_LEVEL);
    this.fillCard(p.id, p.level);
  }

  // ---- the pump -------------------------------------------------------------
  // x, y: lean. grow: size. sx, sy: stretch along and across the pipe (as a
  // symmetric matrix, so any direction works). v*: their speeds.
  restingPump() { return { x: 0, y: 0, grow: 0, sx: 0, sy: 0, vx: 0, vy: 0, vgrow: 0, vsx: 0, vsy: 0 }; }

  // way 1 pushes water out to this provider, -1 takes it back.
  push(p, way) {
    const angle = Math.atan2(p.a.y, p.a.x);
    const pump = this.pump;
    pump.vx += Math.cos(angle) * 90 * way;
    pump.vy += Math.sin(angle) * 90 * way;
    pump.vsx += Math.cos(2 * angle) * 1.5;
    pump.vsy += Math.sin(2 * angle) * 1.5;
    pump.vgrow += way > 0 ? -0.5 : 1.3; // squeezed empty, or filled up
  }

  stepPump(dt) {
    const pump = this.pump;
    let energy = 0;
    for (const [key, limit] of [["x", PUMP_LEAN], ["y", PUMP_LEAN], ["grow", PUMP_STRETCH], ["sx", PUMP_STRETCH], ["sy", PUMP_STRETCH]]) {
      const v = `v${key}`;
      pump[v] += (-PUMP_STIFF * pump[key] - PUMP_DAMP * pump[v]) * dt;
      pump[key] += pump[v] * dt;
      if (Math.abs(pump[key]) > limit) { pump[key] = Math.sign(pump[key]) * limit; pump[v] = 0; }
      energy += (Math.abs(pump[key]) + Math.abs(pump[v]) / 14) / limit;
    }
    this.pumping = energy > 0.02;
    if (!this.pumping) this.pump = this.restingPump();
    if (!this.hub) return;
    const f = (n) => n.toFixed(4);
    this.hub.style.transform = this.pumping
      ? `matrix(${f(1 + pump.grow + pump.sx)}, ${f(pump.sy)}, ${f(pump.sy)}, ${f(1 + pump.grow - pump.sx)}, ${f(pump.x)}, ${f(pump.y)})`
      : "";
  }

  // ---- drops ----------------------------------------------------------------
  // A drop swells for `hang` seconds where it is, then falls.
  drop({ x, y, vx = 0, vy = 0, hang = 0, size = 1, life = 0.75, tone }) {
    if (!this.dropRoot || this.drops.length >= MAX_DROPS) return;
    const el = make("path", `kzp-drop ${tone}`, this.dropRoot);
    el.setAttribute("d", DROP);
    el.setAttribute("opacity", 0);
    this.drops.push({ el, x, y, vx, vy, hang, size, life, age: 0 });
  }

  leakDrop(p) {
    const q = p.points[Math.round(lerp(LEAK_AT, 1, 0.3) * SAMPLES)];
    this.drop({ x: q.x, y: q.y + p.radius + 3, hang: 0.4, size: 1.15, life: 0.8, tone: "is-leak" });
  }

  // The first water hits the box and splashes back over the mouth of the pipe.
  splash(p) {
    for (let i = 0; i < 5; i++) {
      const side = (i - 2) * 38 + (Math.random() - 0.5) * 24;
      this.drop({
        x: p.b.x, y: p.b.y, tone: "is-water",
        vx: p.bn.x * 60 - p.bn.y * side, vy: p.bn.y * 60 + p.bn.x * side - 90,
        size: 0.7 + Math.random() * 0.4, life: 0.5 + Math.random() * 0.2,
      });
    }
  }

  stepDrops(dt) {
    this.drops = this.drops.filter((d) => {
      d.age += dt;
      const fall = d.age - d.hang;
      if (fall >= d.life) { d.el.remove(); return false; }
      let scale = d.size;
      if (fall > 0) {
        d.vy += GRAVITY * dt;
        d.x += d.vx * dt;
        d.y += d.vy * dt;
      } else scale *= ease(d.age / d.hang);
      // The point of a drop trails behind it.
      const turn = d.vx || d.vy ? (Math.atan2(d.vy, d.vx) * 180) / Math.PI - 90 : 0;
      d.el.setAttribute("transform", `translate(${d.x.toFixed(1)} ${d.y.toFixed(1)}) rotate(${turn.toFixed(0)}) scale(${scale.toFixed(2)})`);
      d.el.setAttribute("opacity", clamp01((d.life - Math.max(0, fall)) / 0.25).toFixed(2));
      return true;
    });
  }

  // ---- loop ---------------------------------------------------------------
  wake() {
    if (this.frame || !this.pipeRoot) return;
    let last = performance.now();
    const loop = (now) => {
      const dt = Math.min(0.05, Math.max(0.001, (now - last) / 1000));
      last = now;
      this.step(dt);
      this.frame = this.isMoving() ? requestAnimationFrame(loop) : 0;
    };
    this.frame = requestAnimationFrame(loop);
  }

  isStill(p) {
    return p.stage === "dry" && (p.state === "idle" ? p.leaking === 0 : p.state === "error" && p.leaking === 1);
  }

  isMoving() {
    if (this.pumping || this.drops.length) return true;
    for (const p of this.pipes.values()) if (p.state === "error" || !this.isStill(p)) return true;
    return false;
  }

  step(dt) {
    this.clock += dt;
    for (const p of this.pipes.values()) {
      if (!this.isStill(p)) {
        this.stepPipe(p, dt);
        this.draw(p);
      }
      if (p.state === "error" && this.clock >= p.nextDrop) {
        p.nextDrop = this.clock + 0.9 + Math.random() * 0.5;
        this.leakDrop(p);
      }
      const time = this.cards.get(p.id)?.time;
      const text = p.state === "active" ? `${((performance.now() - p.startedAt) / 1000).toFixed(1)}s` : "";
      if (time && time.textContent !== text) time.textContent = text;
    }
    this.stepPump(dt);
    this.stepDrops(dt);
  }

  stepPipe(p, dt) {
    p.phase += dt * 5.2 * p.drift;
    if (p.stage === "out") {
      p.t = Math.min(1, p.t + dt / OUT_SECONDS);
      p.head = ease(p.t);
      if (p.t === 1) {
        p.stage = "flowing";
        p.since = this.clock;
        p.level = 0;
        p.nextGulp = this.clock + 0.25;
        this.swallow(p);
        this.splash(p);
      }
    } else if (p.stage === "flowing") {
      if (this.clock >= p.nextGulp && p.state === "active") {
        p.nextGulp = this.clock + GULP_EVERY;
        p.gulps.push(0);
        this.push(p, 1);
      }
      p.gulps = p.gulps.map((g) => g + dt / GULP_RUN).filter((g) => {
        if (g < 1) return true;
        this.swallow(p);
        return false;
      });
      if (p.state !== "active" && this.clock - p.since > HOLD_SECONDS) this.drain(p);
    } else if (p.stage === "back") {
      p.drift = Math.max(-1, p.drift - dt * 4);
      p.t = Math.min(1, p.t + dt / BACK_SECONDS);
      p.head = 1 - ease(p.t);
      if (p.t === 1) {
        p.stage = "dry";
        p.head = 0;
        // The K takes its water back.
        if (p.state !== "error") this.push(p, -1);
      }
    }

    const leak = p.state === "error" ? 1 : 0;
    p.leaking = leak ? Math.min(1, p.leaking + dt / 0.6) : Math.max(0, p.leaking - dt / 0.5);
  }

  // Water between two points of a pipe: swells travel along it, and an open end
  // is rounded off like a drop.
  ribbon(p, from, to) {
    if (to - from < 0.004) return "";
    const steps = Math.max(3, Math.ceil((to - from) * SAMPLES));
    let left = "";
    let right = "";
    for (let i = 0; i <= steps; i++) {
      const s = lerp(from, to, i / steps);
      const f = s * SAMPLES;
      const k = Math.min(SAMPLES - 1, Math.floor(f));
      const q = p.points[k];
      const n = p.points[k + 1];
      const x = lerp(q.x, n.x, f - k);
      const y = lerp(q.y, n.y, f - k);
      const nx = lerp(q.nx, n.nx, f - k);
      const ny = lerp(q.ny, n.ny, f - k);
      const swell = this.reduced ? 1 : 0.72 + 0.28 * Math.sin((2 * Math.PI * s * p.length) / WAVE - p.phase);
      let r = p.radius * swell;
      // A gulp on its way: the pipe bulges around it like a throat.
      for (const g of p.gulps) r += p.radius * 1.2 * Math.exp(-(((s - ease(g)) * p.length / 30) ** 2));
      if (to < 1) r *= Math.sqrt(clamp01(((to - s) * p.length) / 14));
      if (from > 0) r *= Math.sqrt(clamp01(((s - from) * p.length) / 14));
      left += `${i ? "L" : "M"}${(x + nx * r).toFixed(1)} ${(y + ny * r).toFixed(1)}`;
      right = `L${(x - nx * r).toFixed(1)} ${(y - ny * r).toFixed(1)}${right}`;
    }
    return `${left}${right}Z`;
  }

  draw(p) {
    p.water.setAttribute("d", this.ribbon(p, 0, p.head));
    p.leak.setAttribute("d", this.ribbon(p, lerp(1, LEAK_AT, ease(p.leaking)), 1));
  }
}
