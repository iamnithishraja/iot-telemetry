import type { TelemetryEvent } from "./types";

export interface LatencySample {
  broker: number; // sensor publish -> backend receive (ms)
  ingest: number; // backend validation (ms)
  push: number; // backend broadcast -> browser receive (ms)
  e2e: number; // sensor publish -> browser receive (ms)
}

/**
 * Work out per-hop latency for one event.
 *
 * The browser clock and the server clock can differ, so browser-side times are
 * shifted by clockOffset (server time minus browser time, measured from the SSE
 * hello/sync events). Replayed events (seconds or minutes old) are excluded, because
 * they measure the outage, not the pipeline.
 */
export function sampleLatency(e: TelemetryEvent, recvMs: number, clockOffset: number): LatencySample | null {
  if (!e.sent_ms) return null;
  const recvServer = recvMs + clockOffset;
  const e2e = recvServer - e.sent_ms;
  if (e2e > 10_000 || e2e < -1_000) return null;
  return {
    broker: Math.max(0, e.received_ms - e.sent_ms),
    ingest: e.ingest_us / 1000,
    push: Math.max(0, recvServer - e.broadcast_at),
    e2e: Math.max(0, e2e),
  };
}

export function percentile(values: readonly number[], q: number): number | null {
  if (!values.length) return null;
  const s = [...values].sort((a, b) => a - b);
  return s[Math.min(s.length - 1, Math.floor(q * s.length))]!;
}

/** Keep the newest n values. */
export function pushCapped(arr: readonly number[], v: number, n = 120): number[] {
  const out = arr.length >= n ? arr.slice(arr.length - n + 1) : arr.slice();
  out.push(v);
  return out;
}
