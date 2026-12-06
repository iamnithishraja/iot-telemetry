import { useQuery } from "@tanstack/react-query";
import { useEffect } from "react";
import { fetchHistory } from "../api";
import { useNow } from "../hooks";
import { summarize } from "../series";
import { useStore } from "../store";
import { STALE_MS } from "./DeviceMarker";
import { TempChart } from "./TempChart";

const EMPTY: never[] = [];

export function DeviceDrawer() {
  const id = useStore((s) => s.selectedId);
  if (!id) return null;
  return <Drawer key={id} id={id} />;
}

function Drawer({ id }: { id: string }) {
  const d = useStore((s) => s.devices[id]);
  const points = useStore((s) => s.series[id] ?? EMPTY);
  const offset = useStore((s) => s.clockOffset);
  const showHumidity = useStore((s) => s.showHumidity);
  const { select, toggleHumidity, seedSeries } = useStore.getState();
  const now = useNow(1000) + offset;

  // History seeds the chart; live points that arrived before it are merged, not lost.
  const history = useQuery({ queryKey: ["history", id], queryFn: () => fetchHistory(id), staleTime: 60_000 });
  useEffect(() => {
    if (history.data) seedSeries(id, history.data);
  }, [history.data, id, seedSeries]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && select(null);
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [select]);

  if (!d) return null;
  const stats = summarize(points, now);
  const offline = d.status === "offline";
  const stale = !offline && (d.lastTs === undefined || now - d.lastTs > STALE_MS);
  const state = offline ? "Offline" : stale ? "No recent data" : "Live";
  const ago = d.lastTs ? Math.max(0, Math.round((now - d.lastTs) / 1000)) : null;

  return (
    <aside className="drawer" aria-label={`${id} details`}>
      <header className="drawer-head">
        <div>
          <h2>{id}</h2>
          <p className="muted mono">
            {d.lat.toFixed(4)}, {d.lon.toFixed(4)}
          </p>
        </div>
        <span className={`chip ${offline ? "bad" : stale ? "warn" : "ok"}`}>{state}</span>
        <button type="button" className="icon-btn" onClick={() => select(null)} aria-label="Close details">
          ×
        </button>
      </header>

      <div className="readout">
        <div>
          <span className="k">Temperature</span>
          <span className="v temp">{d.t !== undefined ? `${d.t.toFixed(2)} °C` : "–"}</span>
        </div>
        <div>
          <span className="k">Humidity</span>
          <span className="v hum">{d.h !== undefined ? `${d.h.toFixed(1)} %` : "–"}</span>
        </div>
        <div>
          <span className="k">Last reading</span>
          <span className="v">{ago === null ? "–" : `${ago}s ago`}</span>
        </div>
      </div>

      <section className="chart-card">
        <div className="chart-head">
          <h3>Temperature, last 60 minutes</h3>
          <label className="toggle">
            <input id="humidity-toggle" type="checkbox" checked={showHumidity} onChange={toggleHumidity} />
            humidity
          </label>
        </div>
        {history.isError && <p className="error">Could not load history: {(history.error as Error).message}. Live readings still appear.</p>}
        <TempChart id={id} />
        <dl className="stats">
          <div>
            <dt>min</dt>
            <dd>{stats ? `${stats.min.toFixed(1)}°` : "–"}</dd>
          </div>
          <div>
            <dt>avg</dt>
            <dd>{stats ? `${stats.avg.toFixed(1)}°` : "–"}</dd>
          </div>
          <div>
            <dt>max</dt>
            <dd>{stats ? `${stats.max.toFixed(1)}°` : "–"}</dd>
          </div>
          <div>
            <dt>points</dt>
            <dd>{stats?.count ?? 0}</dd>
          </div>
        </dl>
      </section>
    </aside>
  );
}
