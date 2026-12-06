import { describe, expect, it } from "vitest";
import { percentile, sampleLatency } from "./latency";

const ev = { device_id: "s", timestamp: "", temperature_c: 1, humidity_pct: 1, location: { latitude: 0, longitude: 0 }, sent_ms: 1000, received_ms: 1300, broadcast_at: 1301, ingest_us: 40 };

describe("sampleLatency", () => {
  it("splits the path into hops", () => {
    // browser clock is 50 ms behind the server
    expect(sampleLatency(ev, 1255, 50)).toEqual({ broker: 300, ingest: 0.04, push: 4, e2e: 305 });
  });
  it("ignores replayed events", () => {
    expect(sampleLatency(ev, 60_000, 0)).toBeNull();
  });
});

describe("percentile", () => {
  it("returns null for no data", () => expect(percentile([], 0.5)).toBeNull());
  it("picks p50 and p95", () => {
    const v = Array.from({ length: 100 }, (_, i) => i + 1);
    expect(percentile(v, 0.5)).toBe(51);
    expect(percentile(v, 0.95)).toBe(96);
  });
});
