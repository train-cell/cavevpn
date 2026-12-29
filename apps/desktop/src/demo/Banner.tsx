import type { ReactElement } from "react";
import { FlaskConical } from "lucide-react";
import { useText } from "../app";
import { texts } from "../lib/text";
import "./demo.css";

const T = texts({
  title: ["Προσομοίωση", "Simulation"],
  text: ["Τίποτα εδώ δεν προστατεύει αυτόν τον υπολογιστή. Οι καταστάσεις και οι έξοδοι είναι φανταστικές.", "Nothing here protects this computer. The states and the exits are invented."],
});

/** Always there, on every page and in every state. It cannot be closed. */
export function DemoBanner(): ReactElement {
  const t = useText(T);
  return (
    <section className="demo-banner" aria-label={t("title")} data-testid="demo-banner">
      <FlaskConical size={16} aria-hidden="true" />
      <strong>{t("title")}</strong>
      <span>{t("text")}</span>
    </section>
  );
}
