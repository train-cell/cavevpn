// Real Three.js SphereGeometry 3D Earth + Natural Earth 2K local procedural
// texture + Quaternion controls + Back-side occlusion + Antimeridian 2D
// fallback on WebGL loss or toggle (P03-03, P03-04, P03-06, UI-05).
import React, { useEffect, useMemo, useRef, useState } from "react";
import * as THREE from "three";
import { Plus, Minus, Compass, Map as MapIcon, Globe } from "lucide-react";
import {
  type AtlasPack,
  type ExitRecord,
  type GeoIndex,
  greatCircleArc2DSplit,
  greatCircleArc3D,
  isPinVisible,
  isValidLatLon,
  latLonToVec3,
  clusterMarkers,
  type ScreenMarkerInput,
} from "@cavevpn/atlas";
import { type Lang, type ThemeName, t } from "@cavevpn/ui";

export interface GlobeCanvasProps {
  pack: AtlasPack;
  geoIndex: GeoIndex;
  exits: ExitRecord[];
  selectedLocationId: string | null;
  activeExitId: string | null;
  requestedExitId: string | null;
  homeOrigin?: { lat: number; lon: number } | null;
  theme: ThemeName;
  lang: Lang;
  reducedMotion: boolean;
  force2D?: boolean;
  onSelectLocation: (locationId: string) => void;
}

/** Paint a 2048x1024 Equirectangular relief/coastline map 100% locally from Natural Earth polygons. */
function buildEarthTextureCanvas(pack: AtlasPack, theme: ThemeName): HTMLCanvasElement {
  const canvas = document.createElement("canvas");
  canvas.width = 2048;
  canvas.height = 1024;
  const ctx = canvas.getContext("2d");
  if (!ctx) return canvas;

  const isLight = theme === "light";
  const isHC = theme === "high-contrast";

  // Ocean gradient
  const grad = ctx.createLinearGradient(0, 0, 0, canvas.height);
  if (isLight) {
    grad.addColorStop(0, "#cfe1f2");
    grad.addColorStop(0.5, "#dceaf7");
    grad.addColorStop(1, "#c8dcf0");
  } else if (isHC) {
    grad.addColorStop(0, "#000000");
    grad.addColorStop(1, "#081424");
  } else {
    grad.addColorStop(0, "#081c30");
    grad.addColorStop(0.5, "#0b253d");
    grad.addColorStop(1, "#071829");
  }
  ctx.fillStyle = grad;
  ctx.fillRect(0, 0, canvas.width, canvas.height);

  // Subtle lat/lon graticule every 30 degrees
  ctx.strokeStyle = isLight ? "rgba(16, 38, 58, 0.10)" : "rgba(135, 185, 255, 0.10)";
  ctx.lineWidth = 1;
  for (let lon = -150; lon <= 180; lon += 30) {
    const x = ((lon + 180) / 360) * canvas.width;
    ctx.beginPath();
    ctx.moveTo(x, 0);
    ctx.lineTo(x, canvas.height);
    ctx.stroke();
  }
  for (let lat = -60; lat <= 60; lat += 30) {
    const y = ((90 - lat) / 180) * canvas.height;
    ctx.beginPath();
    ctx.moveTo(0, y);
    ctx.lineTo(canvas.width, y);
    ctx.stroke();
  }

  // Natural Earth landmasses & crisp coastlines
  ctx.fillStyle = isLight ? "#9bb8cb" : isHC ? "#1d4d63" : "#183e54";
  ctx.strokeStyle = isLight ? "#4d7088" : isHC ? "#ffffff" : "#3a7696";
  ctx.lineWidth = isHC ? 2 : 1.4;

  for (const poly of pack.polygons) {
    for (const ring of poly.rings) {
      if (ring.length < 3) continue;
      ctx.beginPath();
      let prevLon: number | null = null;
      for (let i = 0; i < ring.length; i++) {
        const [lon, lat] = ring[i]!;
        const x = ((lon + 180) / 360) * canvas.width;
        const y = ((90 - lat) / 180) * canvas.height;
        if (i === 0 || (prevLon !== null && Math.abs(lon - prevLon) > 180)) {
          ctx.moveTo(x, y);
        } else {
          ctx.lineTo(x, y);
        }
        prevLon = lon;
      }
      ctx.closePath();
      ctx.fill();
      ctx.stroke();
    }
  }
  return canvas;
}

export const GlobeCanvas: React.FC<GlobeCanvasProps> = ({
  pack,
  geoIndex,
  exits,
  selectedLocationId,
  activeExitId,
  requestedExitId,
  homeOrigin,
  theme,
  lang,
  reducedMotion,
  force2D = false,
  onSelectLocation,
}) => {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const canvas2DRef = useRef<HTMLCanvasElement | null>(null);
  const [mode2D, setMode2D] = useState<boolean>(force2D);
  const [webglLost, setWebglLost] = useState(false);
  const [zoom, setZoom] = useState(1);
  const [centerSeq, setCenterSeq] = useState(0);
  const [stackMenu, setStackMenu] = useState<{ x: number; y: number; ids: string[] } | null>(null);

  // Camera spherical focus (lat, lon) stored in ref + state for 2D/3D sync
  const rotRef = useRef<{ q: THREE.Quaternion; dist: number }>({
    q: new THREE.Quaternion(),
    dist: 3.35,
  });
  const renderFnRef = useRef<(() => void) | null>(null);

  const activeExit = useMemo(() => exits.find((e) => e.exitId === activeExitId) ?? null, [exits, activeExitId]);

  const pinPoints = useMemo(() => {
    const map = new Map<
      string,
      { locationId: string; lat: number; lon: number; label: string; isActive: boolean; isSelected: boolean; available: boolean }
    >();
    for (const ex of exits) {
      const c = geoIndex.resolveCoords(ex.locationId);
      if (!c || !isValidLatLon(c.lat, c.lon)) continue;
      const existing = map.get(ex.locationId);
      const isActive = ex.exitId === activeExitId;
      const isSelected = ex.locationId === selectedLocationId || ex.exitId === requestedExitId;
      if (!existing) {
        map.set(ex.locationId, {
          locationId: ex.locationId,
          lat: c.lat,
          lon: c.lon,
          label: lang === "el" ? c.labelEl : c.labelEn,
          isActive,
          isSelected,
          available: ex.enabled && ex.health !== "down",
        });
      } else {
        existing.isActive = existing.isActive || isActive;
        existing.isSelected = existing.isSelected || isSelected;
        existing.available = existing.available || (ex.enabled && ex.health !== "down");
      }
    }
    if (selectedLocationId && !map.has(selectedLocationId)) {
      const c = geoIndex.resolveCoords(selectedLocationId);
      if (c && isValidLatLon(c.lat, c.lon)) {
        map.set(selectedLocationId, {
          locationId: selectedLocationId,
          lat: c.lat,
          lon: c.lon,
          label: lang === "el" ? c.labelEl : c.labelEn,
          isActive: false,
          isSelected: true,
          available: false,
        });
      }
    }
    return Array.from(map.values());
  }, [exits, geoIndex, activeExitId, requestedExitId, selectedLocationId, lang]);

  // Focus quaternion towards target (lat, lon) keeping geographic North UP (UI-05 / E03-03)
  const focusLatLon = (lat: number, lon: number) => {
    // latLonToVec3 puts (lat=0, lon=0) at (+1, 0, 0) and (lat=0, lon=-90) at (0, 0, +1).
    // Rotate around Y so target lon faces +Z, then pitch around X by +lat to face camera.
    const yawRad = -(lon + 90) * (Math.PI / 180);
    const pitchRad = Math.max(-85, Math.min(85, lat)) * (Math.PI / 180);
    const qYaw = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 1, 0), yawRad);
    const qPitch = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), pitchRad);
    rotRef.current.q.copy(qPitch).multiply(qYaw).normalize();
    renderFnRef.current?.();
  };

  useEffect(() => {
    const targetLoc = selectedLocationId ?? activeExit?.locationId ?? null;
    if (targetLoc) {
      const c = geoIndex.resolveCoords(targetLoc);
      if (c) focusLatLon(c.lat, c.lon);
    } else {
      // Neutral Europe/Atlantic view (never infers user's home from UI language — UI-05)
      focusLatLon(28, 12);
    }
  }, [selectedLocationId, activeExit?.locationId, centerSeq, geoIndex]);

  // 3D Three.js SphereGeometry renderer with on-demand rendering + complete disposal (E12-02)
  useEffect(() => {
    if (mode2D || webglLost) return;
    const host = containerRef.current;
    if (!host) return;

    let renderer: THREE.WebGLRenderer;
    try {
      renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true, powerPreference: "low-power" });
    } catch {
      setWebglLost(true);
      setMode2D(true);
      return;
    }

    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    renderer.setPixelRatio(dpr);
    const w = Math.max(host.clientWidth, 320);
    const h = Math.max(host.clientHeight, 260);
    renderer.setSize(w, h);
    host.innerHTML = "";
    host.appendChild(renderer.domElement);

    const onContextLost = (ev: Event) => {
      ev.preventDefault();
      setWebglLost(true);
      setMode2D(true);
    };
    renderer.domElement.addEventListener("webglcontextlost", onContextLost, false);

    const scene = new THREE.Scene();
    const camera = new THREE.PerspectiveCamera(38, w / h, 0.1, 100);
    camera.position.set(0, 0, rotRef.current.dist / zoom);

    // Top-left directional key light + legible ambient so dark side continents stay readable (UI-05)
    scene.add(new THREE.AmbientLight(0xffffff, 0.72));
    const keyLight = new THREE.DirectionalLight(0xdbeeff, 0.9);
    keyLight.position.set(-4, 3, 4);
    scene.add(keyLight);

    const worldGroup = new THREE.Group();
    worldGroup.quaternion.copy(rotRef.current.q);
    scene.add(worldGroup);

    // 2K Natural Earth Texture Sphere
    const texCanvas = buildEarthTextureCanvas(pack, theme);
    const texture = new THREE.CanvasTexture(texCanvas);
    texture.colorSpace = THREE.SRGBColorSpace;
    const sphereGeo = new THREE.SphereGeometry(1, 64, 48);
    const sphereMat = new THREE.MeshStandardMaterial({
      map: texture,
      roughness: 0.85,
      metalness: 0.05,
    });
    const globeMesh = new THREE.Mesh(sphereGeo, sphereMat);
    worldGroup.add(globeMesh);

    // Subtle atmospheric halo (<= 12px visual rim)
    const atmoGeo = new THREE.SphereGeometry(1.035, 48, 32);
    const atmoMat = new THREE.MeshBasicMaterial({
      color: theme === "light" ? 0x6ba7e6 : 0x4ca6e8,
      transparent: true,
      opacity: 0.14,
      side: THREE.BackSide,
    });
    worldGroup.add(new THREE.Mesh(atmoGeo, atmoMat));

    // Pin markers (3D meshes on sphere surface)
    const pinGeo = new THREE.SphereGeometry(0.024, 16, 12);
    const pinMeshes: Array<{ mesh: THREE.Mesh; locId: string; vec: THREE.Vector3 }> = [];
    for (const pin of pinPoints) {
      const p3 = latLonToVec3(pin.lat, pin.lon, 1.016);
      const color = pin.isActive ? 0x62e4c0 : pin.isSelected ? 0x87b9ff : pin.available ? 0xe6f2ff : 0x738fa8;
      const mat = new THREE.MeshBasicMaterial({ color });
      const mesh = new THREE.Mesh(pinGeo, mat);
      mesh.position.set(p3.x, p3.y, p3.z);
      worldGroup.add(mesh);
      pinMeshes.push({ mesh, locId: pin.locationId, vec: new THREE.Vector3(p3.x, p3.y, p3.z) });
    }

    // Schematic great-circle arc if homeOrigin declared AND an exit is active/selected
    let arcGeo: THREE.BufferGeometry | null = null;
    let arcMat: THREE.LineBasicMaterial | null = null;
    const destPin = pinPoints.find((p) => p.isActive) ?? pinPoints.find((p) => p.isSelected);
    if (homeOrigin && destPin && isValidLatLon(homeOrigin.lat, homeOrigin.lon)) {
      const arcPts = greatCircleArc3D(homeOrigin.lat, homeOrigin.lon, destPin.lat, destPin.lon, 48, 0.15).map(
        (p) => new THREE.Vector3(p.x, p.y, p.z)
      );
      arcGeo = new THREE.BufferGeometry().setFromPoints(arcPts);
      arcMat = new THREE.LineBasicMaterial({ color: destPin.isActive ? 0x62e4c0 : 0x87b9ff });
      worldGroup.add(new THREE.Line(arcGeo, arcMat));
    }

    // On-demand render (0 CPU when idle or tab hidden — UI-05)
    const renderOnce = () => {
      if (document.hidden) return;
      worldGroup.quaternion.copy(rotRef.current.q);
      camera.position.z = Math.max(1.5, Math.min(4.2, rotRef.current.dist / zoom));
      // Hide back-hemisphere pins (E03-04)
      const camInLocal = camera.position.clone().applyQuaternion(worldGroup.quaternion.clone().invert());
      for (const pm of pinMeshes) {
        pm.mesh.visible = isPinVisible(pm.vec, camInLocal);
      }
      renderer.render(scene, camera);
    };
    renderFnRef.current = renderOnce;
    renderOnce();

    // Pointer drag (quaternion rotation without pole flip) & 5px click-vs-drag threshold
    let dragging = false;
    let startX = 0;
    let startY = 0;
    let lastX = 0;
    let lastY = 0;

    const onDown = (ev: PointerEvent) => {
      dragging = true;
      startX = lastX = ev.clientX;
      startY = lastY = ev.clientY;
      setStackMenu(null);
    };
    const onMove = (ev: PointerEvent) => {
      if (!dragging) return;
      const dx = ev.clientX - lastX;
      const dy = ev.clientY - lastY;
      lastX = ev.clientX;
      lastY = ev.clientY;
      const qYaw = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 1, 0), dx * 0.005);
      const qPitch = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), dy * 0.005);
      rotRef.current.q.premultiply(qYaw).premultiply(qPitch).normalize();
      renderOnce();
    };
    const onUp = (ev: PointerEvent) => {
      if (!dragging) return;
      dragging = false;
      if (Math.hypot(ev.clientX - startX, ev.clientY - startY) < 5) {
        const rect = renderer.domElement.getBoundingClientRect();
        const ndc = new THREE.Vector2(
          ((ev.clientX - rect.left) / rect.width) * 2 - 1,
          -((ev.clientY - rect.top) / rect.height) * 2 + 1
        );
        const raycaster = new THREE.Raycaster();
        raycaster.setFromCamera(ndc, camera);
        const visibleMeshes = pinMeshes.filter((p) => p.mesh.visible).map((p) => p.mesh);
        const hits = raycaster.intersectObjects(visibleMeshes, false);
        if (hits.length > 0) {
          const hitMesh = hits[0]!.object;
          const found = pinMeshes.find((p) => p.mesh === hitMesh);
          if (found) onSelectLocation(found.locId);
        }
      }
    };
    const onResize = () => {
      const nw = Math.max(host.clientWidth, 320);
      const nh = Math.max(host.clientHeight, 260);
      camera.aspect = nw / nh;
      camera.updateProjectionMatrix();
      renderer.setSize(nw, nh);
      renderOnce();
    };

    renderer.domElement.addEventListener("pointerdown", onDown);
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("resize", onResize);

    return () => {
      renderFnRef.current = null;
      renderer.domElement.removeEventListener("webglcontextlost", onContextLost);
      renderer.domElement.removeEventListener("pointerdown", onDown);
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("resize", onResize);
      sphereGeo.dispose();
      sphereMat.dispose();
      atmoGeo.dispose();
      atmoMat.dispose();
      pinGeo.dispose();
      texture.dispose();
      arcGeo?.dispose();
      arcMat?.dispose();
      for (const pm of pinMeshes) (pm.mesh.material as THREE.Material).dispose();
      renderer.dispose();
    };
  }, [mode2D, webglLost, pack, pinPoints, theme, zoom, homeOrigin, onSelectLocation]);

  // 2D Equirectangular Fallback Canvas (used when WebGL unavailable/lost or user switches to 2D)
  useEffect(() => {
    if (!mode2D && !webglLost) return;
    const canvas = canvas2DRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;

    const w = 960;
    const h = 480;
    canvas.width = w;
    canvas.height = h;
    const base = buildEarthTextureCanvas(pack, theme);
    ctx.drawImage(base, 0, 0, w, h);

    // Draw schematic antimeridian-safe 2D great-circle arc
    const destPin = pinPoints.find((p) => p.isActive) ?? pinPoints.find((p) => p.isSelected);
    if (homeOrigin && destPin && isValidLatLon(homeOrigin.lat, homeOrigin.lon)) {
      const segs = greatCircleArc2DSplit(homeOrigin.lat, homeOrigin.lon, destPin.lat, destPin.lon);
      ctx.strokeStyle = destPin.isActive ? "#62E4C0" : "#87B9FF";
      ctx.lineWidth = 2;
      ctx.setLineDash(destPin.isActive ? [] : [6, 4]);
      for (const seg of segs) {
        ctx.beginPath();
        seg.forEach((pt, idx) => {
          const x = ((pt.lon + 180) / 360) * w;
          const y = ((90 - pt.lat) / 180) * h;
          if (idx === 0) ctx.moveTo(x, y);
          else ctx.lineTo(x, y);
        });
        ctx.stroke();
      }
      ctx.setLineDash([]);
    }

    // Screen-space clustering for pins
    const screenInputs: ScreenMarkerInput[] = pinPoints.map((p) => ({
      id: p.locationId,
      x: ((p.lon + 180) / 360) * w,
      y: ((90 - p.lat) / 180) * h,
      lat: p.lat,
      lon: p.lon,
      priority: p.isActive ? 3 : p.isSelected ? 2 : p.available ? 1 : 0,
    }));
    const clusters = clusterMarkers(screenInputs, 18);
    for (const c of clusters) {
      const p = pinPoints.find((x) => x.locationId === c.primary.id);
      ctx.beginPath();
      ctx.arc(c.x, c.y, c.items.length > 1 ? 9 : 6, 0, Math.PI * 2);
      ctx.fillStyle = p?.isActive ? "#62E4C0" : p?.isSelected ? "#87B9FF" : "#F1F7FD";
      ctx.fill();
      ctx.strokeStyle = "#071424";
      ctx.lineWidth = 2;
      ctx.stroke();
      if (c.items.length > 1) {
        ctx.fillStyle = "#071424";
        ctx.font = "bold 10px Inter, sans-serif";
        ctx.textAlign = "center";
        ctx.textBaseline = "middle";
        ctx.fillText(String(c.items.length), c.x, c.y);
      }
    }
  }, [mode2D, webglLost, pack, theme, pinPoints, homeOrigin]);

  const handle2DClick = (ev: React.MouseEvent<HTMLCanvasElement>) => {
    const canvas = canvas2DRef.current;
    if (!canvas) return;
    const rect = canvas.getBoundingClientRect();
    const x = ((ev.clientX - rect.left) / rect.width) * 960;
    const y = ((ev.clientY - rect.top) / rect.height) * 480;
    const screenInputs: ScreenMarkerInput[] = pinPoints.map((p) => ({
      id: p.locationId,
      x: ((p.lon + 180) / 360) * 960,
      y: ((90 - p.lat) / 180) * 480,
      lat: p.lat,
      lon: p.lon,
      priority: p.isActive ? 3 : p.isSelected ? 2 : 1,
    }));
    const clusters = clusterMarkers(screenInputs, 18);
    for (const c of clusters) {
      if (Math.hypot(c.x - x, c.y - y) <= 16) {
        if (c.items.length > 1 && c.sameCoords) {
          setStackMenu({ x: ev.clientX - rect.left, y: ev.clientY - rect.top, ids: c.items.map((i) => i.id) });
        } else {
          onSelectLocation(c.primary.id);
        }
        return;
      }
    }
  };

  return (
    <div className="globe-area" data-testid="atlas-stage" data-renderer={mode2D || webglLost ? "2d-fallback" : "3d-webgl"} data-reduced-motion={reducedMotion ? "true" : "false"}>
      {mode2D || webglLost ? (
        <div style={{ width: "100%", height: "100%", display: "flex", alignItems: "center", justifyContent: "center", padding: 16 }}>
          <canvas
            ref={canvas2DRef}
            onClick={handle2DClick}
            role="img"
            aria-label={lang === "el" ? "Επίπεδος παγκόσμιος χάρτης 2D" : "2D flat world map"}
            style={{ maxWidth: "100%", maxHeight: "100%", borderRadius: 14, border: "1px solid var(--border)", cursor: "pointer" }}
          />
        </div>
      ) : (
        <div
          ref={containerRef}
          role="img"
          aria-label={lang === "el" ? "Διαδραστική τρισδιάστατη υδρόγειος ολόκληρης της Γης" : "Interactive 3D Earth globe"}
          style={{ width: "100%", height: "100%", cursor: "grab" }}
        />
      )}

      {stackMenu && (
        <div className="country-popover" style={{ left: stackMenu.x, top: stackMenu.y }}>
          <strong>{lang === "el" ? "Πολλαπλές τοποθεσίες" : "Coincident locations"}</strong>
          <div style={{ display: "flex", flexDirection: "column", gap: 6, marginTop: 8 }}>
            {stackMenu.ids.map((id) => (
              <button
                key={id}
                className="btn"
                onClick={() => {
                  onSelectLocation(id);
                  setStackMenu(null);
                }}
              >
                {id}
              </button>
            ))}
          </div>
        </div>
      )}

      {/* Right-side map tools (UI-01): +, -, Center, 2D/3D */}
      <div className="globe-tools" role="group" aria-label={lang === "el" ? "Χειριστήρια χάρτη" : "Map controls"}>
        <button className="icon-btn" title="Zoom in" aria-label="Zoom in" onClick={() => setZoom((z) => Math.min(2.2, Number((z + 0.25).toFixed(2))))}>
          <Plus size={16} />
        </button>
        <button className="icon-btn" title="Zoom out" aria-label="Zoom out" onClick={() => setZoom((z) => Math.max(0.75, Number((z - 0.25).toFixed(2))))}>
          <Minus size={16} />
        </button>
        <button
          className="icon-btn"
          title={t(lang, "globe.center")}
          aria-label={t(lang, "globe.center")}
          onClick={() => {
            setZoom(1);
            setCenterSeq((s) => s + 1);
          }}
        >
          <Compass size={16} />
        </button>
        <button
          className="icon-btn"
          data-testid="toggle-2d-3d"
          title={mode2D ? t(lang, "globe.mode3d") : t(lang, "globe.mode2d")}
          aria-label={mode2D ? t(lang, "globe.mode3d") : t(lang, "globe.mode2d")}
          disabled={webglLost}
          onClick={() => setMode2D((m) => !m)}
        >
          {mode2D ? <Globe size={16} /> : <MapIcon size={16} />}
        </button>
      </div>
    </div>
  );
};
