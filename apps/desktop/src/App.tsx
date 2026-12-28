// Main Cave VPN Desktop Shell (UI-01..UI-13, P02-02..P02-05, P03-03..P03-06,
// P04-04..P04-06, P05-05, P06-06). Zero external runtime network requests.
import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Globe,
  Sliders,
  Shield,
  Flame,
  Laptop,
  Activity,
  HelpCircle,
  Settings,
  Info,
  Menu,
  X,
} from "lucide-react";
import type { ConnState, FilterCategory, Profile } from "@cavevpn/contracts";
import { type ExitRecord, GeoIndex, loadAtlasPack } from "@cavevpn/atlas";
import { type Lang, type ThemeName, STATE_LABELS, t } from "@cavevpn/ui";
import { GlobeCanvas } from "./components/GlobeCanvas";
import { LocationExplorer } from "./components/LocationExplorer";
import {
  AddExitModal,
  DevicesView,
  DiagnosticsDrawer,
  FiltersView,
  FirewallView,
  MetricsView,
  OnboardingWizard,
  ProfilesView,
  SettingsHelpView,
  StatusIcon,
} from "./components/OverlaysAndViews";

type NavRoute = "connect" | "profiles" | "filters" | "firewall" | "devices" | "metrics" | "help" | "settings";

function formatCheck(lang: Lang, v: string): string {
  if (lang === "en") {
    if (v === "pass") return "Verified";
    if (v === "fail") return "Failed";
    if (v === "pending") return "Checking";
    return "Unknown";
  }
  if (v === "pass") return "Επιβεβαιωμένο";
  if (v === "fail") return "Αποτυχία";
  if (v === "pending") return "Έλεγχος";
  return "Άγνωστο";
}

const INITIAL_EXITS: ExitRecord[] = [
  {
    exitId: "exit-home-gw",
    label: "Οικιακή Πύλη · Αθήνα",
    locationId: "GR-ATH",
    locationKind: "declared",
    transport: "wireguard",
    capabilities: ["ipv4", "ipv6", "filters", "dns"],
    enabled: true,
    health: "up",
    lastCheckedAt: "2026-12-28T10:00:00Z",
    rttMs: 4,
    publicIpVerified: false,
    costNote: "0€ (τοπικός εξοπλισμός)",
    isHomeGateway: true,
  },
  {
    exitId: "exit-lab-fra",
    label: "Δικός σου Exit #1 · Φρανκφούρτη",
    locationId: "DE-FRA",
    locationKind: "declared",
    transport: "wireguard",
    capabilities: ["ipv4", "ipv6", "filters", "dns"],
    enabled: true,
    health: "up",
    lastCheckedAt: "2026-12-28T10:00:00Z",
    rttMs: 28,
    publicIpVerified: true,
    costNote: "Εργαστηριακή έξοδος (D-01 εκκρεμεί)",
  },
  {
    exitId: "exit-lab-ams",
    label: "Δικός σου Exit #2 · Άμστερνταμ",
    locationId: "NL-AMS",
    locationKind: "declared",
    transport: "wireguard",
    capabilities: ["ipv4", "ipv6", "dns"],
    enabled: true,
    health: "up",
    lastCheckedAt: "2026-12-28T10:00:00Z",
    rttMs: 36,
    publicIpVerified: true,
    costNote: "Εργαστηριακή έξοδος",
  },
];

const INITIAL_PROFILES: Profile[] = [
  {
    profileId: "prof-combined",
    displayName: "Συνδυασμένη προστασία",
    routingMode: "GATEWAY_EXIT",
    dnsPolicy: "gateway",
    failureMode: "block",
    preferredExitId: "exit-lab-fra",
    lanAccess: false,
    preset: "combined",
    revision: 1,
  },
  {
    profileId: "prof-direct",
    displayName: "Απευθείας VPN",
    routingMode: "DIRECT",
    dnsPolicy: "tunnel",
    failureMode: "block",
    preferredExitId: "exit-lab-fra",
    lanAccess: false,
    preset: "none",
    revision: 1,
  },
  {
    profileId: "prof-movie",
    displayName: "Βραδιά ταινίας",
    routingMode: "DIRECT",
    dnsPolicy: "tunnel",
    failureMode: "block",
    preferredExitId: "exit-lab-fra",
    lanAccess: false,
    preset: "movie",
    revision: 1,
  },
  {
    profileId: "prof-home",
    displayName: "Σπίτι (Φίλτρα · Οικιακή IP)",
    routingMode: "HOME_GATEWAY",
    dnsPolicy: "gateway",
    failureMode: "keep-last",
    preferredExitId: "exit-home-gw",
    lanAccess: true,
    preset: "none",
    revision: 1,
  },
  {
    profileId: "prof-local",
    displayName: "Τοπικά φίλτρα (χωρίς VPN)",
    routingMode: "LOCAL_FILTER",
    dnsPolicy: "local-filter",
    failureMode: "keep-last",
    preferredExitId: null,
    lanAccess: true,
    preset: "none",
    revision: 1,
  },
];

const INITIAL_FILTERS: FilterCategory[] = [
  { category: "malware", enabled: true, listState: "bundled", source: "urlhaus-cc0-curated-snapshot", license: "CC0-1.0", version: "2026.12.28", ruleCount: 60 },
  { category: "phishing", enabled: true, listState: "bundled", source: "curated-phishing-cc0-snapshot", license: "CC0-1.0", version: "2026.12.28", ruleCount: 62 },
  { category: "trackers", enabled: true, listState: "bundled", source: "curated-permissive-trackers-baseline", license: "CC0-1.0", version: "2026.12.28", ruleCount: 124 },
  { category: "ads", enabled: true, listState: "bundled", source: "curated-permissive-ads-baseline", license: "CC0-1.0", version: "2026.12.28", ruleCount: 123 },
];

export const App: React.FC = () => {
  const isTauri = typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
  const urlParams = useMemo(() => new URLSearchParams(window.location.search), []);
  const initialLang: Lang = urlParams.get("lang") === "en" ? "en" : "el";
  const initialTheme: ThemeName =
    urlParams.get("theme") === "light" ? "light" : urlParams.get("theme") === "high-contrast" ? "high-contrast" : "dark";
  const force2D = urlParams.get("mode") === "2d";
  const zeroExitsDemo = urlParams.get("exits") === "0";
  const showWizardInitially = urlParams.get("onboarding") === "1";

  const { pack } = useMemo(() => loadAtlasPack(), []);
  const geoIndex = useMemo(() => new GeoIndex(pack), [pack]);

  const [lang, setLang] = useState<Lang>(initialLang);
  const [theme, setTheme] = useState<ThemeName>(initialTheme);
  const [reducedMotion, setReducedMotion] = useState(false);
  const [route, setRoute] = useState<NavRoute>("connect");
  const [showOnboarding, setShowOnboarding] = useState(showWizardInitially);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [addExitOpen, setAddExitOpen] = useState(false);
  const [mobileLocOpen, setMobileLocOpen] = useState(false);

  const [exits, setExits] = useState<ExitRecord[]>(zeroExitsDemo ? [] : INITIAL_EXITS);
  const [profiles, setProfiles] = useState<Profile[]>(INITIAL_PROFILES);
  const [selectedProfileId, setSelectedProfileId] = useState<string>("prof-combined");
  const [favorites, setFavorites] = useState<string[]>(["DE-FRA"]);
  const [filters, setFilters] = useState<FilterCategory[]>(INITIAL_FILTERS);
  const [dotProvider, setDotProvider] = useState("quad9-secured");
  const [historyEnabled, setHistoryEnabled] = useState(false);

  // Strictly independent selectedLocationId / selectedExitId / requestedExitId / activeExitId (Section 6 & E05-03)
  const [selectedLocationId, setSelectedLocationId] = useState<string | null>(zeroExitsDemo ? null : "DE-FRA");
  const [selectedExitId, setSelectedExitId] = useState<string | null>(zeroExitsDemo ? null : "exit-lab-fra");
  const [requestedExitId, setRequestedExitId] = useState<string | null>(null);
  const [activeExitId, setActiveExitId] = useState<string | null>(null);
  const [connState, setConnState] = useState<ConnState>("OFF");
  const [checks, setChecks] = useState({ tunnel: "unknown", dns: "unknown", egressV4: "unknown", egressV6: "unknown", block: "unknown" });
  const [observedIp, setObservedIp] = useState<string | null>(null);

  const detailsBtnRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    document.documentElement.setAttribute("data-theme", theme);
    document.documentElement.setAttribute("lang", lang);
  }, [theme, lang]);

  // Esc closes topmost modal/drawer and restores focus (UI-06, E02-04)
  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        if (addExitOpen) setAddExitOpen(false);
        else if (drawerOpen) {
          setDrawerOpen(false);
          detailsBtnRef.current?.focus();
        } else if (mobileLocOpen) {
          setMobileLocOpen(false);
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [addExitOpen, drawerOpen, mobileLocOpen]);

  const activeExit = useMemo(() => exits.find((e) => e.exitId === activeExitId) ?? null, [exits, activeExitId]);
  const selectedExit = useMemo(() => exits.find((e) => e.exitId === selectedExitId) ?? null, [exits, selectedExitId]);
  const selectedProfile = useMemo(
    () => profiles.find((p) => p.profileId === selectedProfileId) ?? profiles[0]!,
    [profiles, selectedProfileId]
  );

  const handleSelectLocation = useCallback(
    (locId: string, exitId?: string | null) => {
      // Preview selection ONLY — NEVER initiates network mutation (UI-04, E05-03)
      setSelectedLocationId(locId);
      if (exitId !== undefined) {
        setSelectedExitId(exitId);
      } else {
        const match = exits.find((e) => e.locationId === locId || e.locationId.startsWith(locId + "-"));
        setSelectedExitId(match?.exitId ?? null);
      }
    },
    [exits]
  );

  const handlePrimaryAction = () => {
    if (connState === "EXIT_ACTIVE" || connState === "HOME_ACTIVE" || connState === "LOCAL_FILTERS") {
      // If user selected a different exit while connected -> Switch Exit
      if (selectedExit && selectedExit.exitId !== activeExitId && selectedProfile.routingMode !== "LOCAL_FILTER") {
        setRequestedExitId(selectedExit.exitId);
        setConnState("CHECKING");
        window.setTimeout(() => {
          setActiveExitId(selectedExit.exitId);
          setRequestedExitId(null);
          setConnState(selectedExit.isHomeGateway ? "HOME_ACTIVE" : "EXIT_ACTIVE");
          setObservedIp(selectedExit.isHomeGateway ? "10.77.20.2" : selectedExit.exitId === "exit-lab-ams" ? "10.77.99.40" : "10.77.99.30");
          setChecks({ tunnel: "pass", dns: "pass", egressV4: "pass", egressV6: "pass", block: "pass" });
        }, reducedMotion ? 10 : 120);
        return;
      }
      // Disconnect
      setConnState("DISCONNECTING");
      window.setTimeout(() => {
        setActiveExitId(null);
        setRequestedExitId(null);
        setObservedIp(null);
        setChecks({ tunnel: "unknown", dns: "unknown", egressV4: "unknown", egressV6: "unknown", block: "unknown" });
        setConnState("OFF");
      }, reducedMotion ? 10 : 100);
      return;
    }

    if (selectedProfile.routingMode === "LOCAL_FILTER") {
      setConnState("CHECKING");
      window.setTimeout(() => {
        setConnState("LOCAL_FILTERS");
        setChecks({ tunnel: "unknown", dns: "pass", egressV4: "unknown", egressV6: "unknown", block: "unknown" });
      }, reducedMotion ? 10 : 100);
      return;
    }

    if (!selectedExit) {
      setAddExitOpen(true);
      return;
    }

    setRequestedExitId(selectedExit.exitId);
    setConnState("CONNECTING");
    window.setTimeout(() => {
      setConnState("CHECKING");
      setChecks({ tunnel: "pass", dns: "pending", egressV4: "unknown", egressV6: "unknown", block: "pass" });
      window.setTimeout(() => {
        setActiveExitId(selectedExit.exitId);
        setRequestedExitId(null);
        setConnState(selectedExit.isHomeGateway ? "HOME_ACTIVE" : "EXIT_ACTIVE");
        setObservedIp(selectedExit.isHomeGateway ? "10.77.20.2" : selectedExit.exitId === "exit-lab-ams" ? "10.77.99.40" : "10.77.99.30");
        setChecks({ tunnel: "pass", dns: "pass", egressV4: "pass", egressV6: "pass", block: "pass" });
      }, reducedMotion ? 10 : 120);
    }, reducedMotion ? 10 : 100);
  };

  const pillClass =
    connState === "EXIT_ACTIVE" || connState === "HOME_ACTIVE" || connState === "LOCAL_FILTERS"
      ? "ok"
      : connState === "BLOCKED" || connState === "ERROR"
      ? "danger"
      : connState === "OFF"
      ? ""
      : "warn";

  const selectedLocInfo = selectedLocationId ? geoIndex.resolveCoords(selectedLocationId) : null;
  const isConnected = connState === "EXIT_ACTIVE" || connState === "HOME_ACTIVE" || connState === "LOCAL_FILTERS";
  const primaryLabel =
    isConnected && selectedExit && selectedExit.exitId !== activeExitId && selectedProfile.routingMode !== "LOCAL_FILTER"
      ? t(lang, "cta.switchExit")
      : isConnected
      ? t(lang, "cta.disconnect")
      : selectedProfile.routingMode === "LOCAL_FILTER"
      ? t(lang, "cta.enableFilters")
      : !selectedExit
      ? t(lang, "loc.addExit")
      : t(lang, "cta.connect");

  const navItems: Array<{ id: NavRoute; label: string; icon: React.ReactNode }> = [
    { id: "connect", label: t(lang, "nav.connect"), icon: <Globe size={20} /> },
    { id: "profiles", label: t(lang, "nav.profiles"), icon: <Sliders size={20} /> },
    { id: "filters", label: t(lang, "nav.filters"), icon: <Shield size={20} /> },
    { id: "firewall", label: t(lang, "nav.firewall"), icon: <Flame size={20} /> },
    { id: "devices", label: t(lang, "nav.devices"), icon: <Laptop size={20} /> },
    { id: "metrics", label: t(lang, "nav.metrics"), icon: <Activity size={20} /> },
  ];

  return (
    <div className="app-root">
      {/* Visible non-hideable Simulation Banner whenever not running against native privileged Tauri agent */}
      {!isTauri && (
        <div className="sim-banner" role="status" data-testid="sim-banner">
          <span>{t(lang, "sim.banner")}</span>
          <span>Atlas: {pack.countries.length} {lang === "el" ? "χώρες (Natural Earth offline)" : "countries (offline)"}</span>
        </div>
      )}

      <div className="app-shell">
        {/* Left Navigation Rail (UI-01) */}
        <nav className="nav-rail" aria-label={lang === "el" ? "Κύρια πλοήγηση" : "Primary navigation"}>
          <div className="brand-mark" title="Cave VPN">
            {/* Original geometric compass-shield emblem (32x32) */}
            <svg width="32" height="32" viewBox="0 0 32 32" aria-hidden="true">
              <rect x="2" y="2" width="28" height="28" rx="9" fill="var(--bg-elevated)" stroke="var(--primary)" strokeWidth="1.5" />
              <circle cx="16" cy="16" r="8" fill="none" stroke="var(--verified)" strokeWidth="1.5" />
              <polygon points="16,9 19,16 16,23 13,16" fill="var(--primary)" />
            </svg>
          </div>

          <div className="nav-group">
            {navItems.map((item) => (
              <button
                key={item.id}
                className="nav-btn"
                title={item.label}
                aria-label={item.label}
                aria-current={route === item.id ? "page" : undefined}
                data-testid={`nav-${item.id}`}
                onClick={() => setRoute(item.id)}
              >
                {item.icon}
              </button>
            ))}
          </div>

          <div className="nav-spacer" />

          <div className="nav-group">
            <button
              className="nav-btn"
              title={t(lang, "nav.help")}
              aria-label={t(lang, "nav.help")}
              aria-current={route === "help" ? "page" : undefined}
              data-testid="nav-help"
              onClick={() => setRoute("help")}
            >
              <HelpCircle size={20} />
            </button>
            <button
              className="nav-btn"
              title={t(lang, "nav.settings")}
              aria-label={t(lang, "nav.settings")}
              aria-current={route === "settings" ? "page" : undefined}
              data-testid="nav-settings"
              onClick={() => setRoute("settings")}
            >
              <Settings size={20} />
            </button>
          </div>
        </nav>

        {route === "connect" ? (
          <>
            <LocationExplorer
              geoIndex={geoIndex}
              exits={exits}
              favorites={favorites}
              selectedLocationId={selectedLocationId}
              activeExitId={activeExitId}
              lang={lang}
              mobileOpen={mobileLocOpen}
              onCloseMobile={() => setMobileLocOpen(false)}
              onSelectLocation={handleSelectLocation}
              onToggleFavorite={(locId) =>
                setFavorites((prev) => (prev.includes(locId) ? prev.filter((x) => x !== locId) : [...prev, locId]))
              }
              onOpenAddExit={() => setAddExitOpen(true)}
            />

            <main className="main-stage">
              {/* Top 64px Status Strip */}
              <header className="top-bar">
                <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                  <button
                    className="btn mobile-loc-toggle"
                    onClick={() => setMobileLocOpen((v) => !v)}
                    aria-label={t(lang, "loc.title")}
                  >
                    {mobileLocOpen ? <X size={16} /> : <Menu size={16} />}
                    <span>{t(lang, "loc.title")}</span>
                  </button>
                  <div className={`status-pill ${pillClass}`} role="status" aria-live="polite" data-testid="status-pill">
                    <StatusIcon state={connState} />
                    <span>{STATE_LABELS[lang][connState]}</span>
                  </div>
                </div>

                <button
                  ref={detailsBtnRef}
                  className="btn"
                  onClick={() => setDrawerOpen(true)}
                  data-testid="btn-details"
                >
                  <Info size={15} />
                  <span>{t(lang, "cta.details")}</span>
                </button>
              </header>

              {/* Central 3D Globe / 2D Atlas */}
              <div style={{ flex: 1, minHeight: 0, position: "relative", display: "flex", flexDirection: "column" }}>
                <GlobeCanvas
                  pack={pack}
                  geoIndex={geoIndex}
                  exits={exits}
                  selectedLocationId={selectedLocationId}
                  activeExitId={activeExitId}
                  requestedExitId={requestedExitId}
                  homeOrigin={{ lat: 37.9838, lon: 23.7275 }}
                  theme={theme}
                  lang={lang}
                  reducedMotion={reducedMotion}
                  force2D={force2D}
                  onSelectLocation={(locId) => handleSelectLocation(locId)}
                />

                {/* Popover when user inspects a country with zero configured exits (Section 6 / UI-04) */}
                {selectedLocationId && !selectedExit && selectedLocInfo && (
                  <div className="country-popover" data-testid="no-exit-popover">
                    <div style={{ fontWeight: 600, marginBottom: 4 }}>
                      {lang === "el" ? selectedLocInfo.labelEl : selectedLocInfo.labelEn}
                    </div>
                    <div style={{ fontSize: 13, color: "var(--text-sec)", marginBottom: 10 }}>
                      {t(lang, "loc.noExitHere")} —{" "}
                      {lang === "el"
                        ? "Χρειάζεται δικός σου server εξόδου (ρόλος exit) ή υπάρχον προφίλ WireGuard."
                        : "Requires your own exit server (exit role) or an authorized WireGuard profile."}
                    </div>
                    <button className="btn" onClick={() => setAddExitOpen(true)}>
                      {t(lang, "loc.howToAdd")}
                    </button>
                  </div>
                )}
              </div>

              {/* Bottom Connection Dock (UI-01, UI-06) */}
              <section className="dock-wrap" aria-label={lang === "el" ? "Έλεγχος σύνδεσης" : "Connection control"}>
                <div className="conn-dock">
                  <div className="dock-top">
                    <div className="dock-info">
                      <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
                        <select
                          aria-label={t(lang, "nav.profiles")}
                          className="btn"
                          value={selectedProfileId}
                          onChange={(e) => setSelectedProfileId(e.target.value)}
                          data-testid="dock-profile-select"
                        >
                          {profiles.map((p) => (
                            <option key={p.profileId} value={p.profileId}>
                              {p.displayName}
                            </option>
                          ))}
                        </select>
                      </div>

                      {activeExit && selectedExit && activeExit.exitId !== selectedExit.exitId ? (
                        <div style={{ fontSize: 13 }}>
                          <div>
                            <strong>{t(lang, "dock.active")}:</strong> {activeExit.label}
                          </div>
                          <div style={{ color: "var(--selected)" }}>
                            <strong>{t(lang, "dock.selected")}:</strong> {selectedExit.label}
                          </div>
                        </div>
                      ) : (
                        <div className="dock-exit-name">
                          {selectedProfile.routingMode === "LOCAL_FILTER"
                            ? lang === "el"
                              ? "Τοπικά φίλτρα · Οικιακό δίκτυο"
                              : "Local DNS filters · Home network"
                            : selectedExit
                            ? selectedExit.label
                            : lang === "el"
                            ? "Καμία επιλεγμένη έξοδος"
                            : "No exit selected"}
                        </div>
                      )}
                    </div>

                    <button
                      className={`btn ${isConnected && (!selectedExit || selectedExit.exitId === activeExitId) ? "" : "btn-primary"}`}
                      style={{ minWidth: 176, minHeight: 48, fontSize: 15, borderRadius: 12 }}
                      onClick={handlePrimaryAction}
                      data-testid="primary-cta"
                    >
                      {primaryLabel}
                    </button>
                  </div>

                  <div className="dock-proof-row">
                    <span className="proof-chip">
                      <strong>{t(lang, "dock.active")}:</strong> {activeExit ? activeExit.label : "—"}
                    </span>
                    <span className="proof-chip">
                      <strong>DNS:</strong> {formatCheck(lang, checks.dns)}
                    </span>
                    <span className="proof-chip">
                      <strong>IPv6:</strong> {formatCheck(lang, checks.egressV6)}
                    </span>
                    <span className="proof-chip">
                      <strong>{lang === "el" ? "Αποκλεισμός:" : "Block:"}</strong> {formatCheck(lang, checks.block)}
                    </span>
                  </div>
                </div>
              </section>
            </main>
          </>
        ) : route === "profiles" ? (
          <ProfilesView
            lang={lang}
            profiles={profiles}
            selectedProfileId={selectedProfileId}
            onSelectProfile={setSelectedProfileId}
            onCloneProfile={(p) =>
              setProfiles((prev) => [
                ...prev,
                { ...p, profileId: `${p.profileId}-copy-${prev.length}`, displayName: `${p.displayName} (Αντίγραφο)` },
              ])
            }
          />
        ) : route === "filters" ? (
          <FiltersView
            lang={lang}
            categories={filters}
            dotProvider={dotProvider}
            onDotChange={setDotProvider}
            onToggleCategory={(cat) =>
              setFilters((prev) => prev.map((f) => (f.category === cat ? { ...f, enabled: !f.enabled } : f)))
            }
          />
        ) : route === "firewall" ? (
          <FirewallView lang={lang} />
        ) : route === "devices" ? (
          <DevicesView lang={lang} />
        ) : route === "metrics" ? (
          <MetricsView lang={lang} historyEnabled={historyEnabled} onToggleHistory={() => setHistoryEnabled((v) => !v)} />
        ) : (
          <SettingsHelpView
            mode={route === "help" ? "help" : "settings"}
            lang={lang}
            theme={theme}
            reducedMotion={reducedMotion}
            onLangChange={setLang}
            onThemeChange={setTheme}
            onReducedMotionChange={setReducedMotion}
            onReopenOnboarding={() => setShowOnboarding(true)}
          />
        )}
      </div>

      {showOnboarding && (
        <OnboardingWizard
          lang={lang}
          theme={theme}
          onLangChange={setLang}
          onThemeChange={setTheme}
          onFinish={(choice) => {
            setShowOnboarding(false);
            if (choice === "local") setSelectedProfileId("prof-local");
            if (choice === "wg") setAddExitOpen(true);
          }}
        />
      )}

      <DiagnosticsDrawer
        open={drawerOpen}
        lang={lang}
        state={connState}
        activeExit={activeExit}
        checks={checks}
        observedIp={observedIp}
        lastCheckedAt="2026-12-28 12:00 UTC"
        onClose={() => {
          setDrawerOpen(false);
          detailsBtnRef.current?.focus();
        }}
      />

      <AddExitModal
        open={addExitOpen}
        lang={lang}
        geoIndex={geoIndex}
        onClose={() => setAddExitOpen(false)}
        onSave={(ex) => {
          setExits((prev) => [...prev, ex]);
          setSelectedLocationId(ex.locationId);
          setSelectedExitId(ex.exitId);
        }}
      />
    </div>
  );
};
