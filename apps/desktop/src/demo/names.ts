/** The invented names in English, for pictures that people without Greek will read. */
const ENGLISH: Readonly<Record<string, string>> = {
  "Φρανκφούρτη 1": "Frankfurt 1",
  Άμστερνταμ: "Amsterdam",
  Στοκχόλμη: "Stockholm",
  "Πύλη σπιτιού": "Home server",
  "5 € / μήνα": "5 € / month",
  "Εξωτερική έξοδος": "External exit",
  "Συνδυασμένη προστασία": "Combined protection",
  Ταινία: "Movie",
  Σπίτι: "Home",
  "Τοπικά φίλτρα": "Local filters",
  Γραφείο: "Office",
  "Εκτυπωτής γραφείου": "Office printer",
  Τηλεόραση: "Television",
  Φορητός: "Laptop",
  Κινητό: "Phone",
  "Παλιό tablet": "Old tablet",
  Οικογένεια: "Family",
  Επισκέπτες: "Guests",
  "Μόνο φίλτρα": "Filters only",
};

/** A copy with every invented name in English. What a person has typed stays as it is. */
export function inEnglish<T>(value: T): T {
  if (typeof value === "string") return (ENGLISH[value] ?? value) as T;
  if (Array.isArray(value)) return value.map(inEnglish) as T;
  if (value !== null && typeof value === "object") return Object.fromEntries(Object.entries(value).map(([key, inner]) => [key, inEnglish(inner)])) as T;
  return value;
}
