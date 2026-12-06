/** One sample in a device's time series. ts is unix milliseconds. */
export interface Point {
  ts: number;
  t: number;
  h: number;
}

/** Telemetry event pushed over SSE. */
export interface TelemetryEvent {
  device_id: string;
  timestamp: string;
  temperature_c: number;
  humidity_pct: number;
  location: { latitude: number; longitude: number };
  seq?: number;
  sent_ms?: number; // when the sensor published (unix ms)
  received_ms: number; // when the backend received it
  broadcast_at: number; // when the backend pushed it to browsers
  ingest_us: number; // time spent validating it
}

export interface StatusEvent {
  device_id: string;
  status: "online" | "offline";
  location?: { latitude: number; longitude: number };
  at: string;
}

export interface Alert {
  device_id: string;
  kind: "threshold" | "anomaly";
  temperature_c: number;
  baseline_c: number;
  z_score: number;
  timestamp: string;
  message: string;
}

/** Device as returned by GET /api/devices. */
export interface ApiDevice {
  device_id: string;
  latitude: number | null;
  longitude: number | null;
  status: string;
  status_changed_at?: string;
  last_seen?: string;
  stale: boolean;
  last?: { ts: string; temperature_c: number; humidity_pct: number };
}

export interface HistoryResponse {
  device_id: string;
  resolution: "raw" | "1m";
  points: { ts: string; temperature_c: number; humidity_pct: number }[];
}

/** Device state held in the store. */
export interface Device {
  id: string;
  lat: number;
  lon: number;
  status: "online" | "offline" | "unknown";
  statusAt: number; // server-time ms of the last status change we applied
  t?: number;
  h?: number;
  lastTs?: number; // reading timestamp (sensor clock), ms
}

export type StreamItem =
  | { type: "telemetry"; e: TelemetryEvent; recvMs: number }
  | { type: "status"; e: StatusEvent }
  | { type: "alert"; e: Alert };
