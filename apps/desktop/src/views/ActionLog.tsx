import { useState, type ReactElement } from "react";
import { ScrollText, Trash2 } from "lucide-react";
import type { ResponseOf } from "@cavevpn/contracts";
import { Badge, Button, EmptyState, Modal, Table, reasonText, useToast, type Tone } from "@cavevpn/ui";
import { useApp, useLang, usePending, useReady, useText } from "../app";
import { formatDateTime } from "../lib/format";
import { texts } from "../lib/text";
import { FailureOf } from "./parts";

type Entry = ResponseOf<"audit.list">["items"][number];

const T = texts({
  show: ["Δες το αρχείο ενεργειών", "Show the action log"],
  title: ["Αρχείο ενεργειών", "Action log"],
  text: ["Ό,τι άλλαξε σε αυτόν τον υπολογιστή τις τελευταίες 7 ημέρες. Δεν έχει ονόματα, διευθύνσεις ή σελίδες, και δεν φεύγει από εδώ.", "What changed on this computer in the last 7 days. It has no names, addresses or pages, and it does not leave this computer."],
  opening: ["Άνοιγμα…", "Opening…"],
  what: ["Τι", "What"],
  how: ["Αποτέλεσμα", "Result"],
  more: ["Παλιότερα", "Older ones"],
  moreText: ["Φόρτωση…", "Loading…"],
  empty: ["Δεν υπάρχει καμία ενέργεια", "There is no action"],
  emptyText: ["Η επόμενη αλλαγή θα φανεί εδώ, αν το αρχείο είναι ανοιχτό.", "The next change will be shown here, if the log is on."],
  clear: ["Διαγραφή αρχείου", "Delete the log"],
  clearing: ["Διαγραφή…", "Deleting…"],
  sure: ["Να διαγραφεί το αρχείο; Φεύγουν και οι ώρες των συνδέσεων που τελείωσαν. Αυτό δεν αναιρείται.", "Delete the log? The times of finished connections go with it. This cannot be undone."],
  yes: ["Ναι, διαγραφή", "Yes, delete it"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
  cleared: ["Το αρχείο ενεργειών διαγράφηκε", "The action log was deleted"],
  connect: ["Σύνδεση", "Connection"],
  switch: ["Αλλαγή εξόδου", "Change of the exit"],
  cancelled: ["Ακυρώθηκε", "Cancelled"],
  "k.cancel": ["Ακύρωση προσπάθειας", "Attempt cancelled"],
  disconnect: ["Αποσύνδεση", "Disconnection"],
  pause: ["Παύση", "Pause"],
  resume: ["Τέλος παύσης", "End of a pause"],
  recovery: ["Επαναφορά του δικτύου", "Network given back"],
  "policy-applied": ["Αλλαγή κανόνων ή προφίλ", "Change of rules or of a profile"],
  "policy-confirmed": ["Επιβεβαίωση αλλαγής", "Change confirmed"],
  "policy-rolled-back": ["Επιστροφή στην προηγούμενη ρύθμιση", "Return to the setting before"],
  "settings-changed": ["Αλλαγή ρυθμίσεων", "Change of settings"],
  "exit-saved": ["Αποθήκευση εξόδου", "Exit saved"],
  "exit-removed": ["Αφαίρεση εξόδου", "Exit removed"],
  "exit-address-confirmed": ["Επιβεβαίωση διεύθυνσης εξόδου", "Address of an exit confirmed"],
  "profile-saved": ["Αποθήκευση προφίλ", "Profile saved"],
  "profile-removed": ["Αφαίρεση προφίλ", "Profile removed"],
  "filters-changed": ["Αλλαγή φίλτρων", "Change of filters"],
  "filter-updated": ["Ενημέρωση λίστας", "Update of a list"],
  "exception-added": ["Νέα εξαίρεση", "New exception"],
  "exception-removed": ["Αφαίρεση εξαίρεσης", "Exception removed"],
  "personal-rule-added": ["Νέος δικός σου κανόνας", "New rule of your own"],
  "personal-rule-removed": ["Αφαίρεση δικού σου κανόνα", "Rule of your own removed"],
  "gateway-joined": ["Προσθήκη οικιακής πύλης", "Home gateway added"],
  "gateway-left": ["Αποχώρηση από οικιακή πύλη", "Home gateway left"],
  "update-installed": ["Εγκατάσταση ενημέρωσης", "Update installed"],
  user: ["Χρήστης", "User"],
  administrator: ["Διαχειριστής", "Administrator"],
  service: ["Η υπηρεσία", "The service"],
  pending: ["Σε εξέλιξη", "In progress"],
  ok: ["Έγινε", "Done"],
  error: ["Απέτυχε", "Failed"],
  "taken-back": ["Πάρθηκε πίσω", "Taken back"],
});

const TONES: Record<Entry["result"], Tone> = { pending: "wait", ok: "neutral", error: "bad", cancelled: "neutral", "taken-back": "wait" };
const PAGE = 100;

/** Reads the log only when somebody asks for it, and forgets it when the dialog closes. */
export function ActionLog(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const toast = useToast();
  const ready = useReady();
  const reading = usePending("audit");
  const clearing = usePending("audit:clear");
  const [log, setLog] = useState<{ items: readonly Entry[]; next: string | null } | null>(null);
  const [sure, setSure] = useState(false);
  const read = async (cursor: string | null): Promise<void> => {
    const result = await app.actions.call("audit", "audit.list", { cursor, limit: PAGE });
    // While a page was on its way the dialog may have been closed. It stays closed.
    if (result.ok) setLog((old) => (cursor === null ? { items: result.value.items, next: result.value.nextCursor } : old && { items: [...old.items, ...result.value.items], next: result.value.nextCursor }));
  };
  const close = (): void => {
    setLog(null);
    setSure(false);
  };
  return (
    <div className="stack stack--tight">
      <div>
        <Button variant="quiet" icon={<ScrollText size={16} aria-hidden="true" />} disabled={!ready} pending={reading && !log ? t("opening") : null} onClick={() => void read(null)}>
          {t("show")}
        </Button>
      </div>
      {log ? null : <FailureOf name="audit" />}
      <Modal
        open={log !== null}
        title={t("title")}
        closeLabel={t("close")}
        onClose={close}
        footer={
          sure ? (
            <>
              <Button onClick={() => setSure(false)}>{t("cancel")}</Button>
              <Button
                variant="danger"
                pending={clearing ? t("clearing") : null}
                onClick={() =>
                  void app.actions.call("audit:clear", "history.clear", { scope: "audit" }).then((r) => {
                    if (!r.ok) return;
                    close();
                    toast(t("cleared"));
                  })
                }
              >
                {t("yes")}
              </Button>
            </>
          ) : (
            <>
              {log?.items.length ? (
                <Button variant="danger" disabled={!ready} icon={<Trash2 size={16} aria-hidden="true" />} onClick={() => setSure(true)}>
                  {t("clear")}
                </Button>
              ) : null}
              <Button onClick={close}>{t("close")}</Button>
            </>
          )
        }
      >
        <div className="stack stack--tight">
          <p aria-live="polite">{t(sure ? "sure" : "text")}</p>
          <FailureOf name="audit:clear" />
          {log?.items.length ? (
            <Table
              caption={t("title")}
              hideCaption
              rows={log.items.map((entry, n) => ({ ...entry, n }))}
              rowKey={(entry) => String(entry.n)}
              columns={[
                {
                  key: "what",
                  title: t("what"),
                  header: true,
                  cell: (e) => (
                    <span className="line__text">
                      <span>{t(e.kind === "cancel" ? "k.cancel" : e.kind)}</span>
                      <span className="cv-muted">
                        {formatDateTime(e.at, lang)} · {t(e.role)}
                      </span>
                    </span>
                  ),
                },
                { key: "how", title: t("how"), cell: (e) => <Badge tone={TONES[e.result]}>{t(e.result)}</Badge> },
              ]}
              note={(e) => (e.reasonCode ? reasonText(e.reasonCode, lang).title : null)}
            />
          ) : (
            <EmptyState title={t("empty")}>{t("emptyText")}</EmptyState>
          )}
          {log?.next ? (
            <div>
              <Button disabled={!ready} pending={reading ? t("moreText") : null} onClick={() => void read(log.next)}>
                {t("more")}
              </Button>
            </div>
          ) : null}
          {log ? <FailureOf name="audit" /> : null}
        </div>
      </Modal>
    </div>
  );
}
