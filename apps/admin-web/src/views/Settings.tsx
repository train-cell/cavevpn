import { Button, Switch, TextField, useToast } from "@cavevpn/ui";
import { Download } from "lucide-react";
import { useState, type FormEvent, type ReactElement } from "react";
import type { Refusal } from "../api/client";
import type { NewSettings, Session, Settings as Stored } from "../api/types";
import { Problem, Shown, useThing, useTools } from "../shell/context";
import { CopyText, Section } from "../shell/parts";
import { Cancelled } from "../state/change";
import { useText } from "../text/text";

const text = {
  title: ["Ρυθμίσεις", "Settings"],
  name: ["Όνομα της πύλης", "Name of the gateway"],
  nameAbout: ["Το βλέπουν οι συσκευές που συνδέονται.", "Devices that join see it."],
  save: ["Αποθήκευσε", "Save"],
  saving: ["Αποθηκεύεται", "Saving"],
  saved: ["Αποθηκεύτηκε", "Saved"],
  records: ["Τι κρατά η πύλη", "What the gateway keeps"],
  recordsAbout: ["Ποτέ ιστότοπους ή ποια συσκευή έκανε τι.", "Never websites, nor which device did what."],
  history: ["Ιστορικό μετρήσεων", "History of measurements"],
  historyHint: ["Συνολικά νούμερα για επτά ημέρες.", "Totals for seven days."],
  historyLeft: ["Δεν γράφεται τίποτα νέο. Όσα έχουν κρατηθεί διαγράφονται μόνα τους επτά ημέρες αφού το έκλεισες, ή τώρα αν το ζητήσεις.", "Nothing new is written. What was kept is deleted by itself seven days after you turned it off, or now if you ask for it."],
  historyDelete: ["Διάγραψε το ιστορικό", "Delete the history"],
  historyDeleted: ["Το ιστορικό διαγράφηκε", "The history was deleted"],
  deleting: ["Διαγράφεται", "Deleting"],
  audit: ["Ημερολόγιο διαχείρισης", "Administration log"],
  auditHint: ["Ποια αλλαγή έγινε και πότε, για επτά ημέρες.", "Which change happened and when, for seven days."],
  password: ["Κωδικός διαχειριστή", "Administrator password"],
  passwordAbout: ["Η αλλαγή του κλείνει όλες τις άλλες συνεδρίες.", "Changing it ends every other session."],
  current: ["Τωρινός κωδικός", "Present password"],
  next: ["Νέος κωδικός", "New password"],
  rule: ["Τουλάχιστον 12 χαρακτήρες.", "At least 12 characters."],
  change: ["Άλλαξε τον κωδικό", "Change the password"],
  changed: ["Ο κωδικός άλλαξε", "The password was changed"],
  verifier: ["Έλεγχος διεύθυνσης", "Address check"],
  verifierAbout: [
    "Μια δική σου υπηρεσία που απαντά με τη διεύθυνση όποιου τη ρωτά. Η πύλη τη ρωτά μέσα από κάθε έξοδο και συγκρίνει. Χωρίς αυτή, η διεύθυνση λέγεται άγνωστη.",
    "A service of your own that answers with the address of whoever asks. The gateway asks it through each exit and compares. Without it, the address is called unknown.",
  ],
  url: ["Διεύθυνση HTTPS", "HTTPS address"],
  urlHint: ["Άφησέ το κενό για να σταματήσει ο έλεγχος.", "Leave it empty to stop the check."],
  see: ["Δες την αλλαγή", "See the change"],
  titleVerifier: ["Υπηρεσία ελέγχου διεύθυνσης", "Address check service"],
  backup: ["Αντίγραφο ασφαλείας", "Backup"],
  backupAbout: ["Ονόματα, ομάδες, διαδρομές και δημόσια κλειδιά. Δεν περιέχει ιδιωτικά κλειδιά ούτε τον κωδικό σου.", "Names, groups, paths and public keys. It holds no private keys and not your password."],
  make: ["Κατέβασε αντίγραφο", "Download a backup"],
  making: ["Ετοιμάζεται", "Preparing"],
  made: ["Το αντίγραφο κατέβηκε", "The backup was downloaded"],
  restore: ["Η επαναφορά γίνεται στην κονσόλα, γιατί αλλάζει ποιες συσκευές μπαίνουν:", "Restoring happens on the console, because it changes which devices get in:"],
  onConsole: ["Από την εφαρμογή δεν κατεβαίνει. Εκτέλεσε στην πύλη:", "It cannot be downloaded through the app. Run on the gateway:"],
  console: ["Αν χαθεί ο πίνακας", "If the panel is lost"],
  consoleAbout: ["Αυτά δουλεύουν στην κονσόλα της πύλης ακόμη και χωρίς δίκτυο.", "These work on the gateway's console even without a network."],
  doctor: ["Τι λειτουργεί και τι όχι:", "What works and what does not:"],
  recover: ["Νέος κωδικός διαχειριστή:", "A new administrator password:"],
  rollback: ["Επιστροφή από μια αλλαγή που περιμένει:", "Back from a change that is waiting:"],
  version: ["Έκδοση", "Version"],
  versionNow: ["Τρέχει η {version}.", "Version {version} is running."],
  upgrade: [
    "Η πύλη δεν ψάχνει μόνη της για νέες εκδόσεις και δεν υπάρχει ακόμη έτοιμο πακέτο για λήψη. Φτιάξε το νέο πακέτο στον υπολογιστή σου όπως την πρώτη φορά, έλεγξε το άθροισμα SHA-256 και εγκατέστησέ το. Κλειδιά, συσκευές και κανόνες μένουν.",
    "The gateway does not look for new versions by itself, and there is no package to download yet. Build the new package on your computer like the first time, compare its SHA-256 sum and install it. Keys, devices and rules stay.",
  ],
} as const;

function useSave(): { busy: string; error: { of: string; why: Refusal } | null; run: (of: string, call: () => Promise<unknown>) => Promise<boolean> } {
  const { live, changes } = useTools();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState<{ of: string; why: Refusal } | null>(null);
  return {
    busy,
    error,
    run: async (of, call) => {
      setBusy(of);
      setError(null);
      try {
        await changes.critical(call);
        return true;
      } catch (e) {
        if (!(e instanceof Cancelled) && !live.over(e)) setError({ of, why: e as Refusal });
        return false;
      } finally {
        setBusy("");
      }
    },
  };
}

function Stored({ settings }: { settings: Stored }): ReactElement {
  const { live } = useTools();
  const say = useText(text);
  const toast = useToast();
  const { busy, error, run } = useSave();
  const [label, setLabel] = useState(settings.label);
  const put = async (of: string, body: NewSettings): Promise<void> => {
    if (!(await run(of, () => live.client.write<Stored>("PUT", "/v1/settings", body)))) return;
    toast(say("saved"));
    await live.refresh("settings", "status");
  };
  const forget = async (): Promise<void> => {
    if (!(await run("forget", () => live.client.write("DELETE", "/v1/metrics/history")))) return;
    toast(say("historyDeleted"));
    await live.refresh("settings");
  };
  const problem = (of: string): ReactElement | null => (error?.of === of ? <Problem error={error.why} /> : null);
  return (
    <>
      <Section title={say("name")} about={say("nameAbout")}>
        <form
          className="gw-stack gw-stack--tight"
          onSubmit={(event) => {
            event.preventDefault();
            void put("label", { label: label.trim() });
          }}
        >
          {problem("label")}
          <TextField label={say("name")} name="label" required maxLength={64} value={label} onChange={(event) => setLabel(event.target.value)} />
          <Button type="submit" disabled={label.trim() === settings.label || label.trim() === ""} pending={busy === "label" && say("saving")}>
            {say("save")}
          </Button>
        </form>
      </Section>
      <Section title={say("records")} about={say("recordsAbout")}>
        {problem("historyEnabled")}
        {problem("auditEnabled")}
        <Switch label={say("history")} hint={say(settings.historyKept && !settings.historyEnabled ? "historyLeft" : "historyHint")} checked={settings.historyEnabled} pending={busy === "historyEnabled"} onChange={(on) => void put("historyEnabled", { historyEnabled: on })} />
        {settings.historyKept ? (
          <div>
            <Button pending={busy === "forget" && say("deleting")} onClick={() => void forget()}>
              {say("historyDelete")}
            </Button>
          </div>
        ) : null}
        {problem("forget")}
        <Switch label={say("audit")} hint={say("auditHint")} checked={settings.auditEnabled} pending={busy === "auditEnabled"} onChange={(on) => void put("auditEnabled", { auditEnabled: on })} />
      </Section>
    </>
  );
}

function Password(): ReactElement {
  const { live } = useTools();
  const say = useText(text);
  const toast = useToast();
  const { busy, error, run } = useSave();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const submit = async (event: FormEvent): Promise<void> => {
    event.preventDefault();
    if (!(await run("password", () => live.client.write<Session>("PUT", "/v1/session/password", { current, next }, { tries: 1 })))) return;
    setCurrent("");
    setNext("");
    toast(say("changed"));
  };
  return (
    <form className="gw-stack gw-stack--tight" onSubmit={(event) => void submit(event)}>
      <Problem error={error?.why} />
      <TextField label={say("current")} type="password" name="current" autoComplete="current-password" required value={current} onChange={(event) => setCurrent(event.target.value)} />
      <TextField label={say("next")} hint={say("rule")} type="password" name="next" autoComplete="new-password" required minLength={12} maxLength={256} value={next} onChange={(event) => setNext(event.target.value)} />
      <Button type="submit" pending={busy !== "" && say("saving")}>
        {say("change")}
      </Button>
    </form>
  );
}

function Verifier({ url }: { url: string }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const [value, setValue] = useState(url);
  return (
    <form
      className="gw-stack gw-stack--tight"
      onSubmit={(event) => {
        event.preventDefault();
        void changes.propose(say("titleVerifier"), { kind: "verifier.set", url: value.trim() });
      }}
    >
      <TextField label={say("url")} hint={say("urlHint")} type="url" name="verifier" placeholder="https://ip.example.net/" value={value} onChange={(event) => setValue(event.target.value)} />
      <Button type="submit" disabled={value.trim() === url}>
        {say("see")}
      </Button>
    </form>
  );
}

function Backup(): ReactElement {
  const { live } = useTools();
  const say = useText(text);
  const toast = useToast();
  const { busy, error, run } = useSave();
  const make = (): Promise<unknown> =>
    run("backup", async () => {
      const file = URL.createObjectURL(new Blob([await live.client.file("POST", "/v1/backups")], { type: "application/json" }));
      const link = document.createElement("a");
      link.href = file;
      link.download = `cavevpn-gateway-${new Date().toISOString().slice(0, 10)}.json`;
      link.click();
      setTimeout(() => URL.revokeObjectURL(file), 10_000);
      toast(say("made"));
    });
  return (
    <div className="gw-stack gw-stack--tight">
      <Problem error={error?.why} />
      {live.transport.kind === "browser" ? (
        <Button icon={<Download size={16} aria-hidden="true" />} pending={busy !== "" && say("making")} onClick={() => void make()}>
          {say("make")}
        </Button>
      ) : (
        <>
          <p>{say("onConsole")}</p>
          <CopyText value="sudo cavectl backup --out backup.json" label="cavectl backup" />
        </>
      )}
      <p>{say("restore")}</p>
      <CopyText value="sudo cavectl restore backup.json" label="cavectl restore" />
    </div>
  );
}

export default function Settings(): ReactElement {
  const say = useText(text);
  const { data: status } = useThing("status");
  return (
    <div className="gw-page">
      <header className="gw-page__head">
        <h1>{say("title")}</h1>
      </header>
      <Shown thing="settings" rows={4}>
        {(settings) => <Stored key={settings.label} settings={settings} />}
      </Shown>
      <Section title={say("password")} about={say("passwordAbout")}>
        <Password />
      </Section>
      <Section title={say("verifier")} about={say("verifierAbout")}>
        <Shown thing="policy" rows={1}>{(policy) => <Verifier key={policy.verifier} url={policy.verifier} />}</Shown>
      </Section>
      <Section title={say("backup")} about={say("backupAbout")}>
        <Backup />
      </Section>
      <Section title={say("console")} about={say("consoleAbout")}>
        <div className="gw-stack gw-stack--tight">
          <p>{say("doctor")}</p>
          <CopyText value="sudo cavectl doctor" label="cavectl doctor" />
          <p>{say("recover")}</p>
          <CopyText value="sudo cavectl recover" label="cavectl recover" />
          <p>{say("rollback")}</p>
          <CopyText value="sudo cavectl rollback" label="cavectl rollback" />
        </div>
      </Section>
      <Section title={say("version")}>
        <div className="gw-stack gw-stack--tight">
          {status ? <p>{say("versionNow", { version: status.version })}</p> : null}
          <p>{say("upgrade")}</p>
          <CopyText value="sudo apt install ./cavevpn-gateway_*.deb" label="apt install" />
        </div>
      </Section>
    </div>
  );
}
