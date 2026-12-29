import { useState, type ReactElement } from "react";
import { FlaskConical } from "lucide-react";
import { Button, Modal } from "@cavevpn/ui";
import { useAgent, useText, useUi } from "../app";
import { texts } from "../lib/text";
import "./demo.css";

const T = texts({
  title: ["Προσομοίωση", "Simulation"],
  text: ["Οι servers είναι φανταστικοί. Η IP σου δεν αλλάζει και τίποτα δεν προστατεύεται.", "The servers are invented. Your IP does not change and nothing is protected."],
  connected: ["Δεν συνδέθηκες πραγματικά. Οι ιστοσελίδες βλέπουν ακόμη τη δική σου IP.", "You are not really connected. Websites still see your own IP."],
  numbers: ["Οι αριθμοί αυτής της σελίδας είναι φανταστικοί. Η δική σου σύνδεση δεν μετρήθηκε.", "The numbers on this page are invented. Your own connection was not measured."],
  how: ["Πώς συνδέομαι αληθινά", "How to connect for real"],
  real: ["Αληθινή σύνδεση", "A real connection"],
  only: ["Αυτό το πρόγραμμα δείχνει μόνο πώς μοιάζει η εφαρμογή. Δεν μπορεί να αλλάξει το δίκτυό σου.", "This program only shows what the app looks like. It cannot change your network."],
  need: ["Για να βλέπουν οι ιστοσελίδες άλλη IP χρειάζεσαι και τα δύο:", "For websites to see another IP you need both of these:"],
  app: ["Την κανονική εφαρμογή μαζί με την υπηρεσία της. Μέχρι σήμερα έχει συνδεθεί μόνο σε Linux, στο εργαστήριο.", "The real app together with its service. So far it has connected only on Linux, in the lab."],
  exit: ["Μια έξοδο εκεί που θέλεις να φαίνεσαι: δικό σου server ή αρχείο WireGuard. Για IP από το Τόκιο, η έξοδος πρέπει να είναι στο Τόκιο.", "An exit where you want to appear: a server of your own or a WireGuard file. For an IP from Tokyo the exit has to be in Tokyo."],
  close: ["Κλείσιμο", "Close"],
});

/** Always there, on every page and in every state. It cannot be closed. */
export function DemoBanner(): ReactElement {
  const t = useText(T);
  const [open, setOpen] = useState(false);
  // The moment when a person believes it: the window looks as it will look with a real exit.
  const connected = useAgent((s) => ["EXIT_ACTIVE", "HOME_ACTIVE", "DEGRADED"].includes(s.snapshot?.state ?? ""));
  // A speed that somebody could take for their own is the worst kind of invented number.
  const metrics = useUi((s) => s.view === "metrics");
  return (
    <section className="demo-banner" aria-label={t("title")} data-testid="demo-banner">
      <FlaskConical size={16} aria-hidden="true" />
      <strong>{t("title")}</strong>
      <span role="status">{t(metrics ? "numbers" : connected ? "connected" : "text")}</span>
      <button type="button" onClick={() => setOpen(true)}>
        {t("how")}
      </button>
      <Modal open={open} title={t("real")} closeLabel={t("close")} onClose={() => setOpen(false)} footer={<Button onClick={() => setOpen(false)}>{t("close")}</Button>}>
        <div className="stack stack--tight">
          <p>{t("only")}</p>
          <p>{t("need")}</p>
          <ol className="demo-needs">
            <li>{t("app")}</li>
            <li>{t("exit")}</li>
          </ol>
        </div>
      </Modal>
    </section>
  );
}
