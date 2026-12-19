// The six basalt columns around the start button, each made of small cells.
// Modelled on the animations of Basalt's own page (serve/web/app.js, MIT,
// Copyright (c) 2026 Jesús Gulfo): a light band over cool stone, a sweep while
// the model reads, sparks and ripples while it writes.

// Box of the drawing in the units of the Basalt mark; style.css uses the same ratio.
const BOX = { x: 9, y: 10, w: 46, h: 44 };
const CENTRES = [[39.79, 18.5], [47.59, 32], [39.79, 45.5], [24.21, 45.5], [16.41, 32], [24.21, 18.5]];
const STONE = [[44, 53, 62], [58, 69, 80], [44, 53, 62], [58, 69, 80], [44, 53, 62], [70, 83, 95]];
const WARM = [78, 47, 37]; // running, while the engine has not said where the experts are
export const TIERS = { vram: [166, 70, 38], ram: [72, 86, 99], ssd: [46, 118, 163] };
const TIER_OF = [TIERS.vram, TIERS.vram, TIERS.ram, TIERS.ssd]; // the engine's numbers; 1 is another card
const HEAT = [[0, [42, 51, 60]], [0.3, [90, 42, 30]], [0.48, [184, 64, 26]], [0.64, [242, 102, 43]], [0.82, [255, 181, 71]], [1, [255, 241, 214]]];
const RINGS = 5; // 91 cells a column
const SIZE = 0.82; // cell radius in mark units

const mix = (a, b, f) => a.map((v, i) => v + (b[i] - v) * f);
const rgb = (c) => `rgb(${c.map(Math.round).join(",")})`;
function heatAt(t) {
  const i = Math.max(1, HEAT.findIndex((s) => s[0] >= Math.min(1, t)));
  const [a, b] = [HEAT[i - 1], HEAT[i]];
  return mix(a[1], b[1], (t - a[0]) / (b[0] - a[0]));
}
const noise = (i) => { const v = Math.sin(i * 127.1) * 43758.5453; return v - Math.floor(v); };

const cells = [];
CENTRES.forEach(([cx, cy], col) => {
  for (let q = -RINGS; q <= RINGS; q++) {
    for (let r = Math.max(-RINGS, -q - RINGS); r <= Math.min(RINGS, -q + RINGS); r++) {
      cells.push({ col, x: cx - BOX.x + 1.5 * SIZE * q, y: cy - BOX.y + Math.sqrt(3) * SIZE * (r + q / 2), heat: 0, spark: 0 });
    }
  }
});
cells.sort((a, b) => a.y - b.y || a.x - b.x); // the engine's map runs through the layers, top to bottom
cells.forEach((c, i) => { c.n = noise(i + 1); c.stone = mix(STONE[c.col], [26, 32, 37], c.n * 0.3); c.warm = mix(WARM, [44, 30, 26], c.n * 0.5); c.home = c.warm; });

// Colours each cell by where its experts are held: from the engine's map, or as
// shares of the field, top to bottom, for models without one.
let placeKey = "";
function place(tier, split) {
  const total = split ? split.vram + split.ram + split.ssd : 0;
  const key = tier?.length ? tier.join("") : total ? `${split.vram}/${split.ram}/${split.ssd}` : "";
  if (key === placeKey) return;
  placeKey = key;
  cells.forEach((c, i) => {
    let col = null;
    if (tier?.length) col = TIER_OF[tier[Math.floor(i * tier.length / cells.length)]] || TIERS.ram;
    else if (total) { const at = (i + 0.5) / cells.length * total; col = at < split.vram ? TIERS.vram : at < split.vram + split.ram ? TIERS.ram : TIERS.ssd; }
    c.home = col ? mix(col, [20, 24, 28], 0.12 + c.n * 0.28) : mix(WARM, [44, 30, 26], c.n * 0.5);
  });
}

const reduced = matchMedia("(prefers-reduced-motion: reduce)");
let paused = localStorage.getItem("fieldPaused") === "1";
const still = () => paused || reduced.matches;
export const fieldPaused = () => paused;
export const fieldReduced = () => reduced.matches; // Windows itself asks for no motion
export function pauseField(on) {
  paused = on;
  localStorage.setItem("fieldPaused", on ? "1" : "0");
  clearTimeout(timer);
  loop();
}
let want = { mode: "idle", fraction: 0, speed: 0, routed: null };
let rates = null, rateSum = 0; // per cell, from the engine's map
let warm = 0, sweep = 0, ripples = [], last = 0, timer = 0;

// mode: idle | progress | wait | read | write
export function setField(next) {
  if (next.mode === "wait" || next.mode === "read" || next.mode === "write") place(next.tier, next.split);
  if (next.routed !== want.routed) {
    rates = null;
    const src = next.routed;
    if (src?.length) {
      const raw = cells.map((_, i) => Math.max(0, src[Math.floor(i * src.length / cells.length)] || 0));
      const sorted = [...raw].sort((a, b) => a - b);
      const low = sorted[Math.floor(sorted.length * 0.3)], high = sorted[Math.floor(sorted.length * 0.97)];
      rateSum = raw.reduce((a, b) => a + b, 0);
      // a cell glows for being busier than most, not for being used at all
      if (rateSum > 0) rates = raw.map((v) => ({ v, t: Math.min(1, Math.max(0, v - low) / Math.max(1, high - low)) }));
    }
  }
  const changed = next.mode !== want.mode;
  want = next;
  if (changed) { clearTimeout(timer); loop(); }
}

function step(dt, t) {
  const { mode, fraction, speed } = want;
  const on = mode === "wait" || mode === "read" || mode === "write";
  warm += ((on ? 1 : 0) - warm) * (1 - Math.exp(-dt / 0.5));
  if (mode === "read") sweep = (sweep + dt / 2) % 1.15;
  const perSecond = Math.min(70, Math.max(20, speed)); // sparks over the whole field
  for (const [i, c] of cells.entries()) {
    let target = 0, spark = 0;
    if (mode === "progress") target = 1 - c.y / BOX.h < 0.03 + fraction * 0.94 ? 0.42 + 0.14 * Math.sin(t * 2 + c.n * 6.3) : 0;
    else if (mode === "read") { const d = sweep - c.y / BOX.h; target = d >= 0 && d < 0.09 ? 0.9 : 0; }
    else if (mode === "write") {
      target = rates ? rates[i].t * 0.8 : 0;
      spark = rates ? rates[i].v / rateSum * perSecond : perSecond / cells.length;
    } else spark = mode === "idle" ? 0.35 / cells.length : 0.8 / cells.length; // a rare flare while nothing happens
    c.warm = mix(c.warm, c.home, 1 - Math.exp(-dt / 0.6));
    const speedUp = mode === "read" ? 0.05 : 0.25, cool = mode === "read" ? 0.45 : 1.4;
    c.heat += (target - c.heat) * (1 - Math.exp(-dt / (target > c.heat ? speedUp : cool)));
    c.spark *= Math.exp(-dt / (mode === "write" ? 0.28 : 2.2));
    if (Math.random() < spark * dt) {
      c.spark = 1;
      if (mode === "write" && ripples.length < 10 && Math.random() < 0.14) ripples.push({ c, age: 0 });
    }
  }
  ripples = ripples.filter((r) => (r.age += dt / 0.9) < 1);
}

function hex(g, x, y, r) {
  g.beginPath();
  for (let k = 0; k < 6; k++) g.lineTo(x + Math.cos(Math.PI / 3 * k) * r, y + Math.sin(Math.PI / 3 * k) * r);
  g.closePath();
}

// Draws the current state; also right after the page was rebuilt, so nothing flickers.
export function paintField() {
  const cv = document.querySelector("#field");
  if (!cv?.clientWidth) return;
  const dpr = Math.min(2, devicePixelRatio || 1), w = Math.round(cv.clientWidth * dpr), h = Math.round(cv.clientHeight * dpr);
  if (cv.width !== w || cv.height !== h) { cv.width = w; cv.height = h; }
  // drawn by the CPU on purpose: the graphics card belongs to the model
  const g = cv.getContext("2d", { willReadFrequently: true });
  g.setTransform(w / BOX.w, 0, 0, h / BOX.h, 0, 0);
  g.clearRect(0, 0, BOX.w, BOX.h);
  const band = still() ? 30 : (performance.now() / 1000 / 14 % 1) * 150 - 30; // one crossing every 14 s
  for (const c of cells) {
    const d = c.x + c.y - band, light = Math.exp(-(d * d) / 160) * 0.45;
    let col = mix(mix(c.stone, [112, 126, 139], light), mix(c.warm, [190, 190, 190], light * 0.35), warm);
    const v = Math.min(1, Math.max(c.heat, c.spark * 0.9));
    if (v > 0.02) col = mix(col, heatAt(0.3 + 0.56 * Math.min(1, c.heat + c.spark * 0.45)), Math.min(1, v * 1.15));
    g.fillStyle = rgb(col);
    hex(g, c.x, c.y, SIZE * 0.92);
    g.fill();
  }
  g.lineWidth = 0.12;
  for (const r of ripples) {
    g.globalAlpha = 0.6 * (1 - r.age) ** 2;
    g.strokeStyle = rgb(heatAt(0.8));
    hex(g, r.c.x, r.c.y, SIZE * (1.1 + r.age * 2.6));
    g.stroke();
  }
  g.globalAlpha = 1;
}

function loop() {
  const now = performance.now(), dt = Math.min(0.2, (now - last) / 1000);
  last = now;
  if (still()) { // no motion: show where things stand
    warm = ["wait", "read", "write"].includes(want.mode) ? 1 : 0;
    for (const c of cells) {
      c.warm = c.home;
      c.spark = 0;
      c.heat = want.mode === "progress" ? (1 - c.y / BOX.h < want.fraction ? 0.45 : 0) : 0;
    }
    ripples = [];
    if (!document.hidden) paintField();
    timer = setTimeout(loop, 1000);
    return;
  }
  if (!document.hidden && document.querySelector("#field")) { step(dt, now / 1000); paintField(); }
  timer = setTimeout(loop, want.mode === "idle" || want.mode === "wait" ? 100 : 33);
}
