#!/usr/bin/env node
// Map renderer benchmark in real headless Chromium.
//
//   node scripts/perf/map_render_bench.mjs <base-url> [session-id] [--cpu=N] [--json]
//
// Point it at a THROWAWAY mudhost (never the live service): for example
// `make perf-map-render`, which generates a synthetic database with
// go/cmd/perf-fixture and serves it on a loopback port. Playwright is
// resolved from e2e/node_modules (run `npm ci` in e2e/ once).
//
// It mounts a map pane, then measures:
//   zone_cold   change of the zone <select> to the largest zone until the
//               first paint of that zone (fetch + JSON + setZone + paint)
//   zone_warm   switching back to a zone already in the pane's cache
//   pan         a 120-step mouse drag across the canvas
//   zoom        40 wheel steps
// For pan/zoom it reports the duration of each animation-frame callback (the
// renderer paints in one) and the long tasks (>50 ms) the page reported.
import { createRequire } from "node:module";

const require = createRequire(new URL("../../e2e/package.json", import.meta.url));
const { chromium } = require("@playwright/test");

const args = process.argv.slice(2);
const base = args.find((a) => !a.startsWith("--"));
const session = args.filter((a) => !a.startsWith("--"))[1] ?? "1";
const cpu = Number((args.find((a) => a.startsWith("--cpu=")) ?? "--cpu=1").slice(6));
const asJSON = args.includes("--json");
if (!base) {
  console.error("usage: map_render_bench.mjs <base-url> [session-id] [--cpu=N] [--json]");
  process.exit(2);
}
const host = new URL(base).hostname;
if (host !== "127.0.0.1" && host !== "localhost" && host !== "::1") {
  console.error("refusing a non-loopback target");
  process.exit(2);
}

function stats(values) {
  if (values.length === 0) return { n: 0 };
  const v = [...values].sort((a, b) => a - b);
  const q = (f) => v[Math.min(v.length - 1, Math.floor((v.length - 1) * f))];
  const mean = v.reduce((s, x) => s + x, 0) / v.length;
  const r = (x) => Math.round(x * 100) / 100;
  return { n: v.length, mean: r(mean), p50: r(q(0.5)), p95: r(q(0.95)), max: r(v[v.length - 1]) };
}

const browser = await chromium.launch({ headless: true });
const context = await browser.newContext({ viewport: { width: 1600, height: 1000 }, deviceScaleFactor: 1 });
await context.addInitScript(() => {
  localStorage.setItem("pane-layout", JSON.stringify({
    columns: [{ id: "col-perf", panes: [{ id: "pane-main", buffer: "main" }, { id: "pane-map", buffer: "~map" }], rowSizes: [30, 70] }],
    colSizes: [100],
  }));
  window.__rubymudMapProbe = {};
  window.__perf = { raf: [], longtasks: [], recording: false };
  const orig = window.requestAnimationFrame.bind(window);
  window.requestAnimationFrame = (cb) => orig((ts) => {
    const t0 = performance.now();
    try { cb(ts); } finally {
      if (window.__perf.recording) window.__perf.raf.push(performance.now() - t0);
    }
  });
  new PerformanceObserver((list) => {
    for (const e of list.getEntries()) if (window.__perf.recording) window.__perf.longtasks.push(e.duration);
  }).observe({ type: "longtask", buffered: false });
});
const page = await context.newPage();
const cdp = await context.newCDPSession(page);
await page.goto(`${base}/?session_id=${session}`);
const zoneSelect = page.locator(".map-pane__zone");
await zoneSelect.waitFor();
await page.waitForFunction(() => document.querySelectorAll(".map-pane__zone option").length > 1, null, { timeout: 30000 });
await page.waitForFunction(() => window.__rubymudMapProbe?.zone, null, { timeout: 30000 });
if (cpu > 1) await cdp.send("Emulation.setCPUThrottlingRate", { rate: cpu });

const zones = await page.$$eval(".map-pane__zone option", (opts) => opts.map((o) => {
  const m = /\((\d+)\)$/.exec(o.textContent ?? "");
  return { value: o.value, rooms: m ? Number(m[1]) : 0 };
}));
zones.sort((a, b) => b.rooms - a.rooms);
const largest = zones[0];
const other = zones.find((z) => z.value !== largest.value && z.value !== (zones.current ?? ""));
const startZone = await page.evaluate(() => window.__rubymudMapProbe.zone);
const second = zones.find((z) => z.value !== largest.value && z.value !== startZone) ?? other;

async function switchZone(value) {
  return page.evaluate(async (zone) => {
    const select = document.querySelector(".map-pane__zone");
    const t0 = performance.now();
    select.value = zone;
    select.dispatchEvent(new Event("change"));
    await new Promise((resolve) => {
      const check = () => (window.__rubymudMapProbe.zone === zone ? resolve() : requestAnimationFrame(check));
      requestAnimationFrame(check);
    });
    return performance.now() - t0;
  }, value);
}

const result = { url: base, cpu_throttle: cpu, largest_zone_rooms: largest.rooms, zones: zones.length };
// Cold: the largest zone has not been fetched by this pane yet (unless it was
// the start zone; then go elsewhere first so the cache miss is real).
if (startZone === largest.value) await switchZone(second.value);
result.zone_cold_ms = Math.round(await switchZone(largest.value) * 10) / 10;
const fetchTiming = await page.evaluate(() => {
  const e = performance.getEntriesByType("resource").filter((r) => r.name.includes("/api/rooms?")).pop();
  return e ? { duration: e.duration, bytes: e.encodedBodySize } : null;
});
result.zone_cold_fetch_ms = fetchTiming ? Math.round(fetchTiming.duration * 10) / 10 : null;
result.zone_payload_bytes = fetchTiming?.bytes ?? null;
await switchZone(second.value);
const warm = [];
for (let i = 0; i < 5; i++) {
  warm.push(await switchZone(largest.value));
  warm.push(await switchZone(second.value));
}
result.zone_warm_ms = stats(warm);
await switchZone(largest.value);
await page.waitForTimeout(300);

const box = await page.locator(".map-pane__canvas").boundingBox();
const cx = box.x + box.width / 2;
const cy = box.y + box.height / 2;

async function measure(fn) {
  await page.evaluate(() => { window.__perf.raf = []; window.__perf.longtasks = []; window.__perf.recording = true; });
  const t0 = Date.now();
  await fn();
  await page.waitForTimeout(200);
  const wall = Date.now() - t0;
  const data = await page.evaluate(() => { window.__perf.recording = false; return { raf: window.__perf.raf, longtasks: window.__perf.longtasks }; });
  return { frame_ms: stats(data.raf), long_tasks: data.longtasks.length, long_task_max_ms: Math.round(Math.max(0, ...data.longtasks)), wall_ms: wall };
}

result.pan = await measure(async () => {
  await page.mouse.move(cx, cy);
  await page.mouse.down();
  for (let i = 0; i < 120; i++) {
    const a = (i / 120) * Math.PI * 4;
    await page.mouse.move(cx + Math.cos(a) * 200, cy + Math.sin(a) * 150);
  }
  await page.mouse.up();
});
result.zoom = await measure(async () => {
  await page.mouse.move(cx, cy);
  for (let i = 0; i < 40; i++) {
    await page.mouse.wheel(0, i < 20 ? -120 : 120);
  }
});

await browser.close();
if (asJSON) {
  console.log(JSON.stringify(result));
} else {
  console.log(JSON.stringify(result, null, 2));
}
