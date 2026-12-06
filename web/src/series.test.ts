import { describe, expect, it } from "vitest";
import { GAP_MS, WINDOW_MS, mergePoints, summarize, toColumns } from "./series";

const now = 10 * WINDOW_MS;
const p = (secondsAgo: number, t = 20) => ({ ts: now - secondsAgo * 1000, t, h: 50 });

describe("mergePoints", () => {
  it("appends a newer point", () => {
    const out = mergePoints([p(10), p(5)], [p(0)], now);
    expect(out.map((x) => x.ts)).toEqual([p(10).ts, p(5).ts, p(0).ts]);
  });

  it("inserts a late point in order", () => {
    const out = mergePoints([p(10), p(0)], [p(5)], now);
    expect(out.map((x) => x.ts)).toEqual([p(10).ts, p(5).ts, p(0).ts]);
  });

  it("drops duplicate timestamps (QoS 1 redelivery)", () => {
    const out = mergePoints([p(10), p(5)], [p(5, 99)], now);
    expect(out).toHaveLength(2);
    expect(out[1]!.t).toBe(99);
  });

  it("evicts points older than the window", () => {
    const old = { ts: now - WINDOW_MS - GAP_MS - 1, t: 1, h: 1 };
    const out = mergePoints([old, p(5)], [p(0)], now);
    expect(out.find((x) => x.ts === old.ts)).toBeUndefined();
  });

  it("merges a history load with live points that arrived first", () => {
    const live = [p(5), p(0)];
    const history = [p(20), p(15), p(10), p(5)];
    expect(mergePoints(live, history, now)).toHaveLength(5);
  });

  it("does not mutate its input", () => {
    const input = [p(10)];
    mergePoints(input, [p(0)], now);
    expect(input).toHaveLength(1);
  });
});

describe("toColumns", () => {
  it("inserts a null inside gaps", () => {
    const [xs, ts] = toColumns([p(60), p(55), p(10)], false);
    expect(xs).toHaveLength(4);
    expect(ts[2]).toBeNull();
  });
});

describe("summarize", () => {
  it("ignores points outside the window", () => {
    const s = summarize([{ ts: now - WINDOW_MS - 1, t: 100, h: 1 }, p(1, 10), p(0, 20)], now);
    expect(s).toEqual({ min: 10, max: 20, avg: 15, count: 2 });
  });
});
