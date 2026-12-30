import { useState, type ReactElement } from "react";
import { LifeBuoy } from "lucide-react";
import type { Preferences } from "@cavevpn/contracts";
import { Badge, Button, Segmented, Switch, TextField } from "@cavevpn/ui";
import { go, useAgent, useApp, useFailure, usePending, useReady, useText, useUi } from "../app";
import { canEnlarge } from "../bridge/textSize";
import { COMMAND } from "../lib/keys";
import { texts } from "../lib/text";
import { PlaceField } from "../places/PlaceField";
import { TEXT_SIZES, type TextSize } from "../state/ui";
import { ActionLog } from "./ActionLog";
import { FailureOf, Group, Loaded, toFirstError } from "./parts";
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
  size: ["Μέγεθος κειμένου", "Text size"],
  sizeHint: [`Μεγαλώνει ό,τι δείχνει το παράθυρο. Αλλάζει και με ${COMMAND} μαζί με +, − ή 0.`, `Everything in the window grows. ${COMMAND} with +, − or 0 does the same.`],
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
  trayHint: ["Το κλείσιμο του παραθύρου δεν αποσυνδέει. Για αποσύνδεση πάτησε Αποσύνδεση. Αν κλείσεις αυτή την επιλογή, ή αν ο υπολογιστής δεν έχει γραμμή συστήματος, η εφαρμογή κλείνει εντελώς και η προστασία συνεχίζει χωρίς αυτήν.", "Closing the window does not disconnect. To disconnect, press Disconnect. If you turn this off, or if this computer has no tray, the app closes completely and protection goes on without it."],
  notify: ["Ειδοποιήσεις", "Notifications"],
  notifyHint: ["Μία ειδοποίηση για κάθε πρόβλημα προστασίας, χωρίς διευθύνσεις, τοποθεσίες ή domains.", "One notification for each protection problem, without addresses, locations or domains."],
  privacy: ["Ιδιωτικότητα", "Privacy"],
  history: ["Τοπικό ιστορικό μετρήσεων", "Local history of measurements"],
  historyHint: ["Μόνο αριθμοί, μόνο σε αυτόν τον υπολογιστή, έως 7 ημέρες. Αν το κλείσεις, όσα αποθηκεύτηκαν μένουν μέχρι να λήξουν. Η διαγραφή είναι στις Μετρήσεις.", "Numbers only, on this computer only, for up to 7 days. If you turn it off, what was stored stays until it expires. Deleting is in Metrics."],
  kept: ["Τι κρατά αυτός ο υπολογιστής", "What this computer keeps"],
  keptText: ["Τίποτα από αυτά δεν φεύγει από τον υπολογιστή. Αλλάζεις γνώμη όποτε θέλεις, στις Ρυθμίσεις.", "None of it leaves this computer. You can change your mind at any time, in Settings."],
  audit: ["Αρχείο ενεργειών", "Action log"],
  auditHint: ["Ώρα, είδος και αποτέλεσμα κάθε αλλαγής, έως 7 ημέρες. Χωρίς domains και χωρίς κλειδιά. Αν το κλείσεις, σβήνεται.", "Time, kind and result of each change, for up to 7 days. No domains and no keys. Turning it off deletes it."],
  model: ["Μοντέλο σε αυτόν τον υπολογιστή", "A model on this computer"],
  modelText: ["Προαιρετικό. Γράφει μια εξήγηση κάτω από το κείμενο των κανόνων. Παίρνει μόνο κωδικούς και αριθμούς, ποτέ ονόματα ή διευθύνσεις. Το Cave VPN δεν κατεβάζει μοντέλο: χρειάζεται ένα που τρέχεις ήδη εδώ.", "Optional. It writes an explanation below the text of the rules. It gets only codes and numbers, never names or addresses. Cave VPN does not download a model: you need one that you already run here."],
  modelOn: ["Ανοιχτό", "On"],
  modelOff: ["Κλειστό", "Off"],
  modelTurnOn: ["Ενεργοποίηση", "Turn on"],
  modelTurnOff: ["Απενεργοποίηση", "Turn off"],
  modelUrl: ["Διεύθυνση του μοντέλου", "Address of the model"],
  modelUrlHint: ["Μόνο σε αυτόν τον υπολογιστή, όπως http://127.0.0.1:11434", "Only on this computer, such as http://127.0.0.1:11434"],
  modelUrlBad: ["Γράψε http://, μια διεύθυνση αυτού του υπολογιστή με αριθμούς και, αν χρειάζεται, τη θύρα. Το όνομα localhost δεν γίνεται δεκτό.", "Write http://, an address of this computer in numbers and, if needed, the port. The name localhost is not accepted."],
  modelName: ["Όνομα του μοντέλου", "Name of the model"],
  modelNameHint: ["Ακριβώς όπως το λέει το πρόγραμμα που το τρέχει", "Exactly as the program that runs it calls it"],
  modelNameBad: ["Γράψε το όνομα με λατινικά γράμματα και αριθμούς, χωρίς κενά.", "Write the name in Latin letters and numbers, without spaces."],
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

/** The answer says whether the service took it. */
function usePatch(): (name: string, patch: Patch) => Promise<boolean> {
  const app = useApp();
  return async (name, patch) => {
    const result = await app.actions.call(`prefs:${name}`, "preferences.patch", patch);
    if (result.ok) app.agent.patch("service", (s) => ({ ...s, preferences: result.value }));
    return result.ok;
  };
}

/** Works without the service too, so that a person can always read the screen. */
export function Look(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const saved = useAgent((s) => s.service.data?.preferences ?? null);
  const own = useUi((s) => s.look);
  const size = useUi((s) => s.textSize);
  const patch = usePatch();
  const look = saved ?? own;
  const set = (change: Partial<Pick<Preferences, "language" | "theme" | "reducedMotion">>): void => {
    app.ui.set((s) => ({ look: { ...s.look, ...change } }));
    // The screen follows at once. The service keeps the choice.
    if (saved) app.agent.patch("service", (s) => ({ ...s, preferences: { ...s.preferences, ...change } }));
    if (ready) void patch("look", change);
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
        {canEnlarge() ? (
          <div className="row row--between">
            <span className="line__text">
              <span aria-hidden="true">{t("size")}</span>
              <span className="cv-muted">{t("sizeHint")}</span>
            </span>
            <Segmented label={t("size")} name="size" value={String(size)} onChange={(next) => app.ui.set({ textSize: Number(next) as TextSize })} choices={TEXT_SIZES.map((value) => ({ value: String(value), label: `${value}%` }))} />
          </div>
        ) : null}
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
      <Switch label={label} hint={hint} checked={value} disabled={!ready} pending={pending} onChange={(on) => void patch(name, { [name]: on })} />
      <FailureOf name={`prefs:${name}`} />
    </div>
  );
}

function Records({ preferences }: { preferences: Preferences }): ReactElement {
  const t = useText(T);
  return (
    <>
      <Toggle name="historyEnabled" label={t("history")} hint={t("historyHint")} value={preferences.historyEnabled} />
      <Toggle name="auditLog" label={t("audit")} hint={t("auditHint")} value={preferences.auditLog} />
    </>
  );
}

/** The same two choices for the guide. Only the service can keep them, so without it there is nothing to choose. */
export function LocalRecords(): ReactElement | null {
  const t = useText(T);
  const preferences = useAgent((s) => s.service.data?.preferences ?? null);
  if (!preferences) return null;
  return (
    <Group title={t("kept")} text={t("keptText")}>
      <div className="lines">
        <Records preferences={preferences} />
      </div>
    </Group>
  );
}

function General({ preferences }: { preferences: Preferences }): ReactElement {
  const t = useText(T);
  const patch = usePatch();
  return (
    <>
      <Group title={t("region")}>
        <div className="box">
          <PlaceField label={t("region")} hint={t("regionText")} value={preferences.homeLocationId} onChange={(homeLocationId) => void patch("region", { homeLocationId })} />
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
          <Records preferences={preferences} />
          <ActionLog />
          <Verifier key={preferences.exitIpVerifierUrl ?? ""} saved={preferences.exitIpVerifierUrl} />
        </div>
      </Group>
      <LocalModel key={`${preferences.localModelUrl ?? ""} ${preferences.localModelName ?? ""}`} url={preferences.localModelUrl} name={preferences.localModelName} />
    </>
  );
}

/** A model that the person runs on this computer. The two fields go together, because one without the other asks nobody. */
function LocalModel({ url, name }: { url: string | null; name: string | null }): ReactElement {
  const t = useText(T);
  const ready = useReady();
  const patch = usePatch();
  const pending = usePending("prefs:model");
  const failure = useFailure("prefs:model");
  const [draft, setDraft] = useState({ url: url ?? "", name: name ?? "" });
  const [tried, setTried] = useState(false);
  const on = url !== null && name !== null;
  const wanted = { url: draft.url.trim(), name: draft.name.trim() };
  const changed = wanted.url !== (url ?? "") || wanted.name !== (name ?? "");
  // The service knows which addresses are on this computer. Its answer says which field it is about.
  const refused = failure?.reasonCode === "INVALID_REQUEST" ? failure.safeParams?.["field"] : null;
  return (
    <Group title={t("model")} text={t("modelText")} actions={<Badge tone={on ? "info" : "neutral"}>{t(on ? "modelOn" : "modelOff")}</Badge>}>
      <form
        className="box"
        onSubmit={(event) => {
          event.preventDefault();
          setTried(true);
          const form = event.currentTarget;
          if (!wanted.url || !wanted.name) return toFirstError(form);
          void patch("model", { localModelUrl: wanted.url, localModelName: wanted.name }).then((ok) => (ok ? undefined : toFirstError(form)));
        }}
      >
        <TextField label={t("modelUrl")} hint={t("modelUrlHint")} error={(tried && !wanted.url) || refused === "localModelUrl" ? t("modelUrlBad") : null} inputMode="url" spellCheck={false} autoComplete="off" value={draft.url} onChange={(e) => setDraft({ ...draft, url: e.target.value })} />
        <TextField label={t("modelName")} hint={t("modelNameHint")} error={(tried && !wanted.name) || refused === "localModelName" ? t("modelNameBad") : null} spellCheck={false} autoComplete="off" value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
        {failure && refused !== "localModelUrl" && refused !== "localModelName" ? <FailureOf name="prefs:model" /> : null}
        <div className="row">
          <Button type="submit" disabled={!ready || !changed} pending={pending ? t("saving") : null}>
            {t(on ? "save" : "modelTurnOn")}
          </Button>
          {on ? (
            <Button variant="quiet" disabled={!ready || pending} onClick={() => void patch("model", { localModelUrl: null, localModelName: null })}>
              {t("modelTurnOff")}
            </Button>
          ) : null}
        </div>
      </form>
    </Group>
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
        if (good) void patch("verifier", { exitIpVerifierUrl: value || null });
        else toFirstError(event.currentTarget);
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
