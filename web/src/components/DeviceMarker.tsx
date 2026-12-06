import { memo } from "react";
import { useNow } from "../hooks";
import { useStore } from "../store";

export const STALE_MS = 20_000;

/** Bubble + pin for one device. Re-renders only when this device changes. */
export const DeviceMarker = memo(function DeviceMarker({ id }: { id: string }) {
  const d = useStore((s) => s.devices[id]);
  const selected = useStore((s) => s.selectedId === id);
  const alertUntil = useStore((s) => s.alertUntil[id] ?? 0);
  const offset = useStore((s) => s.clockOffset);
  const select = useStore((s) => s.select);
  const now = useNow(1000);
  if (!d) return null;

  const offline = d.status === "offline";
  const stale = !offline && (d.lastTs === undefined || now + offset - d.lastTs > STALE_MS);
  const alerting = alertUntil > now;
  const state = offline ? "offline" : stale ? "stale" : "live";
  const label = `${id}: ${offline ? "offline" : d.t !== undefined ? `${d.t.toFixed(1)} °C, ${d.h?.toFixed(0)}% humidity` : "waiting for data"}`;

  return (
    <button
      type="button"
      className={`marker ${state}${selected ? " selected" : ""}${alerting ? " alerting" : ""}`}
      onClick={(e) => {
        e.stopPropagation();
        select(selected ? null : id);
      }}
      aria-label={label}
      aria-pressed={selected}
    >
      <span className="bubble">
        {offline ? (
          <span className="bubble-off">offline</span>
        ) : d.t !== undefined ? (
          <>
            <span className="bubble-t">{d.t.toFixed(1)}°</span>
            <span className="bubble-h">{d.h?.toFixed(0)}%</span>
          </>
        ) : (
          <span className="bubble-off">waiting</span>
        )}
      </span>
      <span className="pin">
        {/* keyed by reading time: a new reading remounts this span and replays the pulse */}
        {!offline && d.lastTs !== undefined && <span key={d.lastTs} className="pulse" />}
      </span>
      <span className="marker-id">{id}</span>
    </button>
  );
});
