import { useQuery } from "@tanstack/react-query";
import { useEffect } from "react";
import { fetchAlerts, fetchDevices } from "./api";
import { AlertFeed } from "./components/AlertFeed";
import { DeviceDrawer } from "./components/DeviceDrawer";
import { MapView } from "./components/MapView";
import { StatusBar } from "./components/StatusBar";
import { useStore } from "./store";
import { useTelemetryStream } from "./useTelemetryStream";

export function App() {
  useTelemetryStream();
  const devices = useQuery({ queryKey: ["devices"], queryFn: fetchDevices, refetchInterval: 30_000 });
  const alerts = useQuery({ queryKey: ["alerts"], queryFn: fetchAlerts, staleTime: Infinity });
  const count = useStore((s) => Object.keys(s.devices).length);

  useEffect(() => {
    if (devices.data) useStore.getState().seedDevices(devices.data);
  }, [devices.data]);
  useEffect(() => {
    if (alerts.data) useStore.getState().seedAlerts(alerts.data);
  }, [alerts.data]);

  // Deep link: ?device=sensor-003 opens that sensor; the URL follows the selection.
  useEffect(() => {
    const initial = new URLSearchParams(window.location.search).get("device");
    if (initial) useStore.getState().select(initial);
    return useStore.subscribe((s, prev) => {
      if (s.selectedId === prev.selectedId) return;
      const url = new URL(window.location.href);
      if (s.selectedId) url.searchParams.set("device", s.selectedId);
      else url.searchParams.delete("device");
      window.history.replaceState(null, "", url);
    });
  }, []);

  return (
    <div className="app">
      <StatusBar />
      <main className="stage">
        <MapView />
        {count === 0 && (
          <div className="empty" role="status">
            {devices.isError ? (
              <>
                <b>Can't reach the backend.</b> Check that the backend container is healthy: <code>docker compose ps</code>
              </>
            ) : (
              <>
                <b>Waiting for sensors.</b> Readings appear within a few seconds of the simulator starting.
              </>
            )}
          </div>
        )}
        <AlertFeed />
        <DeviceDrawer />
      </main>
    </div>
  );
}
