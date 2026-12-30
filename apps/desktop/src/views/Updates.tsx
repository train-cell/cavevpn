import { useState, type ReactElement } from "react";
import type { UpdateStatus } from "@cavevpn/contracts";
import { Badge, Button, ChoiceCards, Modal, reasonText, type Tone } from "@cavevpn/ui";
import atlas from "@cavevpn/atlas/pack/manifest.json";
import { version as app } from "../../package.json";
import { useAgent, useApp, useFailure, useLang, usePending, useReady, useText, useUi } from "../app";
import { formatDateTime } from "../lib/format";
import { texts } from "../lib/text";
import { isConfirmed } from "../state/agent";
import { askForUpdate, asksForTime, install, isReady, updateName, updatedBySystem, withoutUpdates, wouldInterrupt } from "../state/updates";
import { FailureOf, Group } from "./parts";

const T = texts({
  updates: ["Ενημερώσεις", "Updates"],
  updatesText: ["Κάθε πακέτο ελέγχεται με υπογραφή πριν εγκατασταθεί.", "Every package is checked by its signature before it is installed."],
  offTitle: ["Αυτή η έκδοση δεν ενημερώνεται από την εφαρμογή", "This build does not update itself"],
  offText: ["Δεν έχει κλειδί υπογραφής, οπότε δεν θα μπορούσε να ξεχωρίσει ένα γνήσιο πακέτο από ένα ξένο. Δεν γίνεται κανένας έλεγχος και καμία λήψη.", "It has no signing key, so it could not tell a genuine package from any other. Nothing is checked and nothing is downloaded."],
  // The general words for this code speak about a connection.
  cut: ["Η εγκατάσταση διακόπηκε", "The installation was interrupted"],
  cutText: ["Χρησιμοποιείται ξανά η προηγούμενη έκδοση.", "The earlier version is in use again."],
  "ch.app": ["Εφαρμογή", "App"],
  "ch.service": ["Υπηρεσία δικτύου", "Network service"],
  "ch.atlas": ["Χάρτης", "Map"],
  "ch.filters": ["Λίστες που ήρθαν με την εφαρμογή", "Lists that came with the app"],
  version: ["Έκδοση {v}", "Version {v}"],
  bySystem: ["Ενημερώνεται από το σύστημα", "Updated by the system"],
  bySystemText: ["Το εγκατέστησε ο διαχειριστής πακέτων του υπολογιστή σου και αυτός φέρνει τις νέες εκδόσεις.", "The package manager of your computer installed it and brings the new versions."],
  "u.disabled": ["Κλειστός έλεγχος", "Checks are off"],
  "u.idle": ["Χωρίς νέα έκδοση", "No new version"],
  "u.checking": ["Έλεγχος…", "Checking…"],
  "u.available": ["Διαθέσιμη {v}", "{v} is available"],
  "u.verifying": ["Λήψη και έλεγχος υπογραφής…", "Downloading and checking the signature…"],
  "u.ready": ["Έτοιμη για εγκατάσταση {v}", "{v} is ready to install"],
  "u.installing": ["Εγκατάσταση…", "Installing…"],
  "u.rejected": ["Απορρίφθηκε", "Rejected"],
  "u.rolled-back": ["Επέστρεψε η προηγούμενη έκδοση", "The earlier version is back"],
  checkNow: ["Έλεγχος τώρα", "Check now"],
  verify: ["Λήψη και έλεγχος", "Download and check"],
  install: ["Εγκατάσταση", "Install"],
  source: ["Πηγή: {url}", "Source: {url}"],
  checkedAt: ["Τελευταίος έλεγχος {when}", "Last checked {when}"],
  installTitle: ["Εγκατάσταση έκδοσης {v}", "Install version {v}"],
  installText: ["Η υπογραφή ελέγχθηκε και είναι σωστή. Αν κάτι πάει στραβά, επιστρέφει η προηγούμενη έκδοση.", "The signature was checked and is right. If something goes wrong, the earlier version comes back."],
  when: ["Πότε να γίνει;", "When should it happen?"],
  later: ["Εγκατάσταση όταν αποσυνδεθώ", "Install when I disconnect"],
  laterText: ["Τώρα δεν αλλάζει τίποτα. Ξεκινά μόλις κλείσουν το VPN και τα φίλτρα, όσο αυτό το παράθυρο μένει ανοιχτό.", "Nothing changes now. It starts as soon as the VPN and the filters are off, while this window stays open."],
  now: ["Αποσύνδεση και εγκατάσταση τώρα", "Disconnect and install now"],
  nowStrict: ["Το προφίλ σου ζητά αποκλεισμό: το Internet μένει κλειστό μέχρι να ανοίξει ξανά η σύνδεση.", "Your profile asks for a block: the Internet stays off until the connection is open again."],
  nowOpen: ["Η κίνηση βγαίνει χωρίς VPN, με την κανονική σου IP, μέχρι να ανοίξει ξανά η σύνδεση.", "Traffic leaves without the VPN, with your usual IP, until the connection is open again."],
  nowFilters: ["Τα ερωτήματα DNS φεύγουν χωρίς φίλτρα μέχρι να ξεκινήσει η νέα έκδοση.", "DNS queries leave without the filters until the new version has started."],
  waiting: ["Η έκδοση {v} θα εγκατασταθεί μόλις αποσυνδεθείς.", "Version {v} will be installed as soon as you disconnect."],
  forget: ["Όχι, ακύρωσέ το", "Do not install it"],
  keep: ["Εντάξει", "OK"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
});

const ORDER = ["app", "service", "atlas", "filters"] as const;
/** The service cannot see which window and which map a person runs. Both are part of this build. */
const OWN: Partial<Record<UpdateStatus["channel"], string>> = { app, atlas: atlas.version };

export function Updates({ updates, toggle }: { updates: readonly UpdateStatus[]; toggle: ReactElement }): ReactElement {
  const t = useText(T);
  // What is true for every part is said once.
  const off = withoutUpdates(updates) ? "off" : updates.length > 0 && updates.every(updatedBySystem) ? "bySystem" : null;
  return (
    <Group title={t("updates")} text={off ? undefined : t("updatesText")}>
      <div className="lines">
        {off ? (
          <div data-testid="updates-off">
            <p>
              <strong>{t(off === "off" ? "offTitle" : "bySystem")}</strong>
            </p>
            <p className="cv-muted">{t(off === "off" ? "offText" : "bySystemText")}</p>
          </div>
        ) : (
          toggle
        )}
        {ORDER.map((channel) => {
          const update = updates.find((u) => u.channel === channel);
          return update ? <UpdateLine key={channel} update={update} quiet={off !== null} /> : null;
        })}
      </div>
    </Group>
  );
}

const TONES: Partial<Record<UpdateStatus["state"], Tone>> = { rejected: "bad", available: "info", ready: "info", "rolled-back": "wait" };
/** The switch above already says that nobody asked for checks. */
const SAID_ELSEWHERE = new Set(["SIGNING_KEY_MISSING", "CONSENT_REQUIRED", "NOT_MANAGED_HERE"]);

function UpdateLine({ update, quiet }: { update: UpdateStatus; quiet: boolean }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const [installing, setInstalling] = useState(false);
  const waits = useUi((s) => s.later?.channel === update.channel);
  const { state, channel, availableVersion } = update;
  const pending = usePending(updateName(channel));
  const bySystem = updatedBySystem(update);
  const why = update.reasonCode && !SAID_ELSEWHERE.has(update.reasonCode) ? update.reasonCode === "INTERRUPTED" ? { title: t("cut"), next: t("cutText") } : reasonText(update.reasonCode, lang) : null;
  const action = ((): ReactElement | null => {
    if (quiet || bySystem || waits) return null;
    if (isReady(update)) {
      return (
        <Button variant="primary" disabled={!ready} onClick={() => setInstalling(true)}>
          {t("install")}
        </Button>
      );
    }
    if (state === "available") {
      return (
        <Button disabled={!ready} pending={pending ? t("u.verifying") : null} onClick={() => void askForUpdate(app, update, "updates.verify")}>
          {t("verify")}
        </Button>
      );
    }
    if (state === "idle" || state === "rejected" || state === "rolled-back") {
      return (
        <Button disabled={!ready} pending={pending ? t("u.checking") : null} onClick={() => void askForUpdate(app, update, "updates.check")}>
          {t("checkNow")}
        </Button>
      );
    }
    return null;
  })();
  return (
    <div className="stack stack--tight" data-testid={`update-${channel}`}>
      <div className="row row--between">
        <div>
          <p>
            <strong>{t(`ch.${channel}`)}</strong> <span className="cv-muted">{t("version", { v: update.currentVersion === "unknown" ? (OWN[channel] ?? "—") : update.currentVersion })}</span>
          </p>
          {quiet ? null : (
            <div role="status">
              <Badge tone={bySystem ? "neutral" : (TONES[state] ?? "neutral")}>{bySystem ? t("bySystem") : t(`u.${state}`, { v: availableVersion ?? "" })}</Badge>
            </div>
          )}
        </div>
        {action}
      </div>
      {bySystem && !quiet ? <p className="cv-muted">{t("bySystemText")}</p> : null}
      {why ? (
        <p className="cv-muted">
          {why.title}. {why.next}
        </p>
      ) : null}
      {!quiet && (update.sourceUrl || update.lastCheckedAt) ? (
        <p className="cv-field__hint">
          {update.sourceUrl ? t("source", { url: update.sourceUrl }) : ""} {update.lastCheckedAt ? t("checkedAt", { when: formatDateTime(update.lastCheckedAt, lang) }) : ""}
        </p>
      ) : null}
      {waits ? (
        <div className="row row--between">
          <p role="status">{t("waiting", { v: availableVersion ?? "" })}</p>
          <Button onClick={() => app.ui.set({ later: null })}>{t("forget")}</Button>
        </div>
      ) : null}
      {installing ? null : <FailureOf name={updateName(channel)} />}
      {installing && isReady(update) ? <InstallDialog update={update} onClose={() => setInstalling(false)} /> : null}
    </div>
  );
}

function InstallDialog({ update, onClose }: { update: UpdateStatus & { availableVersion: string }; onClose: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const name = updateName(update.channel);
  const pending = usePending(name);
  const failure = useFailure(name);
  const [when, setWhen] = useState<"later" | "now">("later");
  const snapshot = useAgent((s) => (isConfirmed(s) ? s.snapshot : null));
  const strict = useAgent((s) => s.profiles.data?.find((p) => p.profileId === s.snapshot?.activeProfileId)?.failureMode === "strict");
  // The service has the last word: it may know about a connection that this window has not seen yet.
  const asks = asksForTime(failure);
  const choose = asks || wouldInterrupt(update, snapshot);
  const version = update.availableVersion;
  const consequence = snapshot?.state === "LOCAL_FILTERS" ? "nowFilters" : strict ? "nowStrict" : "nowOpen";
  const go = (): void => {
    if (choose && when === "later") {
      app.actions.forget(name);
      app.ui.set({ later: { channel: update.channel, version } });
      onClose();
      return;
    }
    void install(app, update.channel, version, choose).then((r) => r.ok && onClose());
  };
  return (
    <Modal
      open
      title={t("installTitle", { v: version })}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button variant="primary" pending={pending ? t("u.installing") : null} onClick={go}>
            {t(choose && when === "later" ? "keep" : "install")}
          </Button>
        </>
      }
    >
      <div className="stack">
        <p>{t("installText")}</p>
        {choose ? (
          <ChoiceCards
            label={t("when")}
            name="install-when"
            value={when}
            onChange={setWhen}
            choices={[
              { value: "later", label: t("later"), detail: t("laterText") },
              { value: "now", label: t("now"), detail: t(consequence) },
            ]}
          />
        ) : null}
        {asks ? null : <FailureOf name={name} />}
      </div>
    </Modal>
  );
}
