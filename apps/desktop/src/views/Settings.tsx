import { useState, type ReactElement } from "react";
import { LifeBuoy } from "lucide-react";
import type { Preferences, UpdateStatus } from "@cavevpn/contracts";
import { Badge, Button, Modal, Segmented, Switch, TextField, reasonText, type Tone } from "@cavevpn/ui";
import { go, useAgent, useApp, useLang, usePending, useReady, useText, useUi } from "../app";
import { formatDateTime } from "../lib/format";
import { texts } from "../lib/text";
import { PlaceField } from "../places/PlaceField";
import { ACTIVE_STATES } from "../state/connection";
import { isConfirmed } from "../state/agent";
import { FailureOf, Group, Loaded } from "./parts";

const T = texts({
  look: ["Εμφάνιση", "Appearance"],
  language: ["Γλώσσα", "Language"],
  el: ["Ελληνικά", "Ελληνικά"],
  en: ["English", "English"],
  system: ["Του συστήματος", "System"],
  theme: ["Θέμα", "Theme"],
  dark: ["Σκούρο", "Dark"],
  light: ["Ανοιχτό", "Light"],
  "high-contrast": ["Υψηλή αντίθεση", "High contrast"],
  motion: ["Κίνηση", "Motion"],
  "motion.off": ["Κανονική", "Normal"],
  "motion.on": ["Λιγότερη", "Reduced"],
  localOnly: ["Χωρίς την υπηρεσία, η επιλογή ισχύει μόνο σε αυτό το παράθυρο.", "Without the service, the choice applies to this window only."],
  region: ["Η περιοχή μου", "My region"],
  regionText: ["Χρησιμοποιείται μόνο για το σημείο και τη διαδρομή στον χάρτη. Μένει στον υπολογιστή και δεν μαντεύεται ποτέ από τη γλώσσα ή την IP.", "Used only for the mark and the route on the map. It stays on this computer and is never guessed from the language or the IP."],
  start: ["Εκκίνηση και παράθυρο", "Start and window"],
  login: ["Άνοιγμα όταν μπαίνω στον υπολογιστή", "Open when I log in"],
  loginHint: ["Ανοίγει μόνο η εφαρμογή. Για αυτόματη σύνδεση δες τα Προφίλ.", "It opens the app only. For automatic connection see Profiles."],
  tray: ["Το κλείσιμο του παραθύρου κρατά την εφαρμογή στη γραμμή συστήματος", "Closing the window keeps the app in the tray"],
  trayHint: ["Το κλείσιμο του παραθύρου δεν αποσυνδέει. Για αποσύνδεση πάτησε Αποσύνδεση. Αν ο υπολογιστής δεν έχει γραμμή συστήματος, το παράθυρο απλώς ελαχιστοποιείται.", "Closing the window does not disconnect. To disconnect, press Disconnect. If this computer has no tray, the window is minimised instead."],
  notify: ["Ειδοποιήσεις", "Notifications"],
  notifyHint: ["Μία ειδοποίηση για κάθε πρόβλημα προστασίας, χωρίς διευθύνσεις, τοποθεσίες ή domains.", "One notification for each protection problem, without addresses, locations or domains."],
  privacy: ["Ιδιωτικότητα", "Privacy"],
  history: ["Τοπικό ιστορικό μετρήσεων", "Local history of measurements"],
  historyHint: ["Μόνο αριθμοί, μόνο σε αυτόν τον υπολογιστή, έως 7 ημέρες. Αν το κλείσεις, όσα αποθηκεύτηκαν μένουν μέχρι να λήξουν. Η διαγραφή είναι στις Μετρήσεις.", "Numbers only, on this computer only, for up to 7 days. If you turn it off, what was stored stays until it expires. Deleting is in Metrics."],
  audit: ["Αρχείο ενεργειών", "Action log"],
  auditHint: ["Ώρα, είδος και αποτέλεσμα κάθε αλλαγής, έως 7 ημέρες. Χωρίς domains και χωρίς κλειδιά.", "Time, kind and result of each change, for up to 7 days. No domains and no keys."],
  verifier: ["Υπηρεσία ελέγχου δημόσιας IP", "Public IP check service"],
  verifierHint: ["Διεύθυνση https που απαντά με την IP σου, κατά προτίμηση δική σου. Καλείται μόνο όταν γίνεται έλεγχος. Κενό σημαίνει χωρίς εξωτερικό έλεγχο.", "An https address that answers with your IP, preferably your own. It is called only when a check runs. Empty means no outside check."],
  badUrl: ["Γράψε μια πλήρη διεύθυνση που αρχίζει με https://.", "Write a full address that starts with https://."],
  save: ["Αποθήκευση", "Save"],
  saving: ["Αποθήκευση…", "Saving…"],
  updates: ["Ενημερώσεις", "Updates"],
  updatesText: ["Κάθε πακέτο ελέγχεται με υπογραφή πριν εγκατασταθεί.", "Every package is checked by its signature before it is installed."],
  check: ["Έλεγχος για νέες εκδόσεις", "Check for new versions"],
  checkHint: ["Ρωτά μόνο τη δημόσια πηγή του έργου. Κλειστό σημαίνει καμία κλήση.", "Asks only the public source of the project. Off means no call at all."],
  "ch.app": ["Εφαρμογή", "App"],
  "ch.service": ["Υπηρεσία δικτύου", "Network service"],
  "ch.atlas": ["Χάρτης", "Map"],
  "ch.filters": ["Λίστες φίλτρων", "Filter lists"],
  version: ["Έκδοση {v}", "Version {v}"],
  "u.disabled": ["Κλειστός έλεγχος", "Checks are off"],
  "u.idle": ["Χωρίς νέα έκδοση", "No new version"],
  "u.checking": ["Έλεγχος…", "Checking…"],
  "u.available": ["Διαθέσιμη {v}", "{v} is available"],
  "u.verifying": ["Έλεγχος υπογραφής…", "Checking the signature…"],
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
  installDrops: ["Για την εγκατάσταση θα κλείσει η ενεργή σύνδεση. Όσο ισχύει αυστηρό προφίλ, το Internet μένει κλειστό μέχρι να τελειώσει.", "The active connection will close for the installation. With a strict profile the Internet stays off until it is done."],
  recovery: ["Ανάκτηση", "Recovery"],
  recoveryText: ["Αν το δίκτυο δεν λειτουργεί, δες ποιες ρυθμίσεις ανήκουν στο Cave VPN και επανάφερέ τες.", "If the network does not work, see which settings belong to Cave VPN and restore them."],
  open: ["Άνοιγμα ανάκτησης", "Open recovery"],
  welcome: ["Οδηγός πρώτης χρήσης", "First-run guide"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
});

type Patch = Partial<Preferences>;

export default function Settings(): ReactElement {
  const app = useApp();
  const t = useText(T);
  return (
    <>
      <Look />
      <Loaded name="service">
        {(service) => (
          <>
            <General preferences={service.preferences} />
            <Updates updates={service.updates} enabled={service.preferences.updateChecks} />
          </>
        )}
      </Loaded>
      <Group title={t("recovery")} text={t("recoveryText")}>
        <div className="row">
          <Button icon={<LifeBuoy size={16} aria-hidden="true" />} onClick={() => go(app, "recovery")}>
            {t("open")}
          </Button>
          <Button variant="quiet" onClick={() => go(app, "welcome")}>
            {t("welcome")}
          </Button>
        </div>
      </Group>
    </>
  );
}

function usePatch(): (name: string, patch: Patch) => void {
  const app = useApp();
  return (name, patch) =>
    void app.actions.call(`prefs:${name}`, "preferences.patch", patch).then((result) => {
      if (result.ok) app.agent.patch("service", (s) => ({ ...s, preferences: result.value }));
    });
}

/** Works without the service too, so that a person can always read the screen. */
export function Look(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const saved = useAgent((s) => s.service.data?.preferences ?? null);
  const own = useUi((s) => s.look);
  const patch = usePatch();
  const look = saved ?? own;
  const set = (change: Partial<Pick<Preferences, "language" | "theme" | "reducedMotion">>): void => {
    app.ui.set((s) => ({ look: { ...s.look, ...change } }));
    // The screen follows at once. The service keeps the choice.
    if (saved) app.agent.patch("service", (s) => ({ ...s, preferences: { ...s.preferences, ...change } }));
    if (ready) patch("look", change);
  };
  return (
    <Group title={t("look")}>
      <div className="lines">
        <div className="row row--between">
          <span aria-hidden="true">{t("language")}</span>
          <Segmented label={t("language")} name="language" value={look.language} onChange={(language) => set({ language })} choices={(["system", "el", "en"] as const).map((value) => ({ value, label: t(value) }))} />
        </div>
        <div className="row row--between">
          <span aria-hidden="true">{t("theme")}</span>
          <Segmented label={t("theme")} name="theme" value={look.theme} onChange={(theme) => set({ theme })} choices={(["system", "dark", "light", "high-contrast"] as const).map((value) => ({ value, label: t(value) }))} />
        </div>
        <div className="row row--between">
          <span aria-hidden="true">{t("motion")}</span>
          <Segmented label={t("motion")} name="motion" value={look.reducedMotion} onChange={(reducedMotion) => set({ reducedMotion })} choices={[{ value: "system", label: t("system") }, { value: "off", label: t("motion.off") }, { value: "on", label: t("motion.on") }]} />
        </div>
      </div>
      {ready ? null : <p className="cv-muted">{t("localOnly")}</p>}
      <FailureOf name="prefs:look" />
    </Group>
  );
}

function Toggle({ name, label, hint, value }: { name: "launchAtLogin" | "closeToTray" | "notifications" | "historyEnabled" | "auditLog" | "updateChecks"; label: string; hint: string; value: boolean }): ReactElement {
  const ready = useReady();
  const patch = usePatch();
  const pending = usePending(`prefs:${name}`);
  return (
    <div>
      <Switch label={label} hint={hint} checked={value} disabled={!ready} pending={pending} onChange={(on) => patch(name, { [name]: on })} />
      <FailureOf name={`prefs:${name}`} />
    </div>
  );
}

function General({ preferences }: { preferences: Preferences }): ReactElement {
  const t = useText(T);
  const patch = usePatch();
  return (
    <>
      <Group title={t("region")}>
        <div className="box">
          <PlaceField label={t("region")} hint={t("regionText")} value={preferences.homeLocationId} onChange={(homeLocationId) => patch("region", { homeLocationId })} />
          <FailureOf name="prefs:region" />
        </div>
      </Group>
      <Group title={t("start")}>
        <div className="lines">
          <Toggle name="launchAtLogin" label={t("login")} hint={t("loginHint")} value={preferences.launchAtLogin} />
          <Toggle name="closeToTray" label={t("tray")} hint={t("trayHint")} value={preferences.closeToTray} />
          <Toggle name="notifications" label={t("notify")} hint={t("notifyHint")} value={preferences.notifications} />
        </div>
      </Group>
      <Group title={t("privacy")}>
        <div className="lines">
          <Toggle name="historyEnabled" label={t("history")} hint={t("historyHint")} value={preferences.historyEnabled} />
          <Toggle name="auditLog" label={t("audit")} hint={t("auditHint")} value={preferences.auditLog} />
          <Verifier key={preferences.exitIpVerifierUrl ?? ""} saved={preferences.exitIpVerifierUrl} />
        </div>
      </Group>
    </>
  );
}

function Verifier({ saved }: { saved: string | null }): ReactElement {
  const t = useText(T);
  const ready = useReady();
  const patch = usePatch();
  const pending = usePending("prefs:verifier");
  const [text, setText] = useState(saved ?? "");
  const [bad, setBad] = useState(false);
  const changed = text.trim() !== (saved ?? "");
  return (
    <form
      className="stack stack--tight"
      onSubmit={(event) => {
        event.preventDefault();
        const value = text.trim();
        let good = value === "";
        try {
          const url = new URL(value);
          good ||= url.protocol === "https:" && !url.username && !url.password;
        } catch {
          // Not an address. The message says what to write.
        }
        setBad(!good);
        if (good) patch("verifier", { exitIpVerifierUrl: value || null });
      }}
    >
      <TextField label={t("verifier")} hint={t("verifierHint")} error={bad ? t("badUrl") : null} inputMode="url" placeholder="https://" value={text} onChange={(e) => setText(e.target.value)} />
      {changed ? (
        <Button type="submit" disabled={!ready} pending={pending ? t("saving") : null}>
          {t("save")}
        </Button>
      ) : null}
      <FailureOf name="prefs:verifier" />
    </form>
  );
}

function Updates({ updates, enabled }: { updates: readonly UpdateStatus[]; enabled: boolean }): ReactElement {
  const t = useText(T);
  const order = ["app", "service", "atlas", "filters"] as const;
  return (
    <Group title={t("updates")} text={t("updatesText")}>
      <div className="lines">
        <Toggle name="updateChecks" label={t("check")} hint={t("checkHint")} value={enabled} />
        {order.map((channel) => {
          const update = updates.find((u) => u.channel === channel);
          return update ? <UpdateLine key={channel} update={update} /> : null;
        })}
      </div>
    </Group>
  );
}

function UpdateLine({ update }: { update: UpdateStatus }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const [installing, setInstalling] = useState(false);
  const connected = useAgent((s) => isConfirmed(s) && ACTIVE_STATES.includes(s.snapshot.state));
  const name = `update:${update.channel}`;
  const pending = usePending(name);
  const { state, channel, availableVersion } = update;
  const tone: Tone = state === "rejected" ? "bad" : state === "available" || state === "ready" ? "info" : state === "rolled-back" ? "wait" : "neutral";
  const put = (next: UpdateStatus): void => app.agent.patch("service", (s) => ({ ...s, updates: s.updates.map((u) => (u.channel === channel ? next : u)) }));
  // Only a package with a good signature gets a button that installs it.
  const canInstall = state === "ready" && update.signatureOk === true && availableVersion !== null;
  return (
    <div className="stack stack--tight" data-testid={`update-${channel}`}>
      <div className="row row--between">
        <div>
          <p>
            <strong>{t(`ch.${channel}`)}</strong> <span className="cv-muted">{t("version", { v: update.currentVersion })}</span>
          </p>
          <Badge tone={tone}>{t(`u.${state}`, { v: availableVersion ?? "" })}</Badge>
        </div>
        {canInstall ? (
          <Button variant="primary" disabled={!ready} onClick={() => setInstalling(true)}>
            {t("install")}
          </Button>
        ) : state === "available" ? (
          <Button disabled={!ready} pending={pending ? t("u.verifying") : null} onClick={() => void app.actions.call(name, "updates.verify", { channel }).then((r) => r.ok && put(r.value))}>
            {t("verify")}
          </Button>
        ) : state === "disabled" || state === "checking" || state === "verifying" || state === "installing" ? null : (
          <Button disabled={!ready} pending={pending ? t("u.checking") : null} onClick={() => void app.actions.call(name, "updates.check", { channel }).then((r) => r.ok && put(r.value))}>
            {t("checkNow")}
          </Button>
        )}
      </div>
      {update.reasonCode ? <p className="cv-muted">{reasonText(update.reasonCode, lang).title}. {reasonText(update.reasonCode, lang).next}</p> : null}
      {update.sourceUrl || update.lastCheckedAt ? (
        <p className="cv-field__hint">
          {update.sourceUrl ? t("source", { url: update.sourceUrl }) : ""} {update.lastCheckedAt ? t("checkedAt", { when: formatDateTime(update.lastCheckedAt, lang) }) : ""}
        </p>
      ) : null}
      <FailureOf name={name} />
      {installing && availableVersion ? (
        <Modal
          open
          title={t("installTitle", { v: availableVersion })}
          closeLabel={t("close")}
          onClose={() => setInstalling(false)}
          footer={
            <>
              <Button onClick={() => setInstalling(false)}>{t("cancel")}</Button>
              <Button
                variant="primary"
                pending={pending ? t("u.installing") : null}
                onClick={() => void app.actions.call(name, "updates.install", { channel, version: availableVersion, allowDisconnect: update.requiresDisconnect && connected }).then((r) => r.ok && setInstalling(false))}
              >
                {t("install")}
              </Button>
            </>
          }
        >
          <div className="stack stack--tight">
            <p>{t("installText")}</p>
            {update.requiresDisconnect && connected ? <p>{t("installDrops")}</p> : null}
            <FailureOf name={name} />
          </div>
        </Modal>
      ) : null}
    </div>
  );
}
