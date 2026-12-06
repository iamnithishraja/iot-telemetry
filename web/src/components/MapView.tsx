import maplibregl from "maplibre-gl";
import "maplibre-gl/dist/maplibre-gl.css";
import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useShallow } from "zustand/react/shallow";
import { usePrefersDark } from "../hooks";
import { useStore } from "../store";
import { DeviceMarker } from "./DeviceMarker";

// Free vector basemaps that need no API key, so `docker compose up` just works.
const STYLE_LIGHT = import.meta.env.VITE_MAP_STYLE_LIGHT ?? "https://basemaps.cartocdn.com/gl/positron-gl-style/style.json";
const STYLE_DARK = import.meta.env.VITE_MAP_STYLE_DARK ?? "https://basemaps.cartocdn.com/gl/dark-matter-gl-style/style.json";

/**
 * The map is created once. Each device gets one maplibre Marker whose DOM element
 * is also created once; React renders the bubble into it through a portal. A new
 * reading therefore only changes text inside an existing element: no marker is
 * removed or re-added, which is what makes the map flicker-free.
 */
export function MapView() {
  const container = useRef<HTMLDivElement>(null);
  const map = useRef<maplibregl.Map | null>(null);
  const markers = useRef(new Map<string, maplibregl.Marker>());
  const elements = useRef(new Map<string, HTMLDivElement>());
  const fitted = useRef(false);
  const dark = usePrefersDark();
  const ids = useStore(useShallow((s) => Object.keys(s.devices).sort()));
  const [mapError, setMapError] = useState<string | null>(null);

  const elementFor = (id: string) => {
    let el = elements.current.get(id);
    if (!el) {
      el = document.createElement("div");
      el.className = "marker-host";
      elements.current.set(id, el);
    }
    return el;
  };

  useEffect(() => {
    let m: maplibregl.Map;
    try {
      m = new maplibregl.Map({
        container: container.current!,
        style: dark ? STYLE_DARK : STYLE_LIGHT,
        center: [80, 22],
        zoom: 3.8,
        attributionControl: { compact: true },
        dragRotate: false,
        pitchWithRotate: false,
      });
    } catch (err) {
      // No WebGL (old GPU, locked-down VM, headless browser). Without this the
      // exception would unmount the whole app; instead we fall back to tiles.
      setMapError(err instanceof Error && /webgl/i.test(err.message) ? "WebGL is not available in this browser" : String(err));
      return;
    }
    m.addControl(new maplibregl.NavigationControl({ showCompass: false }), "bottom-right");
    map.current = m;
    const mk = markers.current;
    return () => {
      mk.forEach((x) => x.remove());
      mk.clear();
      m.remove();
      map.current = null;
      fitted.current = false;
    };
    // The map is created once; theme changes swap the style below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    // Markers are DOM overlays, not style layers, so they survive a style swap.
    map.current?.setStyle(dark ? STYLE_DARK : STYLE_LIGHT);
  }, [dark]);

  // Add markers for new devices, remove markers for vanished ones.
  useEffect(() => {
    const m = map.current;
    if (!m) return;
    const devices = useStore.getState().devices;
    for (const id of ids) {
      const d = devices[id];
      if (!d || markers.current.has(id)) continue;
      const marker = new maplibregl.Marker({ element: elementFor(id), anchor: "bottom" }).setLngLat([d.lon, d.lat]).addTo(m);
      markers.current.set(id, marker);
    }
    for (const [id, marker] of markers.current) {
      if (!ids.includes(id)) {
        marker.remove();
        markers.current.delete(id);
        elements.current.delete(id);
      }
    }
    // Frame all sensors once, the first time they are known. Never re-centre after
    // that: moving the map under the user's hand on every update is disorienting.
    if (!fitted.current && ids.length) {
      const b = new maplibregl.LngLatBounds();
      ids.forEach((id) => devices[id] && b.extend([devices[id].lon, devices[id].lat]));
      m.fitBounds(b, { padding: { top: 140, bottom: 80, left: 80, right: 80 }, maxZoom: 6, duration: 0 });
      fitted.current = true;
      const sel = useStore.getState().selectedId; // opened via ?device= deep link
      if (sel) panIntoView(sel);
    }
  }, [ids]);

  // When a sensor is selected and its marker sits under the drawer, pan just enough
  // to bring it into the free part of the map. This is user-initiated, so moving
  // the map here is expected (unlike re-centring on every reading).
  useEffect(
    () =>
      useStore.subscribe((s, prev) => {
        if (s.selectedId && s.selectedId !== prev.selectedId) panIntoView(s.selectedId);
      }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  function panIntoView(id: string) {
    const m = map.current;
    const d = useStore.getState().devices[id];
    if (!m || !d) return;
    const pt = m.project([d.lon, d.lat]);
    const { clientWidth: w, clientHeight: h } = m.getContainer();
    const drawerLeft = w > 720 ? w - 470 : w;
    const drawerTop = w > 720 ? h : h * 0.28;
    if (pt.x > drawerLeft - 60 || pt.x < 60 || pt.y > drawerTop - 40 || pt.y < 90) {
      const targetX = w > 720 ? drawerLeft / 2 : w / 2;
      const targetY = w > 720 ? h / 2 : drawerTop / 2 + 40;
      m.easeTo({ center: [d.lon, d.lat], offset: [targetX - w / 2, targetY - h / 2], duration: 600 });
    }
  }

  // Positions are fixed per device, but follow them if they ever change.
  useEffect(
    () =>
      useStore.subscribe((s, prev) => {
        if (s.devices === prev.devices) return;
        for (const [id, marker] of markers.current) {
          const d = s.devices[id];
          if (!d) continue;
          const cur = marker.getLngLat();
          if (cur.lng !== d.lon || cur.lat !== d.lat) marker.setLngLat([d.lon, d.lat]);
        }
      }),
    [],
  );

  if (mapError) {
    return (
      <div className="map map-fallback">
        <p className="muted">Map unavailable ({mapError}). Showing sensors as tiles; everything else works.</p>
        <div className="tiles">
          {ids.map((id) => (
            <DeviceMarker key={id} id={id} />
          ))}
        </div>
      </div>
    );
  }
  return (
    <div className="map" ref={container}>
      {ids.map((id) => createPortal(<DeviceMarker id={id} />, elementFor(id), id))}
    </div>
  );
}
