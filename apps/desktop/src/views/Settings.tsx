import { useState, type ReactElement } from "react";
import { LifeBuoy } from "lucide-react";
import type { Preferences } from "@cavevpn/contracts";
import { Button, Segmented, Switch, TextField } from "@cavevpn/ui";
import { go, useAgent, useApp, usePending, useReady, useText, useUi } from "../app";
import { texts } from "../lib/text";
import { PlaceField } from "../places/PlaceField";
import { FailureOf, Group, Loaded } from "./parts";
import { Updates } from "./Updates";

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
  check: ["Έλεγχος για νέες εκδόσεις", "Check for new versions"],
  checkHint: ["Ρωτά μόνο τη δημόσια πηγή του έργου. Κλειστό σημαίνει καμία κλήση.", "Asks only the public source of the project. Off means no call at all."],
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
            <Updates updates={service.updates} toggle={<Toggle name="updateChecks" label={t("check")} hint={t("checkHint")} value={service.preferences.updateChecks} />} />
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
