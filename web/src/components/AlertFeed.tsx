import { useStore } from "../store";

/** Most recent temperature alerts; clicking one opens that device. */
export function AlertFeed() {
  const alerts = useStore((s) => s.alerts);
  const select = useStore((s) => s.select);
  if (!alerts.length) return null;
  return (
    <section className="alerts" aria-label="Temperature alerts">
      <h3>Alerts</h3>
      <ul>
        {alerts.slice(0, 5).map((a) => (
          <li key={`${a.device_id}-${a.timestamp}-${a.kind}`}>
            <button type="button" onClick={() => select(a.device_id)}>
              <span className={`chip ${a.kind === "threshold" ? "bad" : "warn"}`}>{a.kind === "threshold" ? "over limit" : "spike"}</span>
              <span className="alert-body">
                <b>{a.device_id}</b> {a.temperature_c.toFixed(1)}° vs {a.baseline_c.toFixed(1)}° normal
                <span className="muted mono"> · {new Date(a.timestamp).toLocaleTimeString()}</span>
              </span>
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}
