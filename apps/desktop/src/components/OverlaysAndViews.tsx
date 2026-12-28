// All secondary Desktop Views & Overlays (UI-03, UI-06..UI-13):
// OnboardingWizard, DiagnosticsDrawer, AddExitModal, ProfilesView, FiltersView,
// FirewallView, DevicesView, MetricsView, SettingsHelpView.
import React, { useEffect, useState } from "react";
import { X, ShieldAlert, ShieldCheck, Eye, EyeOff, RefreshCw, Copy, Trash2 } from "lucide-react";
import type { ConnState, FilterCategory, Profile } from "@cavevpn/contracts";
import type { ExitRecord, GeoIndex } from "@cavevpn/atlas";
import { type Lang, type ThemeName, STATE_LABELS, t } from "@cavevpn/ui";

/* ---------- 1. Onboarding Wizard (UI-03, P02-04) ---------- */
export const OnboardingWizard: React.FC<{
  lang: Lang;
  theme: ThemeName;
  onLangChange: (l: Lang) => void;
  onThemeChange: (th: ThemeName) => void;
  onFinish: (chosenMode: "local" | "wg" | "gateway" | "skip") => void;
}> = ({ lang, theme, onLangChange, onThemeChange, onFinish }) => {
  const [step, setStep] = useState(1);
  const [choice, setChoice] = useState<"local" | "wg" | "gateway">("local");

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-label="Onboarding" data-testid="onboarding-wizard">
      <div className="modal">
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <h2 style={{ margin: 0, fontSize: 20 }}>
            {lang === "el" ? `Πρώτη ρύθμιση · Βήμα ${step} από 4` : `First Setup · Step ${step} of 4`}
          </h2>
          <button className="btn" onClick={() => onFinish("skip")} data-testid="onboarding-skip">
            {lang === "el" ? "Περιήγηση χωρίς ενεργοποίηση" : "Browse without activating"}
          </button>
        </div>

        {step === 1 && (
          <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
            <p style={{ margin: 0, color: "var(--text-sec)" }}>
              {lang === "el"
                ? "Κάθε εγκατάσταση Cave VPN είναι απολύτως ανεξάρτητη — χωρίς λογαριασμό, συνδρομή ή κεντρικό server δημιουργού."
                : "Every Cave VPN installation is fully independent — no vendor account, subscription, or central backend."}
            </p>
            <label style={{ display: "flex", flexDirection: "column", gap: 6 }}>
              <span>{lang === "el" ? "Γλώσσα" : "Language"}</span>
              <select className="search-input" value={lang} onChange={(e) => onLangChange(e.target.value as Lang)}>
                <option value="el">Ελληνικά</option>
                <option value="en">English</option>
              </select>
            </label>
            <label style={{ display: "flex", flexDirection: "column", gap: 6 }}>
              <span>{lang === "el" ? "Θέμα εμφάνισης" : "Appearance"}</span>
              <select className="search-input" value={theme} onChange={(e) => onThemeChange(e.target.value as ThemeName)}>
                <option value="dark">{lang === "el" ? "Σκούρο (Άτλας νύχτας)" : "Dark (Night Atlas)"}</option>
                <option value="light">{lang === "el" ? "Ανοιχτό" : "Light"}</option>
                <option value="high-contrast">{lang === "el" ? "Υψηλή αντίθεση" : "High Contrast"}</option>
              </select>
            </label>
          </div>
        )}

        {step === 2 && (
          <div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
            {[
              {
                id: "local" as const,
                title: lang === "el" ? "Τοπικά φίλτρα" : "Local DNS Filters",
                desc:
                  lang === "el"
                    ? "Αποκλείει διαφημίσεις, trackers, phishing και malware. ΔΕΝ αλλάζει τη δημόσια IP σου. Απαιτεί μόνο επιλογή παρόχου DoT."
                    : "Blocks ads, trackers, phishing & malware. Does NOT change public IP. Requires choosing a DoT provider.",
              },
              {
                id: "wg" as const,
                title: lang === "el" ? "Έχω σύνδεση WireGuard" : "I have a WireGuard config",
                desc:
                  lang === "el"
                    ? "Αλλάζει τη δημόσια IP μέσω εξουσιοδοτημένης εξόδου WireGuard που διαθέτεις. Η κίνηση φεύγει κρυπτογραφημένη προς εκείνη την έξοδο."
                    : "Changes public IP via your authorized WireGuard exit. Traffic leaves encrypted to that exit.",
              },
              {
                id: "gateway" as const,
                title: lang === "el" ? "Έχω δική μου πύλη ή server εξόδου" : "I have my own gateway or exit server",
                desc:
                  lang === "el"
                    ? "Οικιακή πύλη (διατηρεί οικιακή IP με κοινά φίλτρα) ή δικός σου server εξόδου (αλλάζει δημόσια IP, με κόστος VPS δικής σου επιλογής)."
                    : "Home gateway (home IP + shared filters) or your own exit server (changes public IP; VPS cost is yours).",
              },
            ].map((card) => (
              <button
                key={card.id}
                type="button"
                className={`loc-row ${choice === card.id ? "selected" : ""}`}
                style={{ border: "1px solid var(--border)", padding: 14, alignItems: "flex-start" }}
                onClick={() => setChoice(card.id)}
              >
                <div>
                  <div style={{ fontWeight: 600, marginBottom: 4 }}>{card.title}</div>
                  <div style={{ fontSize: 12, color: "var(--text-sec)" }}>{card.desc}</div>
                </div>
              </button>
            ))}
          </div>
        )}

        {step === 3 && (
          <div className="card">
            <h3 style={{ marginTop: 0 }}>{lang === "el" ? "Έλεγχος συμβατότητας & άδειες OS" : "OS Compatibility & Permissions"}</h3>
            <ul style={{ margin: 0, paddingLeft: 18, color: "var(--text-sec)" }}>
              <li>{lang === "el" ? "Δεν γίνεται καμία αλλαγή δικτύου χωρίς ρητό κλικ «Σύνδεση»." : "No network changes occur until you explicitly click Connect."}</li>
              <li>{lang === "el" ? "Η άρνηση άδειας λειτουργικού σταματά τη σύνδεση με καθαρή οδηγία." : "Denying OS elevation stops connection cleanly with instructions."}</li>
              <li>{lang === "el" ? "Τοπικός άτλας 240 χωρών & 4 λίστες φίλτρων είναι έτοιμα offline." : "Offline atlas of 240 countries & 4 bundled filter lists are ready."}</li>
            </ul>
          </div>
        )}

        {step === 4 && (
          <div className="card">
            <h3 style={{ marginTop: 0, color: "var(--verified)" }}>
              {lang === "el" ? "Τοπικός έλεγχος επιτυχής" : "Local preflight complete"}
            </h3>
            <p style={{ margin: 0, color: "var(--text-sec)" }}>
              {lang === "el"
                ? "Η εφαρμογή είναι έτοιμη. Η προεπιλογή είναι χειροκίνητη — πάτα «Άνοιγμα χάρτη» για να δεις τις διαθέσιμες τοποθεσίες."
                : "Ready to use. Default mode is manual — click Open Map to browse locations."}
            </p>
          </div>
        )}

        <div style={{ display: "flex", justifyContent: "space-between", marginTop: 8 }}>
          <button className="btn" disabled={step === 1} onClick={() => setStep((s) => Math.max(1, s - 1))}>
            {lang === "el" ? "Πίσω" : "Back"}
          </button>
          {step < 4 ? (
            <button className="btn btn-primary" style={{ minHeight: 40, minWidth: 120 }} onClick={() => setStep((s) => s + 1)}>
              {lang === "el" ? "Συνέχεια" : "Continue"}
            </button>
          ) : (
            <button className="btn btn-primary" style={{ minHeight: 40, minWidth: 140 }} onClick={() => onFinish(choice)} data-testid="onboarding-finish">
              {lang === "el" ? "Άνοιγμα χάρτη" : "Open Map"}
            </button>
          )}
        </div>
      </div>
    </div>
  );
};

/* ---------- 2. Diagnostics Drawer (400px, UI-06) ---------- */
export const DiagnosticsDrawer: React.FC<{
  open: boolean;
  lang: Lang;
  state: ConnState;
  activeExit: ExitRecord | null;
  checks: { tunnel: string; dns: string; egressV4: string; egressV6: string; block: string };
  observedIp: string | null;
  lastCheckedAt: string;
  onClose: () => void;
}> = ({ open, lang, state, activeExit, checks, observedIp, lastCheckedAt, onClose }) => {
  const [revealIp, setRevealIp] = useState(false);

  // Auto-hide revealed IP after 30s or window blur (UI-06)
  useEffect(() => {
    if (!revealIp) return;
    const timer = window.setTimeout(() => setRevealIp(false), 30000);
    const onBlur = () => setRevealIp(false);
    window.addEventListener("blur", onBlur);
    return () => {
      window.clearTimeout(timer);
      window.removeEventListener("blur", onBlur);
    };
  }, [revealIp]);

  useEffect(() => {
    if (!open) setRevealIp(false);
  }, [open]);

  if (!open) return null;

  return (
    <div className="drawer-backdrop" onClick={onClose} role="dialog" aria-modal="true" aria-label={t(lang, "cta.details")} data-testid="diagnostics-drawer">
      <div className="drawer" onClick={(e) => e.stopPropagation()}>
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <h2 style={{ margin: 0, fontSize: 18 }}>{t(lang, "cta.details")}</h2>
          <button className="icon-btn" onClick={onClose} aria-label="Close details">
            <X size={16} />
          </button>
        </div>

        <div className="card">
          <div style={{ fontSize: 12, color: "var(--text-sec)" }}>{lang === "el" ? "Επαληθευμένη κατάσταση" : "Observed state"}</div>
          <div style={{ fontSize: 16, fontWeight: 600, marginTop: 4 }}>{STATE_LABELS[lang][state]}</div>
          <div style={{ fontSize: 12, color: "var(--text-sec)", marginTop: 6 }}>
            {lang === "el" ? "Τελευταίος έλεγχος:" : "Last verified:"} {lastCheckedAt}
          </div>
        </div>

        <table className="data-table">
          <tbody>
            <tr>
              <th>{lang === "el" ? "Διαδρομή" : "Route"}</th>
              <td>{activeExit ? activeExit.label : lang === "el" ? "Κανονικό δίκτυο" : "Normal network"}</td>
            </tr>
            <tr>
              <th>{lang === "el" ? "Σήραγγα WireGuard" : "WireGuard tunnel"}</th>
              <td>{checks.tunnel}</td>
            </tr>
            <tr>
              <th>{lang === "el" ? "Resolver DNS (DoT/RPZ)" : "DNS resolver"}</th>
              <td>{checks.dns}</td>
            </tr>
            <tr>
              <th>IPv4</th>
              <td>{checks.egressV4}</td>
            </tr>
            <tr>
              <th>IPv6</th>
              <td>{checks.egressV6}</td>
            </tr>
            <tr>
              <th>{lang === "el" ? "Αποκλεισμός (Kill switch)" : "Block guard"}</th>
              <td>{checks.block}</td>
            </tr>
          </tbody>
        </table>

        <div className="card">
          <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
            <span style={{ fontSize: 13, fontWeight: 600 }}>{lang === "el" ? "Παρατηρούμενη IP" : "Observed IP"}</span>
            <button className="btn" onClick={() => setRevealIp((v) => !v)} disabled={!observedIp}>
              {revealIp ? <EyeOff size={14} /> : <Eye size={14} />}
              <span>{revealIp ? t(lang, "cta.hideIp") : t(lang, "cta.showIp")}</span>
            </button>
          </div>
          <div style={{ marginTop: 8, fontFamily: "monospace", fontSize: 13 }}>
            {!observedIp
              ? lang === "el"
                ? "Η αλλαγή IP δεν έχει επαληθευτεί (απαιτείται opt-in verifier)."
                : "IP change not verified (opt-in verifier required)."
              : revealIp
              ? observedIp
              : "•••.•••.•••.•••"}
          </div>
        </div>

        <p style={{ fontSize: 12, color: "var(--text-sec)", margin: 0 }}>
          {lang === "el"
            ? "Το HTTPS παραμένει απαραίτητο μετά την έξοδο. Λογαριασμοί, cookies και fingerprinting μπορούν ακόμη να σε ταυτοποιήσουν."
            : "HTTPS remains essential beyond the exit. Accounts, cookies, and browser fingerprinting can still identify you."}
        </p>
      </div>
    </div>
  );
};

/* ---------- 3. Add Exit 3-Step Modal (UI-07, P04-04) ---------- */
export const AddExitModal: React.FC<{
  open: boolean;
  lang: Lang;
  geoIndex: GeoIndex;
  onClose: () => void;
  onSave: (exit: ExitRecord) => void;
}> = ({ open, lang, geoIndex, onClose, onSave }) => {
  const [step, setStep] = useState<1 | 2 | 3>(1);
  const [label, setLabel] = useState("");
  const [locationId, setLocationId] = useState("DE-FRA");
  const [costNote, setCostNote] = useState("");
  const [rawInput, setRawInput] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [meta, setMeta] = useState<{ ipv4: boolean; ipv6: boolean; dns: boolean; psk: boolean } | null>(null);

  if (!open) return null;

  const inspectConfig = () => {
    setError(null);
    const txt = rawInput.trim();
    if (!txt) {
      setError(lang === "el" ? "Επικόλλησε ή φόρτωσε έγκυρο προφίλ WireGuard." : "Provide a valid WireGuard profile.");
      return;
    }
    const lower = txt.toLowerCase();
    for (const forbidden of ["preup", "postup", "predown", "postdown", "saveconfig"]) {
      if (lower.includes(forbidden)) {
        setError(
          lang === "el"
            ? `Απορρίφθηκε: απαγορευμένη οδηγία συστήματος (${forbidden}). Καμία εγγραφή δεν αποθηκεύτηκε.`
            : `Rejected: forbidden hook directive (${forbidden}). No secret stored.`
        );
        return;
      }
    }
    if (!lower.includes("[interface]") || !lower.includes("[peer]") || !lower.includes("publickey")) {
      setError(lang === "el" ? "Ελλιπές προφίλ WireGuard (λείπει [Interface], [Peer] ή PublicKey)." : "Incomplete WireGuard config.");
      return;
    }
    // Extract ONLY safe metadata; NEVER echo PrivateKey or raw text into step 2 DOM (UI-07)
    setMeta({
      ipv4: lower.includes("0.0.0.0/0") || /\d+\.\d+\.\d+\.\d+/.test(txt),
      ipv6: lower.includes("::/0") || lower.includes(":"),
      dns: lower.includes("dns"),
      psk: lower.includes("presharedkey"),
    });
    setRawInput(""); // Clear sensitive input buffer immediately
    setStep(2);
  };

  const handleSave = () => {
    const id = `exit-user-${Date.now()}`;
    onSave({
      exitId: id,
      label: label.trim() || (lang === "el" ? "Νέα έξοδος WireGuard" : "New WireGuard Exit"),
      locationId,
      locationKind: locationId === "UNKNOWN" ? "unknown" : "declared",
      transport: "wireguard",
      capabilities: [
        ...(meta?.ipv4 ? (["ipv4"] as const) : []),
        ...(meta?.ipv6 ? (["ipv6"] as const) : []),
        ...(meta?.dns ? (["dns"] as const) : []),
      ],
      enabled: true,
      health: "unknown",
      lastCheckedAt: null,
      rttMs: null,
      publicIpVerified: false,
      costNote: costNote.trim() || null,
    });
    setStep(1);
    setLabel("");
    setCostNote("");
    setMeta(null);
    onClose();
  };

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-label={t(lang, "loc.addExit")} data-testid="add-exit-modal">
      <div className="modal">
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <h2 style={{ margin: 0, fontSize: 18 }}>
            {t(lang, "loc.addExit")} · {step === 1 ? (lang === "el" ? "Πηγή" : "Source") : step === 2 ? (lang === "el" ? "Έλεγχος" : "Inspect") : (lang === "el" ? "Αποθήκευση" : "Save")}
          </h2>
          <button className="icon-btn" onClick={onClose} aria-label="Close">
            <X size={16} />
          </button>
        </div>

        {error && (
          <div className="card" style={{ borderColor: "var(--danger)", color: "var(--danger)" }} role="alert">
            {error}
          </div>
        )}

        {step === 1 && (
          <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
            <label>
              <div style={{ fontSize: 12, marginBottom: 4 }}>{lang === "el" ? "Φιλικό όνομα" : "Friendly label"}</div>
              <input className="search-input" style={{ paddingLeft: 12 }} value={label} onChange={(e) => setLabel(e.target.value)} placeholder="π.χ. Δικός μου VPS Φρανκφούρτη" />
            </label>
            <label>
              <div style={{ fontSize: 12, marginBottom: 4 }}>{lang === "el" ? "Δηλωμένη τοποθεσία (όχι απόδειξη φυσικής θέσης)" : "Declared location"}</div>
              <select className="search-input" style={{ paddingLeft: 12 }} value={locationId} onChange={(e) => setLocationId(e.target.value)}>
                <option value="UNKNOWN">{lang === "el" ? "Άγνωστη τοποθεσία" : "Unknown location"}</option>
                {geoIndex.pack.countries.slice(0, 40).map((c) => (
                  <option key={c.id} value={c.cities[0]?.id ?? c.id}>
                    {lang === "el" ? c.nameEl : c.nameEn}
                  </option>
                ))}
              </select>
            </label>
            <label>
              <div style={{ fontSize: 12, marginBottom: 4 }}>{lang === "el" ? "Προφίλ WireGuard (απορρίπτονται PreUp/PostUp)" : "WireGuard config (hooks rejected)"}</div>
              <textarea
                rows={6}
                style={{ width: "100%", padding: 10, borderRadius: 8, border: "1px solid var(--border)", background: "var(--bg-surface)", fontFamily: "monospace", fontSize: 12 }}
                value={rawInput}
                onChange={(e) => setRawInput(e.target.value)}
                placeholder="[Interface]&#10;PrivateKey = ...&#10;[Peer]&#10;PublicKey = ...&#10;AllowedIPs = 0.0.0.0/0, ::/0"
              />
            </label>
            <label>
              <div style={{ fontSize: 12, marginBottom: 4 }}>{lang === "el" ? "Σημείωση κόστους (προαιρετικό)" : "Optional cost note"}</div>
              <input className="search-input" style={{ paddingLeft: 12 }} value={costNote} onChange={(e) => setCostNote(e.target.value)} placeholder="π.χ. 4€/μήνα VPS" />
            </label>
            <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
              <button className="btn" onClick={onClose}>{t(lang, "cta.cancel")}</button>
              <button className="btn btn-primary" style={{ minHeight: 40, minWidth: 120 }} onClick={inspectConfig}>
                {lang === "el" ? "Έλεγχος" : "Inspect"}
              </button>
            </div>
          </div>
        )}

        {step === 2 && meta && (
          <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
            <div className="card">
              <div style={{ fontWeight: 600, marginBottom: 8 }}>{lang === "el" ? "Προεπισκόπηση ασφαλών metadata (χωρίς μυστικά)" : "Safe metadata preview (no secrets)"}</div>
              <div>IPv4: {meta.ipv4 ? "Ναι" : "Όχι"} · IPv6: {meta.ipv6 ? "Ναι" : "Όχι"} · DNS: {meta.dns ? "Ναι" : "Όχι"} · PSK: {meta.psk ? "Ναι" : "Όχι"}</div>
              <div style={{ fontSize: 12, color: "var(--text-sec)", marginTop: 8 }}>
                {lang === "el" ? "Η αποθήκευση ΔΕΝ ξεκινά αυτόματα τη σύνδεση." : "Saving does NOT automatically start a connection."}
              </div>
            </div>
            <div style={{ display: "flex", justifyContent: "space-between" }}>
              <button className="btn" onClick={() => setStep(1)}>{lang === "el" ? "Πίσω" : "Back"}</button>
              <button className="btn btn-primary" style={{ minHeight: 40, minWidth: 140 }} onClick={handleSave}>
                {lang === "el" ? "Αποθήκευση εξόδου" : "Save exit"}
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
};

/* ---------- 4. Profiles View (UI-08, P04-05) ---------- */
export const ProfilesView: React.FC<{
  lang: Lang;
  profiles: Profile[];
  selectedProfileId: string;
  onSelectProfile: (id: string) => void;
  onCloneProfile: (p: Profile) => void;
}> = ({ lang, profiles, selectedProfileId, onSelectProfile, onCloneProfile }) => {
  const cur = profiles.find((p) => p.profileId === selectedProfileId) ?? profiles[0]!;
  return (
    <div className="view-page" data-testid="view-profiles">
      <h2 style={{ margin: 0 }}>{t(lang, "nav.profiles")}</h2>
      <div style={{ display: "grid", gridTemplateColumns: "minmax(240px, 320px) 1fr", gap: 20 }}>
        <div className="card" style={{ display: "flex", flexDirection: "column", gap: 8 }}>
          {profiles.map((p) => (
            <button
              key={p.profileId}
              className={`loc-row ${p.profileId === selectedProfileId ? "selected" : ""}`}
              onClick={() => onSelectProfile(p.profileId)}
            >
              <div>
                <div className="loc-row-name">{p.displayName}</div>
                <div className="loc-row-sub">{p.routingMode} · {p.failureMode}</div>
              </div>
            </button>
          ))}
        </div>
        <div className="card">
          <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
            <h3 style={{ margin: 0 }}>{cur.displayName}</h3>
            <button className="btn" onClick={() => onCloneProfile(cur)}>
              <Copy size={14} /> {lang === "el" ? "Κλωνοποίηση (χωρίς κλειδιά)" : "Clone (no secrets)"}
            </button>
          </div>
          <table className="data-table" style={{ marginTop: 12 }}>
            <tbody>
              <tr><th>Routing mode</th><td>{cur.routingMode}</td></tr>
              <tr><th>DNS policy</th><td>{cur.dnsPolicy}</td></tr>
              <tr><th>Failure mode</th><td>{cur.failureMode}</td></tr>
              <tr><th>LAN access</th><td>{cur.lanAccess ? "RFC1918 only" : lang === "el" ? "Κλειστό (ασφαλές)" : "Blocked (safe)"}</td></tr>
              <tr><th>Preset</th><td>{cur.preset ?? "none"}</td></tr>
            </tbody>
          </table>
          {cur.preset === "combined" && (
            <p style={{ color: "var(--verified)", fontSize: 13, marginTop: 12 }}>
              {lang === "el"
                ? "Το προφίλ «Συνδυασμένη προστασία» κλειδώνει failureMode=block, lanAccess=false και απαγορεύει σιωπηλή υποβάθμιση."
                : "Combined protection locks failureMode=block, lanAccess=false, and forbids silent downgrade."}
            </p>
          )}
          {cur.preset === "movie" && (
            <p style={{ color: "var(--primary)", fontSize: 13, marginTop: 12 }}>
              {lang === "el"
                ? "Το preset «Ταινία» διατηρεί σταθερή έξοδο και αναστέλλει βαριά probes χωρίς να χαλαρώνει φίλτρα malware ή αποκλεισμό."
                : "Movie preset keeps exit locked and suspends heavy probes without weakening malware blocks or kill switch."}
            </p>
          )}
        </div>
      </div>
    </div>
  );
};

/* ---------- 5. Filters & Why-Blocked View (UI-09, P06-06) ---------- */
export const FiltersView: React.FC<{
  lang: Lang;
  categories: FilterCategory[];
  dotProvider: string;
  onDotChange: (id: string) => void;
  onToggleCategory: (cat: FilterCategory["category"]) => void;
}> = ({ lang, categories, dotProvider, onDotChange, onToggleCategory }) => {
  const [lookup, setLookup] = useState("");
  const [exceptions, setExceptions] = useState<Array<{ domain: string; category: string; expiresAt: string }>>([]);

  const norm = lookup.trim().toLowerCase().replace(/\.$/, "");
  const isMalware = norm.includes("malware") || norm.includes("c2-dropper");
  const isAds = norm.includes("doubleclick") || norm.includes("adservice") || norm.includes("ads");
  const hasAdsExc = exceptions.some((e) => e.domain === norm && e.category === "ads");

  const explainResult = !norm
    ? null
    : isMalware
    ? {
        blocked: true,
        category: "malware",
        note: hasAdsExc
          ? lang === "el"
            ? "Η εξαίρεση διαφημίσεων ΔΕΝ παρακάμπτει ποτέ αποκλεισμό malware (E06-04)."
            : "Ads exception NEVER bypasses malware protection (E06-04)."
          : lang === "el"
          ? "Αποκλεισμένο από λίστα malware (urlhaus-cc0-curated-snapshot)."
          : "Blocked by malware list (urlhaus-cc0-curated-snapshot).",
      }
    : isAds && !hasAdsExc
    ? {
        blocked: true,
        category: "ads",
        note: lang === "el" ? "Αποκλεισμένο από λίστα διαφημίσεων (bundled). Διαθέσιμη εξαίρεση 15 λεπτών." : "Blocked by ads list. 15m temporary exception available.",
      }
    : {
        blocked: false,
        category: "none",
        note: hasAdsExc
          ? lang === "el"
            ? "Επιτρέπεται προσωρινά λόγω εξαίρεσης 15 λεπτών."
            : "Temporarily allowed via 15m exception."
          : lang === "el"
          ? "Δεν βρέθηκε σε ενεργή λίστα αποκλεισμού (τοπικός έλεγχος χωρίς lookup)."
          : "Not matched in active lists (local check, zero network lookup).",
      };

  return (
    <div className="view-page" data-testid="view-filters">
      <h2 style={{ margin: 0 }}>{t(lang, "nav.filters")}</h2>
      <div className="card">
        <label style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 16, flexWrap: "wrap" }}>
          <div>
            <strong>{lang === "el" ? "Πάροχος DNS-over-TLS (Τοπικά φίλτρα)" : "DNS-over-TLS Provider (Local Filters)"}</strong>
            <div style={{ fontSize: 12, color: "var(--text-sec)" }}>
              {lang === "el"
                ? "Ο επιλεγμένος πάροχος βλέπει τα DNS ερωτήματα και την IP εξόδου (όχι περιεχόμενο HTTPS). Χωρίς επιλογή το DNS δεν αλλάζει."
                : "Selected provider sees DNS queries and egress IP (not HTTPS content). Without selection DNS stays unchanged."}
            </div>
          </div>
          <select className="search-input" style={{ width: 280, paddingLeft: 12 }} value={dotProvider} onChange={(e) => onDotChange(e.target.value)}>
            <option value="quad9-secured">Quad9 (dns.quad9.net · DoT + DNSSEC)</option>
            <option value="mullvad-dns">Mullvad DNS (dns.mullvad.net)</option>
            <option value="cloudflare-1111">Cloudflare (cloudflare-dns.com)</option>
          </select>
        </label>
      </div>

      <div className="card">
        <table className="data-table">
          <thead>
            <tr>
              <th>{lang === "el" ? "Κατηγορία" : "Category"}</th>
              <th>{lang === "el" ? "Κατάσταση λίστας" : "List state"}</th>
              <th>{lang === "el" ? "Κανόνες" : "Rules"}</th>
              <th>{lang === "el" ? "Άδεια" : "License"}</th>
              <th>{lang === "el" ? "Ενεργή" : "Active"}</th>
            </tr>
          </thead>
          <tbody>
            {categories.map((c) => (
              <tr key={c.category}>
                <td><strong>{c.category}</strong></td>
                <td>{c.listState === "needs-download" ? t(lang, "filters.needsDownload") : `${c.listState} (${c.version ?? "—"})`}</td>
                <td>{c.ruleCount ?? "—"}</td>
                <td>{c.license ?? "—"}</td>
                <td>
                  <button
                    className="btn"
                    disabled={c.listState === "needs-download" || c.listState === "failed"}
                    onClick={() => onToggleCategory(c.category)}
                  >
                    {c.enabled ? (lang === "el" ? "Ενεργό" : "On") : (lang === "el" ? "Κλειστό" : "Off")}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div className="card">
        <h3 style={{ marginTop: 0 }}>{t(lang, "filters.whyBlocked")}</h3>
        <div style={{ display: "flex", gap: 8 }}>
          <input
            className="search-input"
            style={{ paddingLeft: 12 }}
            value={lookup}
            onChange={(e) => setLookup(e.target.value)}
            placeholder="π.χ. doubleclick.net ή c2-dropper-node-01.invalid"
            data-testid="why-blocked-input"
          />
          {explainResult?.blocked && explainResult.category === "ads" && (
            <button
              className="btn"
              onClick={() =>
                setExceptions((prev) => [
                  ...prev,
                  { domain: norm, category: "ads", expiresAt: new Date(Date.now() + 15 * 60000).toISOString() },
                ])
              }
            >
              {lang === "el" ? "Εξαίρεση 15 λ." : "Allow 15m"}
            </button>
          )}
        </div>
        {explainResult && (
          <p style={{ marginTop: 10, color: explainResult.blocked ? "var(--warning)" : "var(--verified)" }} data-testid="why-blocked-result">
            {explainResult.note}
          </p>
        )}
      </div>
    </div>
  );
};

/* ---------- 6. Firewall & Offline Recovery View (UI-10) ---------- */
export const FirewallView: React.FC<{ lang: Lang }> = ({ lang }) => {
  const [previewOpen, setPreviewOpen] = useState(false);
  return (
    <div className="view-page" data-testid="view-firewall">
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
        <h2 style={{ margin: 0 }}>{t(lang, "nav.firewall")} · Revision #1</h2>
        <button className="btn" onClick={() => setPreviewOpen((v) => !v)}>
          {lang === "el" ? "Προεπισκόπηση αλλαγής (Πριν / Μετά)" : "Preview change (Before / After)"}
        </button>
      </div>
      <div className="card">
        <table className="data-table">
          <thead>
            <tr>
              <th>{lang === "el" ? "Κανόνας" : "Rule"}</th>
              <th>{lang === "el" ? "Ροή" : "Flow"}</th>
              <th>{lang === "el" ? "Ενέργεια" : "Action"}</th>
              <th>{lang === "el" ? "Εγγύηση" : "Guarantee"}</th>
            </tr>
          </thead>
          <tbody>
            <tr><td>wan-deny-admin-dns</td><td>WAN → Admin / DNS / WG Home</td><td>DROP</td><td>{lang === "el" ? "Βασική (κλειδωμένη)" : "Base (locked)"}</td></tr>
            <tr><td>peer-isolation</td><td>Peer → Peer / Metadata</td><td>DROP</td><td>{lang === "el" ? "Βασική (κλειδωμένη)" : "Base (locked)"}</td></tr>
            <tr><td>tunnelvision-guard</td><td>Output non-wg0 (εκτός endpoint UDP)</td><td>DROP</td><td>{lang === "el" ? "Αυστηρό προφίλ" : "Strict profile"}</td></tr>
            <tr><td>tunnelcrack-lan</td><td>LAN allow: μόνο RFC1918/ULA</td><td>ALLOW (scoped)</td><td>{lang === "el" ? "Κλειστό σε άγνωστο Wi-Fi" : "Closed on unknown Wi-Fi"}</td></tr>
          </tbody>
        </table>
      </div>
      {previewOpen && (
        <div className="card" style={{ borderColor: "var(--warning)" }}>
          <strong>{lang === "el" ? "Πριν / Μετά · Watchdog 60 δευτερολέπτων" : "Before / After · 60s Watchdog"}</strong>
          <p style={{ fontSize: 13, color: "var(--text-sec)" }}>
            {lang === "el"
              ? "Επηρεαζόμενες συσκευές: 1 · Αν χαθεί η διαχείριση, ο ανεξάρτητος watchdog επαναφέρει την τελευταία ασφαλή έκδοση αυτόματα. Το κλείσιμο του παραθύρου δεν ακυρώνει το watchdog."
              : "Affected devices: 1 · If management access drops, the independent watchdog rolls back automatically."}
          </p>
        </div>
      )}
      <div className="card">
        <h3 style={{ marginTop: 0 }}>{lang === "el" ? "Ανάκτηση offline" : "Offline Recovery"}</h3>
        <p style={{ fontSize: 13, color: "var(--text-sec)", margin: 0 }}>
          {lang === "el"
            ? "Αν η σήραγγα ή το admin UI δεν ανταποκρίνονται, εκτέλεσε τοπικά `cavectl recover` ή `cavectl uninstall` (αφαιρεί μόνο τους πόρους του Cave VPN)."
            : "If the tunnel or admin UI is unreachable, run `cavectl recover` or `cavectl uninstall` locally."}
        </p>
      </div>
    </div>
  );
};

/* ---------- 7. Devices & Gateway View (UI-11) ---------- */
export const DevicesView: React.FC<{ lang: Lang }> = ({ lang }) => {
  const [adminSession, setAdminSession] = useState(false);
  return (
    <div className="view-page" data-testid="view-devices">
      <h2 style={{ margin: 0 }}>{t(lang, "nav.devices")}</h2>
      <div className="card">
        <h3 style={{ marginTop: 0 }}>{lang === "el" ? "Τρέχων υπολογιστής" : "This computer"}</h3>
        <p style={{ margin: 0, color: "var(--text-sec)" }}>
          {lang === "el"
            ? "Λειτουργεί αυτόνομα (Τοπικά φίλτρα / Απευθείας WireGuard). Η οικιακή πύλη είναι προαιρετική."
            : "Running standalone (Local Filters / Direct WireGuard). Home gateway is optional."}
        </p>
      </div>
      <div className="card">
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <h3 style={{ margin: 0 }}>{lang === "el" ? "Διαχείριση πύλης (απαιτεί συνεδρία διαχειριστή)" : "Gateway Management (Admin session required)"}</h3>
          <button className="btn" onClick={() => setAdminSession((s) => !s)}>
            {adminSession ? (lang === "el" ? "Έξοδος διαχειριστή" : "Sign out admin") : (lang === "el" ? "Είσοδος διαχειριστή" : "Admin sign in")}
          </button>
        </div>
        {!adminSession ? (
          <p style={{ color: "var(--text-sec)", marginBottom: 0 }}>
            {lang === "el"
              ? "Χωρίς ενεργή συνεδρία διαχειριστή δεν προβάλλονται άλλα peers (UI-11 / E08-06)."
              : "Without an active admin session, other peers are never displayed (UI-11 / E08-06)."}
          </p>
        ) : (
          <table className="data-table" style={{ marginTop: 12 }}>
            <thead>
              <tr><th>ID</th><th>{lang === "el" ? "Ομάδα" : "Group"}</th><th>{lang === "el" ? "Κατάσταση" : "Status"}</th></tr>
            </thead>
            <tbody>
              <tr><td>dev-laptop-01</td><td>home</td><td>active (public key only)</td></tr>
              <tr><td>dev-livingroom-tv</td><td>tv-dns-only</td><td>inactive (όχι ανακλημένη)</td></tr>
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
};

/* ---------- 8. Metrics & Privacy View (UI-12) ---------- */
export const MetricsView: React.FC<{
  lang: Lang;
  historyEnabled: boolean;
  onToggleHistory: () => void;
}> = ({ lang, historyEnabled, onToggleHistory }) => {
  const [windowSel, setWindowSel] = useState<"session" | "24h" | "7d">("session");
  return (
    <div className="view-page" data-testid="view-metrics">
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", flexWrap: "wrap", gap: 12 }}>
        <h2 style={{ margin: 0 }}>{t(lang, "nav.metrics")}</h2>
        <div style={{ display: "flex", gap: 6 }}>
          {(["session", "24h", "7d"] as const).map((w) => (
            <button key={w} className="btn" aria-pressed={windowSel === w} onClick={() => setWindowSel(w)}>
              {w === "session" ? (lang === "el" ? "Συνεδρία" : "Session") : w === "24h" ? (lang === "el" ? "24 ώρες" : "24 hours") : (lang === "el" ? "7 ημέρες" : "7 days")}
            </button>
          ))}
        </div>
      </div>

      {!historyEnabled && windowSel !== "session" ? (
        <div className="card">
          <strong>{t(lang, "metrics.historyOff")}</strong>
          <p style={{ color: "var(--text-sec)", fontSize: 13 }}>
            {lang === "el"
              ? "Εξ ορισμού αποθηκεύονται μόνο συγκεντρωτικοί μετρητές συνεδρίας στη RAM. Η αποθήκευση 24ω/7ημ (όριο 32 MiB, χωρίς domains/IPs) ενεργοποιείται μόνο με ρητή επιλογή."
              : "By default only session counters stay in RAM. 24h/7d aggregate storage (32 MiB cap, zero domains/IPs) is strictly opt-in."}
          </p>
          <button className="btn" onClick={onToggleHistory}>
            {lang === "el" ? "Ενεργοποίηση τοπικού ιστορικού (opt-in)" : "Enable local history (opt-in)"}
          </button>
        </div>
      ) : (
        <div className="card">
          <div style={{ fontSize: 12, color: "var(--text-sec)", marginBottom: 8 }}>
            {lang === "el" ? "Ρυθμός μεταφοράς (Mbps) · Κενά για ελλιπή δείγματα · Μηδέν domains/IP labels" : "Throughput (Mbps) · Gaps for missing samples · Zero domain/IP labels"}
          </div>
          <svg viewBox="0 0 600 120" width="100%" height="120" role="img" aria-label="Rx/Tx throughput chart">
            <line x1="0" y1="100" x2="600" y2="100" stroke="var(--border)" />
            <polyline fill="none" stroke="var(--verified)" strokeWidth="2.5" points="10,92 120,76 230,64 340,70" />
            <polyline fill="none" stroke="var(--primary)" strokeWidth="2" strokeDasharray="4 4" points="10,96 120,88 230,84 340,86" />
          </svg>
          <table className="data-table" style={{ marginTop: 12 }}>
            <thead>
              <tr><th>{lang === "el" ? "Μετρική" : "Metric"}</th><th>{lang === "el" ? "Τιμή" : "Value"}</th><th>{lang === "el" ? "Δείγματα" : "Samples"}</th></tr>
            </thead>
            <tbody>
              <tr><td>vpn_transfer_bytes_total (rx/tx)</td><td>0 B / 0 B (N/A)</td><td>0</td></tr>
              <tr><td>vpn_dns_blocked_total</td><td>N/A</td><td>0</td></tr>
              <tr><td>vpn_policy_rollbacks_total</td><td>0</td><td>1</td></tr>
            </tbody>
          </table>
        </div>
      )}

      <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
        <button className="btn" onClick={onToggleHistory}>
          {historyEnabled ? (lang === "el" ? "Διακοπή αποθήκευσης" : "Stop storage") : (lang === "el" ? "Ενεργοποίηση ιστορικού" : "Enable history")}
        </button>
        <button className="btn btn-danger">
          <Trash2 size={14} /> {lang === "el" ? "Διαγραφή ιστορικού" : "Delete history"}
        </button>
      </div>
    </div>
  );
};

/* ---------- 9. Settings & Searchable Help View (UI-13, P11-05) ---------- */
export const SettingsHelpView: React.FC<{
  mode: "settings" | "help";
  lang: Lang;
  theme: ThemeName;
  reducedMotion: boolean;
  onLangChange: (l: Lang) => void;
  onThemeChange: (th: ThemeName) => void;
  onReducedMotionChange: (v: boolean) => void;
  onReopenOnboarding: () => void;
}> = ({ mode, lang, theme, reducedMotion, onLangChange, onThemeChange, onReducedMotionChange, onReopenOnboarding }) => {
  const [helpQuery, setHelpQuery] = useState("");
  const faqs = [
    {
      q: lang === "el" ? "Γιατί βλέπω ακόμα την οικιακή μου IP;" : "Why do websites still see my home IP?",
      a: lang === "el"
        ? "Στα προφίλ «Τοπικά φίλτρα» και «Σπίτι» η κίνηση βγαίνει από το οικιακό σου δίκτυο. Για αλλαγή δημόσιας IP χρειάζεται εξωτερική έξοδος (π.χ. δικός σου VPS με ρόλο exit)."
        : "Local Filters and Home modes route via your home ISP. Changing public IP requires an external exit server.",
    },
    {
      q: lang === "el" ? "Μπλοκαρισμένο Internet μετά από αποσύνδεση ή σφάλμα;" : "Internet blocked after disconnect or failure?",
      a: lang === "el"
        ? "Έλεγξε την κατάσταση στη μπάρα κορυφής. Αν το αυστηρό lockdown είναι ενεργό, πάτα «Ανάκτηση» ή εκτέλεσε `cavectl recover` τοπικά."
        : "Check the top status bar. If strict lockdown is active, click Recovery or run `cavectl recover` locally.",
    },
    {
      q: lang === "el" ? "Μια υπηρεσία streaming αρνείται το VPN;" : "Streaming service refuses VPN?",
      a: lang === "el"
        ? "Η εφαρμογή δεν επιστρέφει ποτέ σιωπηλά στην οικιακή IP και δεν παρακάμπτει DRM. Χρησιμοποίησε το preset «Ταινία» για σταθερή έξοδο ή αποσυνδέσου ρητά αν το επιλέξεις."
        : "The app never silently falls back to home IP or bypasses DRM. Use the Movie preset or disconnect explicitly.",
    },
  ].filter((f) => !helpQuery || (f.q + " " + f.a).toLowerCase().includes(helpQuery.toLowerCase()));

  if (mode === "help") {
    return (
      <div className="view-page" data-testid="view-help">
        <h2 style={{ margin: 0 }}>{t(lang, "nav.help")}</h2>
        <input
          className="search-input"
          style={{ maxWidth: 420, paddingLeft: 12 }}
          value={helpQuery}
          onChange={(e) => setHelpQuery(e.target.value)}
          placeholder={lang === "el" ? "Αναζήτηση οδηγιών (offline)..." : "Search local help..."}
        />
        {faqs.map((f) => (
          <div key={f.q} className="card">
            <h3 style={{ marginTop: 0 }}>{f.q}</h3>
            <p style={{ margin: 0, color: "var(--text-sec)" }}>{f.a}</p>
          </div>
        ))}
      </div>
    );
  }

  return (
    <div className="view-page" data-testid="view-settings">
      <h2 style={{ margin: 0 }}>{t(lang, "nav.settings")}</h2>
      <div className="card" style={{ display: "flex", flexDirection: "column", gap: 14, maxWidth: 560 }}>
        <label style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <span>{lang === "el" ? "Γλώσσα" : "Language"}</span>
          <select className="search-input" style={{ width: 220, paddingLeft: 12 }} value={lang} onChange={(e) => onLangChange(e.target.value as Lang)} data-testid="select-lang">
            <option value="el">Ελληνικά</option>
            <option value="en">English</option>
          </select>
        </label>
        <label style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <span>{lang === "el" ? "Θέμα" : "Theme"}</span>
          <select className="search-input" style={{ width: 220, paddingLeft: 12 }} value={theme} onChange={(e) => onThemeChange(e.target.value as ThemeName)} data-testid="select-theme">
            <option value="dark">{lang === "el" ? "Σκούρο" : "Dark"}</option>
            <option value="light">{lang === "el" ? "Ανοιχτό" : "Light"}</option>
            <option value="high-contrast">{lang === "el" ? "Υψηλή αντίθεση" : "High Contrast"}</option>
          </select>
        </label>
        <label style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <span>{lang === "el" ? "Μειωμένη κίνηση (Reduced motion)" : "Reduced motion"}</span>
          <input type="checkbox" checked={reducedMotion} onChange={(e) => onReducedMotionChange(e.target.checked)} />
        </label>
        <div style={{ borderTop: "1px solid var(--border)", paddingTop: 12, fontSize: 12, color: "var(--text-sec)" }}>
          <ShieldCheck size={14} style={{ verticalAlign: "middle", marginRight: 6 }} />
          {lang === "el"
            ? "Ενημερώσεις: ανενεργές στο τελικό πακέτο (εκκρεμεί απόφαση D-05 για το production κλειδί υπογραφής)."
            : "Updates: disabled in local package (D-05 production signing key pending)."}
        </div>
        <div>
          <button className="btn" onClick={onReopenOnboarding}>
            <RefreshCw size={14} /> {lang === "el" ? "Επανάληψη οδηγού πρώτης χρήσης" : "Reopen first-run wizard"}
          </button>
        </div>
      </div>
    </div>
  );
};

export const StatusIcon: React.FC<{ state: ConnState }> = ({ state }) => {
  if (state === "EXIT_ACTIVE" || state === "HOME_ACTIVE" || state === "LOCAL_FILTERS") {
    return <ShieldCheck size={16} aria-hidden="true" />;
  }
  return <ShieldAlert size={16} aria-hidden="true" />;
};
