import { useEffect, useRef, type ReactElement } from "react";
import { X } from "lucide-react";
import { Button, Alert, errorText, reasonText, useToast } from "@cavevpn/ui";
import { go, useAgent, useApp, useFailure, useLang, usePending, useText, useUi } from "../app";
import { clock, useTicker } from "../lib/clock";
import { formatDuration } from "../lib/format";
import { texts } from "../lib/text";
import { isConfirmed } from "../state/agent";

const T = texts({
  title: ["Δουλεύει το δίκτυό σου;", "Does your network work?"],
  text: ["Η αλλαγή ισχύει προσωρινά. Χωρίς επιβεβαίωση, η υπηρεσία επιστρέφει μόνη της στις προηγούμενες ρυθμίσεις σε {left}.", "The change is on for now. Without a confirmation the service goes back to the earlier settings in {left}."],
  over: ["Η υπηρεσία επιστρέφει στις προηγούμενες ρυθμίσεις.", "The service is going back to the earlier settings."],
  keep: ["Κράτησε την αλλαγή", "Keep the change"],
  back: ["Επιστροφή τώρα", "Go back now"],
  sending: ["Αποστολή…", "Sending…"],
  confirmed: ["Η αλλαγή κρατήθηκε.", "The change was kept."],
  rolledBack: ["Οι προηγούμενες ρυθμίσεις επέστρεψαν.", "The earlier settings are back."],
  undone: ["Η αλλαγή αναιρέθηκε", "The change was undone"],
  undoneText: ["Δεν επιβεβαιώθηκε, οπότε ισχύουν ξανά οι προηγούμενες ρυθμίσεις. Αν τη θέλεις ακόμη, κάνε την ξανά και μετά πάτησε «Κράτησε την αλλαγή».", "It was not confirmed, so the earlier settings are in force again. If you still want it, make it again and then press “Keep the change”."],
  dismiss: ["Κλείσιμο μηνύματος", "Dismiss"],
  recovery: ["Μια αλλαγή δικτύου δεν ολοκληρώθηκε", "A network change did not finish"],
  recoveryText: ["Δες τι άλλαξε και επανάφερέ το με ασφάλεια.", "See what changed and restore it safely."],
  open: ["Άνοιγμα ανάκτησης", "Open recovery"],
  goesAway: ["Αυτή η ένδειξη φεύγει με την επόμενη αλλαγή που θα αποθηκευτεί.", "This notice goes away with the next change that is saved."],
});

/**
 * The agent counts the time and goes back on its own, also when this window is
 * closed. The number here only follows what the agent sent.
 */
export function PendingChange(): ReactElement | null {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const toast = useToast();
  const { pending, since, settled } = useAgent((s) => ({ pending: isConfirmed(s) ? s.snapshot.pendingConfirmation : null, since: s.snapshotMono, settled: s.settled }));
  const confirming = usePending("policy-confirm");
  const leaving = usePending("policy-rollback");
  const failure = useFailure("policy-confirm");
  const failureBack = useFailure("policy-rollback");
  useTicker(pending !== null);
  /** The change that the person took back here. */
  const taken = useRef<string | null>(null);
  const forget = (): void => app.agent.store.set({ settled: null });
  useEffect(() => {
    // One that was undone without the person stays on the page until it is read.
    if (!settled || (settled.outcome === "rolled-back" && settled.changeId !== taken.current)) return;
    toast(t(settled.outcome === "confirmed" ? "confirmed" : "rolledBack"));
    forget();
    // Only a new outcome speaks, not a new language.
  }, [settled]);
  if (!pending) {
    if (settled?.outcome !== "rolled-back" || settled.changeId === taken.current) return null;
    return (
      <Alert
        className="notice"
        tone="wait"
        live="alert"
        title={t("undone")}
        actions={
          <Button
            variant="quiet"
            icon={<X size={16} aria-hidden="true" />}
            onClick={() => {
              forget();
              // The button goes away, and the keyboard goes on at the page behind it.
              document.getElementById("main")?.focus({ preventScroll: true });
            }}
          >
            {t("dismiss")}
          </Button>
        }
      >
        {t("undoneText")}
      </Alert>
    );
  }
  const left = pending.remainingSeconds * 1000 - (clock().mono() - since);
  const error = failure ?? failureBack;
  return (
    <Alert
      className="notice"
      tone="wait"
      live="alert"
      title={t("title")}
      actions={
        <>
          <Button variant="primary" disabled={left <= 0 || leaving} pending={confirming ? t("sending") : null} onClick={() => void app.actions.call("policy-confirm", "policy.confirm", { changeId: pending.changeId })}>
            {t("keep")}
          </Button>
          <Button
            disabled={confirming}
            pending={leaving ? t("sending") : null}
            onClick={() => {
              taken.current = pending.changeId;
              void app.actions.call("policy-rollback", "policy.rollback", { changeId: pending.changeId });
            }}
          >
            {t("back")}
          </Button>
        </>
      }
    >
      <span className="cv-num" aria-live="off">
        {left > 0 ? t("text", { left: formatDuration(left) }) : t("over")}
      </span>
      {error ? <strong>{errorText(error, lang).title}</strong> : null}
    </Alert>
  );
}

export function RecoveryNeeded(): ReactElement | null {
  const app = useApp();
  const t = useText(T);
  const needed = useAgent((s) => s.recovery.data?.needed === true);
  const view = useUi((s) => s.view);
  if (!needed || view === "recovery") return null;
  return (
    <Alert className="notice" tone="wait" title={t("recovery")} actions={<Button onClick={() => go(app, "recovery")}>{t("open")}</Button>}>
      {t("recoveryText")}
    </Alert>
  );
}

/** Nothing can be saved. It is said before somebody fills in a page and learns it at the end. */
export function NothingIsSaved({ className }: { className?: string }): ReactElement | null {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const storage = useAgent((s) => (s.link === "ready" ? s.service.data?.service.storage : undefined) ?? "ok");
  const view = useUi((s) => s.view);
  if (storage === "ok") return null;
  const { title, next } = reasonText(storage === "full" ? "STORAGE_FULL" : "STORAGE_READ_ONLY", lang);
  // A database that is damaged can only be read as well, and recovery is the way out of that.
  const open = storage === "read-only" && view !== "recovery" && view !== "welcome";
  return (
    <Alert className={className} tone="wait" title={title} actions={open ? <Button onClick={() => go(app, "recovery")}>{t("open")}</Button> : undefined}>
      {next} {t("goesAway")}
    </Alert>
  );
}
