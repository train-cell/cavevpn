// Unified Accessible LocationExplorer (UI-04, P03-05):
// Accent-insensitive Greek/English search, Ctrl/Cmd+K focus, Enter previews
// ONLY (never triggers network change!), sticky headers, favorites, expand/
// collapse country cities, and truthful empty states.
import React, { useEffect, useMemo, useRef, useState } from "react";
import { Search, X, Star, Plus, ChevronDown, ChevronRight, Home, Sparkles } from "lucide-react";
import { type ExitRecord, type GeoIndex, recommendExit } from "@cavevpn/atlas";
import { type Lang, t } from "@cavevpn/ui";

export interface LocationExplorerProps {
  geoIndex: GeoIndex;
  exits: ExitRecord[];
  favorites: string[];
  selectedLocationId: string | null;
  activeExitId: string | null;
  lang: Lang;
  mobileOpen: boolean;
  onCloseMobile: () => void;
  onSelectLocation: (locationId: string, exitId?: string | null) => void;
  onToggleFavorite: (locationId: string) => void;
  onOpenAddExit: () => void;
}

export const LocationExplorer: React.FC<LocationExplorerProps> = ({
  geoIndex,
  exits,
  favorites,
  selectedLocationId,
  activeExitId,
  lang,
  mobileOpen,
  onCloseMobile,
  onSelectLocation,
  onToggleFavorite,
  onOpenAddExit,
}) => {
  const [query, setQuery] = useState("");
  const [tab, setTab] = useState<"all" | "available" | "favorites">("all");
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const searchRef = useRef<HTMLInputElement | null>(null);

  // Ctrl/Cmd+K focuses search input (UI-04)
  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === "k") {
        ev.preventDefault();
        searchRef.current?.focus();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const rec = useMemo(() => recommendExit(exits, { activeExitId }), [exits, activeExitId]);
  const homeExits = useMemo(() => exits.filter((e) => e.isHomeGateway), [exits]);

  const hits = useMemo(() => {
    const list = geoIndex.search(query, exits, tab === "available", lang);
    if (tab === "favorites") {
      return list.filter((h) => favorites.includes(h.id) || favorites.includes(h.countryId));
    }
    return list;
  }, [geoIndex, query, exits, tab, lang, favorites]);

  const availableHits = useMemo(() => hits.filter((h) => h.exits.length > 0), [hits]);
  const unavailableHits = useMemo(() => hits.filter((h) => h.exits.length === 0), [hits]);

  const renderRow = (
    id: string,
    title: string,
    subtitle: string,
    rttMs: number | null,
    isActive: boolean,
    isAvail: boolean,
    exitId?: string | null,
    hasCities?: boolean
  ) => {
    const isSel = selectedLocationId === id;
    const isFav = favorites.includes(id);
    return (
      <div
        key={id}
        className={`loc-row ${isSel ? "selected" : ""} ${isActive ? "active" : ""}`}
        role="option"
        aria-selected={isSel}
        tabIndex={0}
        onClick={() => {
          onSelectLocation(id, exitId);
          onCloseMobile();
        }}
        onKeyDown={(ev) => {
          if (ev.key === "Enter" || ev.key === " ") {
            ev.preventDefault();
            onSelectLocation(id, exitId); // Preview ONLY, never triggers network change!
            onCloseMobile();
          }
        }}
      >
        {hasCities && (
          <button
            className="icon-btn"
            style={{ width: 26, height: 26, border: "none", background: "transparent" }}
            aria-label={expanded[id] ? "Collapse cities" : "Expand cities"}
            onClick={(ev) => {
              ev.stopPropagation();
              setExpanded((prev) => ({ ...prev, [id]: !prev[id] }));
            }}
          >
            {expanded[id] ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
          </button>
        )}
        <div className="loc-row-main">
          <div className="loc-row-name" title={title}>
            {title}
          </div>
          <div className="loc-row-sub">
            {isActive ? (lang === "el" ? "Ενεργή · " : "Active · ") : ""}
            {subtitle}
          </div>
        </div>
        <div className="loc-row-right">
          <span className="rtt-badge">
            {isAvail ? (rttMs !== null ? `${rttMs} ms` : t(lang, "loc.unknownRtt")) : "—"}
          </span>
          <button
            className="icon-btn"
            style={{ width: 28, height: 28, border: "none", background: "transparent" }}
            aria-label={isFav ? "Remove favorite" : "Add favorite"}
            aria-pressed={isFav}
            onClick={(ev) => {
              ev.stopPropagation();
              onToggleFavorite(id);
            }}
          >
            <Star size={14} fill={isFav ? "currentColor" : "none"} />
          </button>
        </div>
      </div>
    );
  };

  return (
    <aside
      className={`loc-column ${mobileOpen ? "open" : ""}`}
      aria-label={t(lang, "loc.title")}
      data-testid="location-explorer"
    >
      <div className="loc-header">
        <h2 className="loc-title">{t(lang, "loc.title")}</h2>
        <button className="btn" onClick={onOpenAddExit} data-testid="btn-add-exit">
          <Plus size={15} />
          <span>{t(lang, "loc.addExit")}</span>
        </button>
      </div>

      <div className="loc-controls">
        <div className="search-box">
          <Search size={16} className="search-icon" aria-hidden="true" />
          <input
            ref={searchRef}
            type="search"
            className="search-input"
            value={query}
            onChange={(ev) => setQuery(ev.target.value)}
            onKeyDown={(ev) => {
              if (ev.key === "Enter" && hits[0]) {
                ev.preventDefault();
                onSelectLocation(hits[0].id, hits[0].exits[0]?.exitId ?? null);
              } else if (ev.key === "Escape") {
                setQuery("");
              }
            }}
            placeholder={t(lang, "loc.searchPlaceholder")}
            aria-label={t(lang, "loc.searchPlaceholder")}
            data-testid="location-search"
          />
          {query && (
            <button className="search-clear" aria-label="Clear search" onClick={() => setQuery("")}>
              <X size={14} />
            </button>
          )}
        </div>

        <div className="filter-tabs" role="group" aria-label="Filter locations">
          <button className="tab-btn" aria-pressed={tab === "all"} onClick={() => setTab("all")}>
            {t(lang, "loc.all")} ({geoIndex.pack.countries.length})
          </button>
          <button className="tab-btn" aria-pressed={tab === "available"} onClick={() => setTab("available")}>
            {t(lang, "loc.available")} ({exits.filter((e) => e.enabled).length})
          </button>
          <button className="tab-btn" aria-pressed={tab === "favorites"} onClick={() => setTab("favorites")} aria-label={t(lang, "loc.favorites")}>
            <Star size={14} /> ({favorites.length})
          </button>
        </div>
      </div>

      <div className="loc-scroll" role="listbox" aria-label={t(lang, "loc.title")}>
        {!query && tab !== "favorites" && (
          <>
            {rec.exit && (
              <>
                <div className="loc-group-hdr">
                  <Sparkles size={12} style={{ verticalAlign: "middle", marginRight: 4 }} />
                  {t(lang, "loc.recommended")}
                </div>
                {renderRow(
                  rec.exit.locationId,
                  rec.exit.label,
                  lang === "el" ? "Καλύπτει την πολιτική" : "Policy compliant",
                  rec.exit.rttMs,
                  rec.exit.exitId === activeExitId,
                  true,
                  rec.exit.exitId
                )}
              </>
            )}

            <div className="loc-group-hdr">
              <Home size={12} style={{ verticalAlign: "middle", marginRight: 4 }} />
              {t(lang, "loc.home")}
            </div>
            {homeExits.length > 0 ? (
              homeExits.map((h) =>
                renderRow(
                  h.locationId,
                  h.label,
                  lang === "el" ? "Οικιακή πύλη · Οικιακή IP ορατή" : "Home gateway · Home IP visible",
                  h.rttMs,
                  h.exitId === activeExitId,
                  true,
                  h.exitId
                )
              )
            ) : (
              <div style={{ padding: "8px 10px", fontSize: 12, color: "var(--text-sec)" }}>
                {lang === "el"
                  ? "Τοπικά φίλτρα διαθέσιμα χωρίς πύλη."
                  : "Local DNS filters available without a gateway."}
              </div>
            )}
          </>
        )}

        {availableHits.length > 0 && (
          <>
            <div className="loc-group-hdr">{t(lang, "loc.availableCountries")}</div>
            {availableHits.map((hit) => {
              const bestExit = hit.exits[0]!;
              const country = geoIndex.countriesById.get(hit.countryId);
              const title = lang === "el" ? hit.nameEl : hit.nameEn;
              const sub = `${bestExit.label} · ${hit.exits.length} ${lang === "el" ? "έξοδοι" : "exits"}`;
              return (
                <React.Fragment key={hit.id}>
                  {renderRow(
                    hit.id,
                    title,
                    sub,
                    bestExit.rttMs,
                    hit.exits.some((e) => e.exitId === activeExitId),
                    true,
                    bestExit.exitId,
                    hit.kind === "country" && (country?.cities.length ?? 0) > 0
                  )}
                  {expanded[hit.id] &&
                    country?.cities.map((city) => {
                      const cityExit = exits.find((e) => e.locationId === city.id);
                      return (
                        <div key={city.id} style={{ paddingLeft: 20 }}>
                          {renderRow(
                            city.id,
                            lang === "el" ? city.el : city.en,
                            cityExit ? cityExit.label : t(lang, "loc.noExitHere"),
                            cityExit?.rttMs ?? null,
                            cityExit?.exitId === activeExitId,
                            Boolean(cityExit),
                            cityExit?.exitId ?? null
                          )}
                        </div>
                      );
                    })}
                </React.Fragment>
              );
            })}
          </>
        )}

        {tab === "available" && availableHits.length === 0 && (
          <div className="card" style={{ margin: "12px 4px", textAlign: "center" }}>
            <p style={{ margin: "0 0 12px" }}>{t(lang, "loc.emptyAvailable")}</p>
            <div style={{ display: "flex", gap: 8, justifyContent: "center", flexWrap: "wrap" }}>
              <button
                className="btn"
                onClick={() => {
                  setQuery("");
                  setTab("all");
                }}
              >
                {t(lang, "loc.clearFilters")}
              </button>
              <button className="btn" onClick={onOpenAddExit}>
                {t(lang, "loc.addExit")}
              </button>
            </div>
          </div>
        )}

        {tab !== "available" && unavailableHits.length > 0 && (
          <>
            <div className="loc-group-hdr">{t(lang, "loc.unavailableCountries")} ({unavailableHits.length})</div>
            {unavailableHits.slice(0, 60).map((hit) =>
              renderRow(
                hit.id,
                lang === "el" ? hit.nameEl : hit.nameEn,
                t(lang, "loc.noExitHere"),
                null,
                false,
                false,
                null
              )
            )}
          </>
        )}
      </div>
    </aside>
  );
};
