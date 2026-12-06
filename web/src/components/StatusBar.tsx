import { useNow } from "../hooks";
import { percentile } from "../latency";
import { useStore } from "../store";
import { STALE_MS } from "./DeviceMarker";

function fmt(ms: number | null, digits = 0) {
  if (ms === null) return "–";
  if (ms < 1 && digits === 0) return `${(ms * 1000).toFixed(0)} µs`;
  return `${ms.toFixed(digits)} ms`;
}

const CONN_LABEL = { connecting: "Connecting", live: "Live", reconnecting: "Reconnecting" } as const;

/** Top bar: connection state, fleet health and the per-hop latency figures. */
export function StatusBar() {
  const conn = useStore((s) => s.conn);
  const devices = useStore((s) => s.devices);
  const latency = useStore((s) => s.latency);
  const offset = useStore((s) => s.clockOffset);
  const received = useStore((s) => s.received);
  const now = useNow(1000) + offset;

  const list = Object.values(devices);
  const live = list.filter((d) => d.status !== "offline" && d.lastTs !== undefined && now - d.lastTs <= STALE_MS).length;
  const offline = list.filter((d) => d.status === "offline").length;

  return (
    <header className="topbar">
      <div className="brand">
        <span className="brand-mark" aria-hidden="true" />
        <div>
          <h1>Sensor Network</h1>
          <p className="muted">Ambient telemetry · 1-hour live window</p>
        </div>
      </div>

      <div className="fleet">
        <span className={`conn ${conn}`} role="status">
          <i aria-hidden="true" />
          {CONN_LABEL[conn]}
        </span>
        <span className="fleet-stat">
          <b>{live}</b>/{list.length} reporting
        </span>
        {offline > 0 && (
          <span className="fleet-stat bad">
            <b>{offline}</b> offline
          </span>
        )}
        <span className="fleet-stat muted">{received} readings this session</span>
      </div>

      <dl className="latency" title="Measured from timestamps added at each hop. Replayed readings are excluded.">
        <div>
          <dt>Broker hop</dt>
          <dd>{fmt(percentile(latency.broker, 0.5))}</dd>
        </div>
        <div>
          <dt>Backend</dt>
          <dd>{fmt(percentile(latency.ingest, 0.5))}</dd>
        </div>
        <div>
          <dt>SSE push</dt>
          <dd>{fmt(percentile(latency.push, 0.5))}</dd>
        </div>
        <div className="strong">
          <dt>End-to-end p50 · p95</dt>
          <dd>
            {fmt(percentile(latency.e2e, 0.5))} · {fmt(percentile(latency.e2e, 0.95))}
          </dd>
        </div>
      </dl>
    </header>
  );
}
