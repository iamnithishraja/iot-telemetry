import { create } from "zustand";
import { pushCapped, sampleLatency } from "./latency";
import { mergePoints } from "./series";
import type { Alert, ApiDevice, Device, Point, StreamItem } from "./types";

export type Conn = "connecting" | "live" | "reconnecting";

interface Latency {
  broker: number[];
  ingest: number[];
  push: number[];
  e2e: number[];
}

interface State {
  devices: Record<string, Device>;
  series: Record<string, Point[]>;
  selectedId: string | null;
  showHumidity: boolean;
  conn: Conn;
  clockOffset: number; // server clock minus browser clock, ms (best current estimate)
  offsetSamples: number[];
  latency: Latency;
  alerts: Alert[];
  alertUntil: Record<string, number>; // device -> browser ms until which its marker is highlighted
  received: number;

  applyStream: (batch: StreamItem[]) => void;
  seedDevices: (list: ApiDevice[]) => void;
  seedSeries: (id: string, points: Point[]) => void;
  seedAlerts: (alerts: Alert[]) => void;
  select: (id: string | null) => void;
  toggleHumidity: () => void;
  setConn: (c: Conn) => void;
  addClockSample: (serverMs: number, browserMs: number) => void;
}

const emptyLatency: Latency = { broker: [], ingest: [], push: [], e2e: [] };

export const useStore = create<State>((set, get) => ({
  devices: {},
  series: {},
  selectedId: null,
  showHumidity: false,
  conn: "connecting",
  clockOffset: 0,
  offsetSamples: [],
  latency: emptyLatency,
  alerts: [],
  alertUntil: {},
  received: 0,

  /**
   * Apply every event that arrived during one animation frame in a single store
   * update, so five near-simultaneous readings cause one render, not five.
   */
  applyStream: (batch) => {
    // Every telemetry event carries the server time it was pushed: use them as clock samples too.
    for (const item of batch) if (item.type === "telemetry") get().addClockSample(item.e.broadcast_at, item.recvMs);
    const s = get();
    const now = Date.now() + s.clockOffset;
    let devices = s.devices;
    let series = s.series;
    let latency = s.latency;
    let alerts = s.alerts;
    let alertUntil = s.alertUntil;
    let received = s.received;
    const newPoints: Record<string, Point[]> = {};

    for (const item of batch) {
      if (item.type === "telemetry") {
        const e = item.e;
        const ts = Date.parse(e.timestamp);
        const prev = devices[e.device_id];
        const isNewest = !prev?.lastTs || ts >= prev.lastTs;
        // A live reading proves the device is up. Old replayed readings must not
        // flip an offline device back to online.
        const live = now - ts < 30_000;
        const next: Device = {
          id: e.device_id,
          lat: e.location.latitude,
          lon: e.location.longitude,
          status: live && prev?.status !== "online" ? "online" : (prev?.status ?? "unknown"),
          statusAt: prev?.statusAt ?? 0,
          t: isNewest ? e.temperature_c : prev?.t,
          h: isNewest ? e.humidity_pct : prev?.h,
          lastTs: isNewest ? ts : prev?.lastTs,
        };
        if (devices === s.devices) devices = { ...devices };
        devices[e.device_id] = next;
        (newPoints[e.device_id] ??= []).push({ ts, t: e.temperature_c, h: e.humidity_pct });
        received++;

        const lat = sampleLatency(e, item.recvMs, s.clockOffset);
        if (lat) {
          latency = {
            broker: pushCapped(latency.broker, lat.broker),
            ingest: pushCapped(latency.ingest, lat.ingest),
            push: pushCapped(latency.push, lat.push),
            e2e: pushCapped(latency.e2e, lat.e2e),
          };
        }
      } else if (item.type === "status") {
        const e = item.e;
        const at = Date.parse(e.at);
        const prev = devices[e.device_id];
        if (prev && at < prev.statusAt) continue; // out-of-date presence message
        if (devices === s.devices) devices = { ...devices };
        devices[e.device_id] = {
          id: e.device_id,
          lat: e.location?.latitude ?? prev?.lat ?? 0,
          lon: e.location?.longitude ?? prev?.lon ?? 0,
          t: prev?.t,
          h: prev?.h,
          lastTs: prev?.lastTs,
          status: e.status,
          statusAt: at,
        };
      } else {
        alerts = [item.e, ...alerts].slice(0, 30);
        alertUntil = { ...alertUntil, [item.e.device_id]: Date.now() + 60_000 };
      }
    }

    for (const [id, pts] of Object.entries(newPoints)) {
      if (series === s.series) series = { ...series };
      series[id] = mergePoints(series[id] ?? [], pts, now);
    }
    set({ devices, series, latency, alerts, alertUntil, received });
  },

  seedDevices: (list) => {
    const devices = { ...get().devices };
    for (const d of list) {
      if (d.latitude == null || d.longitude == null) continue;
      const prev = devices[d.device_id];
      const lastTs = d.last ? Date.parse(d.last.ts) : undefined;
      const statusAt = d.status_changed_at ? Date.parse(d.status_changed_at) : 0;
      const newer = lastTs !== undefined && (!prev?.lastTs || lastTs > prev.lastTs);
      devices[d.device_id] = {
        id: d.device_id,
        lat: d.latitude,
        lon: d.longitude,
        status: prev && prev.statusAt > statusAt ? prev.status : d.status === "online" || d.status === "offline" ? d.status : "unknown",
        statusAt: Math.max(statusAt, prev?.statusAt ?? 0),
        t: newer ? d.last!.temperature_c : prev?.t,
        h: newer ? d.last!.humidity_pct : prev?.h,
        lastTs: newer ? lastTs : prev?.lastTs,
      };
    }
    set({ devices });
  },

  seedSeries: (id, points) => {
    const s = get();
    set({ series: { ...s.series, [id]: mergePoints(s.series[id] ?? [], points, Date.now() + s.clockOffset) } });
  },

  seedAlerts: (alerts) => {
    // Alerts loaded on page open keep their marker highlighted for the rest of their minute.
    const { clockOffset, alertUntil } = get();
    const until = { ...alertUntil };
    for (const a of alerts) {
      const end = Date.parse(a.timestamp) - clockOffset + 60_000;
      if (end > Date.now()) until[a.device_id] = Math.max(until[a.device_id] ?? 0, end);
    }
    set({ alerts: [...alerts].reverse().slice(0, 30), alertUntil: until });
  },
  select: (id) => set({ selectedId: id }),
  toggleHumidity: () => set({ showHumidity: !get().showHumidity }),
  setConn: (conn) => set({ conn }),
  /**
   * Clock offset estimation. Each sample is (server time when sent) - (browser time
   * when handled). Network and main-thread delays can only make a sample smaller
   * than the true offset, never larger, so the best estimate is the maximum of recent
   * samples (the same idea as NTP's minimum-delay filter).
   */
  addClockSample: (serverMs, browserMs) => {
    const samples = pushCapped(get().offsetSamples, serverMs - browserMs, 40);
    set({ offsetSamples: samples, clockOffset: Math.max(...samples) });
  },
}));
