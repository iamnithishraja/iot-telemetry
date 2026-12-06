import type { Alert, ApiDevice, HistoryResponse, Point } from "./types";

async function getJSON<T>(url: string): Promise<T> {
  const res = await fetch(url, { headers: { Accept: "application/json" } });
  if (!res.ok) throw new Error(`${url}: ${res.status} ${res.statusText}`);
  return res.json() as Promise<T>;
}

export async function fetchDevices(): Promise<ApiDevice[]> {
  return (await getJSON<{ devices: ApiDevice[] }>("/api/devices")).devices;
}

export async function fetchHistory(id: string): Promise<Point[]> {
  const r = await getJSON<HistoryResponse>(`/api/devices/${encodeURIComponent(id)}/telemetry?window=1h`);
  return r.points.map((p) => ({ ts: Date.parse(p.ts), t: p.temperature_c, h: p.humidity_pct }));
}

export async function fetchAlerts(): Promise<Alert[]> {
  return (await getJSON<{ alerts: Alert[] }>("/api/alerts")).alerts;
}
