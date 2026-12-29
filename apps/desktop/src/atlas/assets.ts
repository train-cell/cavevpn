import countriesText from "@cavevpn/atlas/pack/countries.txt?raw";
import citiesUrl from "@cavevpn/atlas/pack/cities.txt?url";
import coarseUrl from "@cavevpn/atlas/pack/geo-110m.bin?url";
import fineUrl from "@cavevpn/atlas/pack/geo-50m.bin?url";
import reliefUrl from "@cavevpn/atlas/pack/relief-2k.png?url";
import { createStore } from "../lib/store";
import { CountryPicker, GeoIndex, decodeGeo, parseCities, parseCountries, type GeoPack } from "@cavevpn/atlas";

/** Countries are part of the first download, so the list is there with the window. */
export const geoIndex = new GeoIndex(parseCountries(countriesText));

/** Tells the screen that city names and positions are there. */
export const atlas = createStore({ cities: false });

/** Loads once. A failure is forgotten, so the next request tries again. */
function once<T>(load: () => Promise<T>): () => Promise<T> {
  let running: Promise<T> | null = null;
  return () => {
    running ??= load().catch((cause: unknown) => {
      running = null;
      throw cause;
    });
    return running;
  };
}

async function bytes(url: string): Promise<ArrayBuffer> {
  const answer = await fetch(url);
  if (!answer.ok) throw new Error("atlas file is missing");
  return answer.arrayBuffer();
}

export const loadCities = once(async () => {
  geoIndex.addCities(parseCities(new TextDecoder().decode(await bytes(citiesUrl))));
  atlas.set({ cities: true });
});
export const loadCoarse = once(async (): Promise<GeoPack> => decodeGeo(await bytes(coarseUrl)));
export const loadFine = once(async (): Promise<GeoPack> => decodeGeo(await bytes(fineUrl)));
export const loadPicker = once(async () => new CountryPicker(await loadCoarse()));
export const loadRelief = async (): Promise<ImageBitmap> => createImageBitmap(new Blob([await bytes(reliefUrl)], { type: "image/png" }), { colorSpaceConversion: "none" });
