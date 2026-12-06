import { useEffect, useRef } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { useNow, usePrefersDark } from "../hooks";
import { WINDOW_MS, toColumns } from "../series";
import { useStore } from "../store";

const EMPTY: never[] = [];

function cssVar(name: string) {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

/**
 * Live 1-hour temperature chart. The uPlot instance is created once per device (and
 * theme); afterwards only its data and x-range are updated. The x-axis slides every
 * second even when no reading arrives, so a silent sensor visibly falls behind.
 */
export function TempChart({ id }: { id: string }) {
  const host = useRef<HTMLDivElement>(null);
  const plot = useRef<uPlot | null>(null);
  const points = useStore((s) => s.series[id] ?? EMPTY);
  const showHumidity = useStore((s) => s.showHumidity);
  const offset = useStore((s) => s.clockOffset);
  const now = useNow(1000) + offset;
  const dark = usePrefersDark();

  useEffect(() => {
    const el = host.current!;
    const temp = cssVar("--temp");
    const hum = cssVar("--hum");
    const grid = cssVar("--grid");
    const muted = cssVar("--muted");
    const axis = { stroke: muted, grid: { stroke: grid, width: 1 }, ticks: { stroke: grid, width: 1 }, font: "11px ui-monospace, SFMono-Regular, Menlo, monospace" };
    const u = new uPlot(
      {
        width: el.clientWidth,
        height: 240,
        padding: [12, 8, 0, 0],
        legend: { show: false },
        cursor: { drag: { x: false, y: false }, points: { size: 7 } },
        scales: {
          x: { time: true },
          // At least a 2 °C span: normal sensor noise should look calm, not like a seismograph.
          "°C": {
            range: (_u, min, max) => {
              if (min == null || max == null || !isFinite(min)) return [0, 1];
              const mid = (min + max) / 2;
              const half = Math.max(max - min, 2) / 2 + 0.2;
              return [Math.floor((mid - half) * 2) / 2, Math.ceil((mid + half) * 2) / 2];
            },
          },
          "%": { range: [0, 100] },
        },
        axes: [
          { ...axis, values: (_u, ticks) => ticks.map((t) => new Date(t * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })) },
          { ...axis, scale: "°C", values: (_u, ticks) => ticks.map((t) => `${t.toFixed(1)}°`), size: 52 },
          { ...axis, scale: "%", side: 1, show: showHumidity, grid: { show: false }, values: (_u, ticks) => ticks.map((t) => `${t}%`), size: 44 },
        ],
        series: [
          {},
          { label: "Temperature", scale: "°C", stroke: temp, width: 2, fill: temp + "22", points: { show: false }, spanGaps: false },
          { label: "Humidity", scale: "%", stroke: hum, width: 1.5, points: { show: false }, spanGaps: false },
        ],
      },
      [[], [], []],
      el,
    );
    plot.current = u;
    const ro = new ResizeObserver(() => u.setSize({ width: el.clientWidth, height: 240 }));
    ro.observe(el);
    return () => {
      ro.disconnect();
      u.destroy();
      plot.current = null;
    };
    // Re-created when the humidity axis appears or disappears (uPlot axes are fixed at creation).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, dark, showHumidity]);

  useEffect(() => {
    const u = plot.current;
    if (!u) return;
    u.batch(() => {
      u.setData(toColumns(points, showHumidity));
      u.setScale("x", { min: (now - WINDOW_MS) / 1000, max: now / 1000 });
      u.setSeries(2, { show: showHumidity });
    });
  }, [points, now, showHumidity, id, dark]);

  return <div className="chart" ref={host} role="img" aria-label={`${id} temperature over the last hour`} />;
}
