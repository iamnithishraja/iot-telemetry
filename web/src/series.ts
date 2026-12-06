import type { Point } from "./types";

/** The dashboard keeps exactly one rolling hour per device. */
export const WINDOW_MS = 60 * 60 * 1000;

/** A gap longer than this is drawn as a break in the line instead of a straight join. */
export const GAP_MS = 15_000;

/**
 * Merge new points into a sorted series.
 *
 * - Points can arrive out of order (a late MQTT delivery, a replay after a backend
 *   restart, or history that loads after live points), so we insert by timestamp
 *   instead of appending.
 * - QoS 1 can deliver the same reading twice; a point with an existing timestamp
 *   replaces the old one instead of being added again.
 * - Anything older than the window is evicted so memory and chart work stay flat.
 *
 * Returns a new array (the store relies on reference changes to re-render).
 */
export function mergePoints(existing: readonly Point[], incoming: readonly Point[], now: number): Point[] {
  const cutoff = now - WINDOW_MS - GAP_MS;
  const last = existing[existing.length - 1];

  // Fast path: one new point, newer than everything we have (the normal live case).
  if (incoming.length === 1 && last && incoming[0]!.ts > last.ts) {
    const out = existing[0] && existing[0].ts < cutoff ? existing.filter((p) => p.ts >= cutoff) : existing.slice();
    out.push(incoming[0]!);
    return out;
  }

  const byTs = new Map<number, Point>();
  for (const p of existing) if (p.ts >= cutoff) byTs.set(p.ts, p);
  for (const p of incoming) if (p.ts >= cutoff) byTs.set(p.ts, p);
  return [...byTs.values()].sort((a, b) => a.ts - b.ts);
}

/** Summary numbers for the drawer, over the visible window only. */
export function summarize(points: readonly Point[], now: number) {
  let min = Infinity;
  let max = -Infinity;
  let sum = 0;
  let n = 0;
  for (const p of points) {
    if (p.ts < now - WINDOW_MS) continue;
    min = Math.min(min, p.t);
    max = Math.max(max, p.t);
    sum += p.t;
    n++;
  }
  return n ? { min, max, avg: sum / n, count: n } : null;
}

/**
 * Convert to uPlot's columnar format (x in seconds). A null is inserted inside
 * gaps so the chart shows the outage instead of drawing a misleading straight line.
 */
export function toColumns(points: readonly Point[], withHumidity: boolean): [number[], (number | null)[], (number | null)[]] {
  const xs: number[] = [];
  const ts: (number | null)[] = [];
  const hs: (number | null)[] = [];
  let prev: Point | undefined;
  for (const p of points) {
    if (prev && p.ts - prev.ts > GAP_MS) {
      xs.push((prev.ts + 1) / 1000);
      ts.push(null);
      hs.push(null);
    }
    xs.push(p.ts / 1000);
    ts.push(p.t);
    hs.push(withHumidity ? p.h : null);
    prev = p;
  }
  return [xs, ts, hs];
}
