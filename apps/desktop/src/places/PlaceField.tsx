import { useEffect, useId, useMemo, useState, type KeyboardEvent, type ReactElement } from "react";
import { X } from "lucide-react";
import { placeName, type Place } from "@cavevpn/atlas";
import { Field, IconButton } from "@cavevpn/ui";
import { useLang, useText } from "../app";
import { atlas, geoIndex, loadCities } from "../atlas/assets";
import { useStore } from "../lib/store";
import { texts } from "../lib/text";

const T = texts({
  placeholder: ["Γράψε χώρα ή πόλη", "Type a country or a city"],
  clear: ["Χωρίς τοποθεσία", "No location"],
  none: ["Δεν βρέθηκε τοποθεσία", "No place was found"],
  options: ["Τοποθεσίες", "Places"],
});

/** Picks a country or a city from the local atlas. Nothing is looked up online. */
export function PlaceField({ label, hint, value, onChange }: { label: string; hint?: string; value: string | null; onChange: (id: string | null) => void }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const list = useId();
  const cities = useStore(atlas, (s) => s.cities);
  const [text, setText] = useState<string | null>(null);
  const [active, setActive] = useState(0);
  useEffect(() => void loadCities().catch(() => undefined), []);
  const name = (place: Place): string => {
    const country = geoIndex.countryOf(place.id);
    return place.kind === "city" && country ? `${placeName(place, lang)}, ${placeName(country, lang)}` : placeName(place, lang);
  };
  const chosen = useMemo(() => (void cities, geoIndex.place(value) ?? geoIndex.countryOf(value)), [value, cities]);
  const found = useMemo(() => {
    void cities;
    if (!text?.trim()) return [];
    return geoIndex.search(text, lang, 40).hits.flatMap((hit) => (hit.kind === "exit" ? [] : [hit.place])).slice(0, 8);
  }, [text, lang, cities]);
  const open = text !== null && text.trim() !== "";
  const take = (place: Place): void => {
    onChange(place.id);
    setText(null);
  };
  const onKey = (event: KeyboardEvent): void => {
    if (event.nativeEvent.isComposing || !open) return;
    if (event.key === "ArrowDown") setActive((i) => Math.min(found.length - 1, i + 1));
    else if (event.key === "ArrowUp") setActive((i) => Math.max(0, i - 1));
    else if (event.key === "Enter" && found[active]) take(found[active]);
    else if (event.key === "Escape") {
      event.stopPropagation();
      setText(null);
    } else return;
    event.preventDefault();
  };
  return (
    <Field label={label} hint={hint}>
      {(wiring) => (
        <div className="pick">
          <input
            {...wiring}
            className="cv-input"
            type="text"
            role="combobox"
            aria-expanded={open}
            aria-controls={list}
            aria-autocomplete="list"
            aria-activedescendant={open && found[active] ? `${list}-${active}` : undefined}
            autoComplete="off"
            spellCheck={false}
            placeholder={t("placeholder")}
            value={text ?? (chosen ? name(chosen) : "")}
            onChange={(event) => {
              setText(event.target.value);
              setActive(0);
              if (event.target.value === "") onChange(null);
            }}
            onBlur={() => setText(null)}
            onKeyDown={onKey}
          />
          {value !== null && !open ? <IconButton label={t("clear")} icon={<X size={18} aria-hidden="true" />} onClick={() => onChange(null)} /> : null}
          <ul id={list} role="listbox" aria-label={t("options")} className="pick__list" hidden={!open}>
            {found.map((place, i) => (
              <li
                key={place.id}
                id={`${list}-${i}`}
                role="option"
                aria-selected={i === active}
                onPointerDown={(event) => {
                  event.preventDefault();
                  take(place);
                }}
              >
                {name(place)}
              </li>
            ))}
            {open && found.length === 0 ? (
              <li role="option" aria-selected="false" aria-disabled="true">
                {t("none")}
              </li>
            ) : null}
          </ul>
        </div>
      )}
    </Field>
  );
}
