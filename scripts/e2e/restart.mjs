// Zero-loss restart, seen from the browser.
//
// 1. Open the dashboard on sensor-001 and let it collect live readings.
// 2. Stop the backend container for DOWN_SECONDS while the sensors keep publishing.
// 3. Start it again.
// 4. Check that the browser reconnected by itself and that sensor-001's series in the
//    browser has no gap longer than one publish interval across the outage.
//
// Usage (stack running via `make up`):  cd scripts/e2e && npm install && node restart.mjs
import { execSync } from "node:child_process";
import puppeteer from "puppeteer-core";

const WEB = process.env.WEB ?? "http://localhost:8080";
const DOWN = Number(process.env.DOWN_SECONDS ?? 25);
const CHROME = process.env.CHROME_PATH ?? "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const sleep = (s) => new Promise((r) => setTimeout(r, s * 1000));
const compose = (args) => execSync(`docker compose ${args}`, { cwd: new URL("../..", import.meta.url), stdio: "pipe" });

const browser = await puppeteer.launch({ executablePath: CHROME, headless: true, args: ["--use-angle=swiftshader", "--enable-unsafe-swiftshader"] });
const page = await browser.newPage();
const errors = [];
page.on("pageerror", (e) => errors.push(e.message));
await page.goto(`${WEB}/?device=sensor-001`, { waitUntil: "domcontentloaded" });
await page.waitForSelector(".marker", { timeout: 30_000 });

const state = () =>
  page.evaluate(() => {
    const s = window.__store.getState();
    const pts = s.series["sensor-001"] ?? [];
    const start = pts.length ? pts[0].ts : 0;
    let maxGap = 0;
    for (let i = 1; i < pts.length; i++) maxGap = Math.max(maxGap, pts[i].ts - pts[i - 1].ts);
    return { conn: s.conn, points: pts.length, maxGapS: maxGap / 1000, start, last: pts.at(-1)?.ts ?? 0 };
  });

await sleep(12);
const before = await state();
console.log("before outage:", before);

const t0 = Date.now();
compose("stop backend");
console.log(`backend stopped, waiting ${DOWN}s`);
await sleep(DOWN);
const during = await state();
console.log("during outage:", during);
compose("start backend");
console.log("backend started");
await sleep(20);
const after = await state();
console.log("after restart:", after);

// Only judge the window around the outage (history from before the test may have older gaps).
const gapAround = await page.evaluate((from) => {
  const pts = window.__store.getState().series["sensor-001"].filter((p) => p.ts >= from);
  let g = 0;
  for (let i = 1; i < pts.length; i++) g = Math.max(g, pts[i].ts - pts[i - 1].ts);
  return { n: pts.length, maxGapS: g / 1000 };
}, t0 - 15_000);
await browser.close();

const ok = during.conn === "reconnecting" && after.conn === "live" && gapAround.maxGapS <= 6.5 && errors.length === 0;
console.log({ outageWindow: gapAround, pageErrors: errors });
console.log(ok ? "PASS: browser reconnected and the outage left no gap" : "FAIL");
process.exit(ok ? 0 : 1);
