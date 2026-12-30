import { useRef, type MouseEvent, type ReactElement } from "react";
import { CircleHelp, CircleX, Pencil, Plus, Trash2, X } from "lucide-react";
import { formatCoordinates, placeName, type Country, type Place } from "@cavevpn/atlas";
import type { Exit } from "@cavevpn/contracts";
import { Badge, Button, IconButton } from "@cavevpn/ui";
import { openDialog, previewExit, previewPlace, useAgent, useApp, useLang, useText, useUi } from "../app";
import { atlas, geoIndex } from "../atlas/assets";
import { clock } from "../lib/clock";
import { formatAge, formatDate, formatMs } from "../lib/format";
import { useStore } from "../lib/store";
import { texts } from "../lib/text";
import { HOW_TO_ADD } from "../lib/topics";
import { neverAnswered } from "../state/connection";
import { confirmHint, exitKind, healthText, placeKind, troubleText } from "./exitText";
import { troubleOf } from "./sections";

const T = texts({
  close: ["Κλείσιμο", "Close"],
  none: ["Δεν έχεις έξοδο εδώ. Χρειάζεται δεύτερο δίκτυο εξόδου, για παράδειγμα ένας δικός σου server.", "You have no exit here. You need a second network to exit from, for example a server of your own."],
  add: ["Προσθήκη εξόδου", "Add exit"],
  how: [HOW_TO_ADD, "How do I add an exit"],
  waiting: ["Οι έξοδοί σου δεν φαίνονται ακόμη.", "Your exits are not shown yet."],
  here: ["{n} {n|έξοδος|έξοδοι} στη χώρα", "{n} {n|exit|exits} in this country"],
  more: ["Άλλες {n} στη λίστα", "{n} more in the list"],
  cities: ["Πόλεις", "Cities"],
  edit: ["Επεξεργασία", "Edit"],
  remove: ["Αφαίρεση", "Remove"],
  measured: ["{ms}, {age}", "{ms}, {age}"],
  notMeasured: ["Χωρίς μέτρηση", "Not measured"],
  asked: ["Έλεγχος {age}", "Asked {age}"],
  cost: ["Κόστος: {note}", "Cost: {note}"],
  until: ["Ισχύει έως {date}", "Valid until {date}"],
  both: ["IPv4 και IPv6", "IPv4 and IPv6"],
  ipv4: ["Μόνο IPv4", "IPv4 only"],
  ipv6: ["Μόνο IPv6", "IPv6 only"],
});

/** As many as the card can show without becoming a second list. */
const [EXITS, CITIES] = [6, 6];

/** What was chosen, under the list, so the map stays free. Without room for the list it stands on the map. */
export function PlaceCard(): ReactElement | null {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const title = useRef<HTMLHeadingElement>(null);
  const { placeId, exitId } = useUi((s) => ({ placeId: s.placeId, exitId: s.exitId }));
  const exit = useAgent((s) => (exitId === null ? null : (s.exits.data?.find((e) => e.exitId === exitId) ?? null)));
  const place = geoIndex.place(exit ? exit.locationId : placeId);
  if (!exit && !place) return null;
  const country = place ? geoIndex.countryOf(place.id) : null;
  const now = clock().now();
  const trouble = exit ? troubleOf(exit, now) : null;
  const placeLine = place ? [placeName(place, lang), country && country.id !== place.id ? placeName(country, lang) : null].filter(Boolean).join(", ") : null;
  return (
    <aside className="card-place" aria-label={exit?.label ?? placeLine ?? ""}>
      <header>
        <h2 ref={title} tabIndex={-1} className="card-place__name">{exit?.label ?? (place ? placeName(place, lang) : "")}</h2>
        <IconButton
          label={t("close")}
          icon={<X size={18} aria-hidden="true" />}
          onClick={(event) => {
            app.ui.set({ placeId: null, exitId: null });
            // The keyboard goes back to the row that it came from. A press of the mouse has a detail.
            if (event.detail === 0) requestAnimationFrame(() => (document.querySelector<HTMLElement>('.places [data-row][tabindex="0"]') ?? document.querySelector<HTMLElement>(".map"))?.focus());
          }}
        />
      </header>
      {exit ? (
        <>
          <p className="cv-muted">
            {exitKind(exit, lang)}
            {placeLine ? ` · ${placeLine} (${placeKind(exit.locationKind, lang)})` : ""}
          </p>
          <p className="card-place__facts">
            {trouble ? (
              <Badge tone={trouble === "silent" ? "bad" : "neutral"} icon={<CircleX size={14} aria-hidden="true" />}>
                {troubleText(trouble, lang)}
              </Badge>
            ) : (
              <Badge>{healthText(exit, lang)}</Badge>
            )}
            <Badge>{exit.lastCheckedAt === null ? t("notMeasured") : exit.rttMs === null ? t("asked", { age: formatAge(exit.lastCheckedAt, now, lang) }) : t("measured", { ms: formatMs(exit.rttMs, lang), age: formatAge(exit.lastCheckedAt, now, lang) })}</Badge>
            <Badge>{t(exit.families.length > 1 ? "both" : exit.families[0] === "ipv6" ? "ipv6" : "ipv4")}</Badge>
            {exit.costNote ? <Badge>{t("cost", { note: exit.costNote })}</Badge> : null}
            {exit.validUntil ? <Badge>{t("until", { date: formatDate(exit.validUntil, lang) })}</Badge> : null}
          </p>
          {exit.health === "down" && neverAnswered(exit) ? <p className="card-place__hint">{confirmHint(lang)}</p> : null}
          <div className="card-place__actions">
            <Button icon={<Pencil size={16} aria-hidden="true" />} onClick={() => openDialog(app, { kind: "exit-edit", exitId: exit.exitId })}>
              {t("edit")}
            </Button>
            <Button variant="quiet" icon={<Trash2 size={16} aria-hidden="true" />} onClick={() => openDialog(app, { kind: "exit-remove", exitId: exit.exitId })}>
              {t("remove")}
            </Button>
          </div>
        </>
      ) : place ? (
        <>
          <p className="cv-muted cv-num">{formatCoordinates(place.point, lang)}</p>
          {/* The card shows something else after this, so the keyboard goes on from its title. */}
          <Around place={place} country={country} onPick={(event) => void (event.detail === 0 && requestAnimationFrame(() => title.current?.focus()))} />
        </>
      ) : null}
    </aside>
  );
}

/** The exits of a country and some of its cities, or the ways to get a first exit there. */
function Around({ place, country, onPick }: { place: Place; country: Country | null; onPick: (event: MouseEvent) => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const all = useAgent((s) => s.exits.data);
  useStore(atlas, (s) => s.cities);
  const now = clock().now();
  const rank = (exit: Exit): number => (exit.locationId === place.id ? 0 : 2) + (troubleOf(exit, now) ? 1 : 0);
  const here = (all ?? []).filter((exit) => country && geoIndex.countryOf(exit.locationId)?.id === country.id).sort((a, b) => rank(a) - rank(b) || geoIndex.collator(lang).compare(a.label, b.label));
  // The capital, and then as the table has them, the best known first.
  const cities = place.kind === "country" ? [...geoIndex.citiesOf(place.id)].sort((a, b) => Number(b.capital) - Number(a.capital)).slice(0, CITIES) : [];
  return (
    <>
      {all === null ? (
        <p>{t("waiting")}</p>
      ) : here.length === 0 ? (
        <>
          <p>{t("none")}</p>
          <div className="card-place__actions">
            <Button icon={<Plus size={16} aria-hidden="true" />} onClick={() => openDialog(app, { kind: "exit-add", locationId: place.id })}>
              {t("add")}
            </Button>
            <Button variant="quiet" icon={<CircleHelp size={16} aria-hidden="true" />} onClick={() => app.ui.set({ view: "help", topic: HOW_TO_ADD, places: false })}>
              {t("how")}
            </Button>
          </div>
        </>
      ) : (
        <section>
          <h3 className="card-place__group">{t("here", { n: here.length })}</h3>
          <ul className="card-place__exits">
            {here.slice(0, EXITS).map((exit) => {
              const trouble = troubleOf(exit, now);
              const at = geoIndex.place(exit.locationId);
              return (
                <li key={exit.exitId}>
                  <button
                    type="button"
                    onClick={(event) => {
                      previewExit(app, exit);
                      onPick(event);
                    }}
                  >
                    <span className="place__text">
                      <span className="place__name">{exit.label}</span>
                      {at?.kind === "city" && placeName(at, lang) !== exit.label ? <span className="place__more">{placeName(at, lang)}</span> : null}
                    </span>
                    <span className="place__side cv-num" data-trouble={trouble ?? undefined}>
                      {trouble ? <CircleX size={14} aria-hidden="true" /> : null}
                      {trouble ? troubleText(trouble, lang) : exit.rttMs === null ? t("notMeasured") : formatMs(exit.rttMs, lang)}
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
          {here.length > EXITS ? <p className="card-place__more">{t("more", { n: here.length - EXITS })}</p> : null}
        </section>
      )}
      {cities.length ? (
        <section>
          <h3 className="card-place__group">{t("cities")}</h3>
          <ul className="card-place__cities">
            {cities.map((city) => (
              <li key={city.id}>
                <button
                  type="button"
                  onClick={(event) => {
                    previewPlace(app, city.id);
                    onPick(event);
                  }}
                >
                  {placeName(city, lang)}
                </button>
              </li>
            ))}
          </ul>
        </section>
      ) : null}
    </>
  );
}
