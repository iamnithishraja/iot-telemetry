import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { useStore } from "./store";
import type { StreamItem } from "./types";

/**
 * Owns the single SSE connection for the whole app.
 *
 * Reconnection has two cases:
 *  - Network blip: EventSource reconnects by itself and sends Last-Event-ID, and the
 *    backend replays what we missed from its ring buffer.
 *  - HTTP error (e.g. nginx returns 502 while the backend restarts): the browser
 *    closes the EventSource for good. We create a new one with backoff and pass the
 *    last id as a query parameter, since a new EventSource cannot set headers.
 *
 * If the backend cannot replay (it restarted, or we were away too long) it says
 * reset=true and we refetch devices and history over REST.
 */
export function useTelemetryStream() {
  const qc = useQueryClient();

  useEffect(() => {
    const { applyStream, setConn, addClockSample } = useStore.getState();
    let es: EventSource | null = null;
    let lastId = "";
    let attempt = 0;
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    let stopped = false;

    // Batch events per animation frame. When the tab is hidden, rAF does not fire,
    // so fall back to a timer to keep the store current without piling up work.
    let queue: StreamItem[] = [];
    let scheduled = false;
    const flush = () => {
      scheduled = false;
      if (!queue.length) return;
      const batch = queue;
      queue = [];
      applyStream(batch);
    };
    const schedule = () => {
      if (scheduled) return;
      scheduled = true;
      if (document.hidden) setTimeout(flush, 500);
      else requestAnimationFrame(flush);
    };

    const track = (e: MessageEvent) => {
      if (e.lastEventId) lastId = e.lastEventId;
    };

    const connect = () => {
      if (stopped) return;
      const url = "/api/stream" + (lastId ? `?lastEventId=${encodeURIComponent(lastId)}` : "");
      const src = new EventSource(url);
      es = src;

      const onClock = (e: MessageEvent) => {
        const d = JSON.parse(e.data) as { server_time: number; reset: boolean };
        addClockSample(d.server_time, Date.now());
        return d;
      };
      src.addEventListener("hello", (e) => {
        const d = onClock(e as MessageEvent);
        attempt = 0;
        setConn("live");
        if (d.reset) {
          lastId = "";
          void qc.invalidateQueries();
        }
      });
      src.addEventListener("sync", (e) => onClock(e as MessageEvent));
      src.addEventListener("telemetry", (e) => {
        const m = e as MessageEvent;
        track(m);
        queue.push({ type: "telemetry", e: JSON.parse(m.data), recvMs: Date.now() });
        schedule();
      });
      src.addEventListener("status", (e) => {
        const m = e as MessageEvent;
        track(m);
        queue.push({ type: "status", e: JSON.parse(m.data) });
        schedule();
      });
      src.addEventListener("alert", (e) => {
        const m = e as MessageEvent;
        track(m);
        queue.push({ type: "alert", e: JSON.parse(m.data) });
        schedule();
      });
      src.onerror = () => {
        setConn("reconnecting");
        if (src.readyState === EventSource.CLOSED) {
          src.close();
          const delay = Math.min(1000 * 2 ** attempt, 15_000);
          attempt++;
          retryTimer = setTimeout(connect, delay);
        }
      };
    };

    connect();
    const onVisible = () => {
      if (!document.hidden) flush();
    };
    document.addEventListener("visibilitychange", onVisible);

    // Cleanup matters: React StrictMode mounts effects twice in development, and
    // without this we would hold two streams and apply every event twice.
    return () => {
      stopped = true;
      clearTimeout(retryTimer);
      es?.close();
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [qc]);
}
