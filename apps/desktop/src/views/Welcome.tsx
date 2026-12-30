import { useEffect, useRef, useState, type ReactElement } from "react";
import { Check } from "lucide-react";
import type { Profile } from "@cavevpn/contracts";
import { Alert, Badge, Button, CaveBackdrop, ChoiceCards, Mark, errorText, lackText, reasonText } from "@cavevpn/ui";
import { chosenProfile, go, openDialog, perform, setQuery, useAgent, useApp, useFailure, useLang, usePanel, usePending, useReady, useText, CONNECTION } from "../app";
import { isRecord, keep, kept } from "../lib/keep";
import { texts } from "../lib/text";
import { NothingIsSaved } from "../shell/PendingChange";
import { useStatus, StatusIcon } from "../shell/StatusStrip";
import { abilityName, canFilter } from "../state/abilities";
import { usesTunnel } from "../state/connection";
import { takesExit } from "../state/route";
import { Answers, NobodyAnswers } from "./Filters";
import { AccessNeeded, Loaded } from "./parts";
import { LocalRecords, Look } from "./Settings";

const T = texts({
  step1: ["Γλώσσα και εμφάνιση", "Language and appearance"],
  step2: ["Τι θέλεις να κάνεις", "What you want to do"],
  step3: ["Έλεγχος υπολογιστή", "Checking this computer"],
  step4: ["Δοκιμή", "Test"],
  progress: ["Βήματα", "Steps"],
  of: ["Βήμα {n} από 4", "Step {n} of 4"],
  back: ["Πίσω", "Back"],
  next: ["Συνέχεια", "Continue"],
  skip: ["Περιήγηση χωρίς ενεργοποίηση", "Look around without turning anything on"],
  hello: ["Το δικό σου VPN, στον δικό σου υπολογιστή", "Your own VPN, on your own computer"],
  helloText: ["Το Cave VPN δεν έχει λογαριασμούς ούτε κεντρικό server. Οι επιλογές σου αποθηκεύονται μόνο εδώ. Τίποτα δεν ενεργοποιείται σε αυτόν τον οδηγό αν δεν το πατήσεις εσύ.", "Cave VPN has no accounts and no central server. Your choices are stored here only. Nothing in this guide turns on unless you press it."],
  choose: ["Από πού ξεκινάς;", "Where do you start?"],
  chooseText: ["Μπορείς να προσθέσεις τα υπόλοιπα αργότερα.", "You can add the rest later."],
  filters: ["Τοπικά φίλτρα", "Local filters"],
  filtersText: ["Μπλοκάρει τις πιο γνωστές υπηρεσίες διαφημίσεων και ιχνηλατών σε αυτόν τον υπολογιστή. Για phishing και κακόβουλα domains κατεβάζεις μετά μια λίστα, στη σελίδα Φίλτρα. Η IP σου δεν αλλάζει και δεν χρειάζεσαι server. Τα ερωτήματα DNS που δεν μπλοκάρονται πάνε κρυπτογραφημένα στον πάροχο που διαλέγεις.", "Blocks the best-known ad and tracker services on this computer. For phishing and malicious domains you download a list afterwards, on the Filters page. Your IP does not change, and you need no server. DNS queries that are not blocked go encrypted to the provider you choose."],
  filtersMissing: ["Δεν λειτουργούν σε αυτόν τον υπολογιστή. Η σελίδα Φίλτρα λέει τι λείπει.", "They do not work on this computer. The Filters page says what is missing."],
  wireguard: ["Έχω σύνδεση WireGuard", "I have a WireGuard connection"],
  wireguardText: ["Η IP σου αλλάζει σε αυτή του server. Χρειάζεσαι το αρχείο .conf. Όλη η κίνηση πηγαίνει κρυπτογραφημένη στον server που σου το έδωσε. Όποιος τον διαχειρίζεται βλέπει τις συνδέσεις που βγαίνουν από εκεί.", "Your IP changes to that of the server. You need the .conf file. All traffic goes encrypted to the server that gave it to you. Whoever runs it sees the connections that leave from there."],
  own: ["Έχω δική μου πύλη ή server εξόδου", "I have my own gateway or exit server"],
  ownText: ["Με server σε άλλο δίκτυο η IP σου αλλάζει. Μια πύλη στο σπίτι δουλεύει μόνο μέσα στο δίκτυο του σπιτιού και οι σελίδες βλέπουν την οικιακή IP. Χρειάζεσαι ένα Linux με το cavectl. Η κίνηση πηγαίνει μόνο στα δικά σου μηχανήματα.", "With a server on another network your IP changes. A gateway at home works only inside your home network, and sites see your home IP. You need a Linux machine with cavectl. Traffic goes only to your own machines."],
  check: ["Μπορεί αυτός ο υπολογιστής;", "Can this computer do it?"],
  checkText: ["Αυτά βρήκε η υπηρεσία.", "This is what the service found."],
  yes: ["Υποστηρίζεται", "Supported"],
  no: ["Δεν υποστηρίζεται", "Not supported"],
  permission: ["Τι θα αλλάξει στον υπολογιστή", "What will change on this computer"],
  permissionText: ["Όταν ενεργοποιείς την προστασία, η υπηρεσία του Cave VPN αλλάζει το DNS, τις διαδρομές και το firewall αυτού του υπολογιστή. Όταν αποσυνδέεσαι, τα επαναφέρει. Την άδεια γι' αυτό την έδωσε στην εγκατάσταση ένας διαχειριστής, οπότε το λειτουργικό δεν θα σε ρωτήσει ξανά.", "When you turn protection on, the Cave VPN service changes the DNS, the routes and the firewall of this computer. When you disconnect, it puts them back. An administrator gave permission for this at the installation, so the operating system will not ask you again."],
  test: ["Δοκίμασέ το τώρα ή αργότερα", "Try it now or later"],
  testFilters: ["Θα ενεργοποιηθούν τα τοπικά φίλτρα και θα ελεγχθεί ότι απαντούν.", "The local filters will turn on, and a check will show that they answer."],
  testProvider: ["Διάλεξε πρώτα ποιος απαντά στα ερωτήματα DNS που δεν μπλοκάρονται.", "First choose who answers the DNS queries that are not blocked."],
  testExit: ["Πρόσθεσε πρώτα την έξοδό σου. Μετά η σύνδεση γίνεται με ένα πάτημα από τον χάρτη.", "Add your exit first. After that, one press on the map connects you."],
  testGateway: ["Η πύλη «{name}» είναι έτοιμη. Η σύνδεση θα ανοίξει τη σήραγγα ως εκεί και θα ελέγξει DNS, IPv6 και διαρροές.", "The gateway “{name}” is ready. Connecting opens the tunnel to it and checks DNS, IPv6 and leaks."],
  testReady: ["Η έξοδος «{name}» είναι έτοιμη. Η σύνδεση θα ανοίξει τη σήραγγα και θα ελέγξει DNS, IPv6 και διαρροές.", "The exit “{name}” is ready. Connecting opens the tunnel and checks DNS, IPv6 and leaks."],
  run: ["Ενεργοποίηση φίλτρων", "Turn filters on"],
  connect: ["Σύνδεση", "Connect"],
  add: ["Προσθήκη εξόδου", "Add exit"],
  gateway: ["Προσθήκη πύλης", "Add gateway"],
  sending: ["Αποστολή…", "Sending…"],
  result: ["Αποτέλεσμα", "Result"],
  map: ["Άνοιγμα χάρτη", "Open the map"],
});

type Way = "filters" | "wireguard" | "own";
const DRAFT = "draft.welcome";
const isDraft = (v: unknown): v is { step: 1 | 2 | 3 | 4; way: Way } => isRecord(v) && [1, 2, 3, 4].includes(v["step"] as number) && ["filters", "wireguard", "own"].includes(v["way"] as string);

export default function Welcome(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const [{ step, way: picked }, set] = useState(() => kept(DRAFT, isDraft) ?? { step: 1 as const, way: "filters" as Way });
  // What cannot run here is no place to begin.
  const noFilters = useAgent((s) => canFilter(s) === false);
  const way = noFilters && picked === "filters" ? "wireguard" : picked;
  const title = useRef<HTMLHeadingElement>(null);
  const first = useRef(true);
  useEffect(() => {
    keep(DRAFT, { step, way });
    if (step > 1) app.ui.set({ welcomed: true });
    if (first.current) first.current = false;
    else title.current?.focus();
  }, [app, step, way]);
  const move = (to: number): void => set((s) => ({ ...s, step: Math.max(1, Math.min(4, to)) as 1 }));
  const finish = (): void => {
    keep(DRAFT, null);
    app.ui.set({ welcomed: true });
    setQuery(app, "");
    go(app, "map");
    void app.actions.call("prefs:onboarding", "preferences.patch", { onboardingDone: true }).then((r) => {
      if (r.ok) app.agent.patch("service", (s) => ({ ...s, preferences: r.value }));
    });
  };
  const names = [t("step1"), t("step2"), t("step3"), t("step4")];
  const heading = [t("hello"), t("choose"), t("check"), t("test")][step - 1];
  return (
    <div className="welcome">
      <aside className="welcome__side">
        <p className="welcome__brand">
          <Mark size={32} /> Cave VPN
        </p>
        <ol className="welcome__steps" aria-label={t("progress")}>
          {names.map((name, i) => (
            <li key={name} aria-current={i + 1 === step ? "step" : undefined} data-done={i + 1 < step || undefined}>
              {name}
            </li>
          ))}
        </ol>
        <CaveBackdrop className="welcome__rock" />
      </aside>
      <main id="main" className="welcome__main">
        <div className="welcome__body">
          <div>
            <p className="cv-muted">{t("of", { n: step })}</p>
            <h1 ref={title} tabIndex={-1}>
              {heading}
            </h1>
          </div>
          <AccessNeeded />
          <NothingIsSaved />
          {step === 1 ? (
            <>
              <p>{t("helloText")}</p>
              <Look />
              <LocalRecords />
            </>
          ) : null}
          {step === 2 ? (
            <>
              <p>{t("chooseText")}</p>
              <ChoiceCards<Way>
                label={t("choose")}
                name="way"
                value={way}
                onChange={(next) => set((s) => ({ ...s, way: next }))}
                choices={[
                  { value: "filters", label: t("filters"), detail: t(noFilters ? "filtersMissing" : "filtersText"), disabled: noFilters },
                  { value: "wireguard", label: t("wireguard"), detail: t("wireguardText") },
                  { value: "own", label: t("own"), detail: t("ownText") },
                ]}
              />
            </>
          ) : null}
          {step === 3 ? <CheckStep /> : null}
          {step === 4 ? <TestStep way={way} /> : null}
        </div>
        <footer className="welcome__foot">
          <Button variant="quiet" onClick={finish}>
            {t("skip")}
          </Button>
          {step > 1 ? <Button onClick={() => move(step - 1)}>{t("back")}</Button> : null}
          {step < 4 ? (
            <Button variant="primary" onClick={() => move(step + 1)}>
              {t("next")}
            </Button>
          ) : (
            <Button variant="primary" onClick={finish}>
              {t("map")}
            </Button>
          )}
        </footer>
      </main>
    </div>
  );
}

function CheckStep(): ReactElement {
  const t = useText(T);
  const lang = useLang();
  return (
    <>
      <p>{t("checkText")}</p>
      <Loaded name="capabilities">
        {(capabilities) => (
          <ul className="lines">
            {capabilities.items.map((item) => (
              <li key={item.name} className="row row--between">
                <span className="line__text">
                  {abilityName(item.name, lang)}
                  {item.supported ? null : item.requirements?.length ? <span className="cv-muted">{lackText(item.requirements, lang)}</span> : item.reasonCode ? <span className="cv-muted">{reasonText(item.reasonCode, lang).title}</span> : null}
                </span>
                <Badge tone={item.supported ? "neutral" : "wait"} icon={item.supported ? <Check size={14} aria-hidden="true" /> : undefined}>
                  {t(item.supported ? "yes" : "no")}
                </Badge>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Alert tone="info" title={t("permission")}>
        {t("permissionText")}
      </Alert>
    </>
  );
}

/** Nothing starts by itself. The result is the state that the service reports. */
function TestStep({ way }: { way: Way }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const status = useStatus();
  const state = useAgent((s) => s.snapshot?.state);
  const profiles = useAgent((s) => s.profiles.data);
  const panel = usePanel();
  const pending = usePending(CONNECTION);
  const failure = useFailure(CONNECTION);
  // Unknown until the page of the filters has its answer. The service refuses without one.
  const provider = useAgent((s) => s.filters.data?.resolverId ?? null);
  useEffect(() => {
    // The wizard choice decides which profile the button uses.
    const fits = way === "filters" ? (p: Profile) => !usesTunnel(p) : way === "own" ? usesTunnel : takesExit;
    const current = chosenProfile(app);
    if (current && fits(current)) return;
    const wanted = profiles?.find(fits);
    if (wanted) app.ui.set({ profileId: wanted.profileId });
  }, [app, profiles, way]);
  const name = panel.chosen?.label ?? panel.gateway?.label ?? null;
  const canConnect = way !== "filters" && name !== null && panel.kind === "ready";
  const resting = state === "OFF" || state === undefined;
  return (
    <>
      <p>{way === "filters" ? t(provider ? "testFilters" : "testProvider") : canConnect && name !== null ? t(panel.chosen ? "testReady" : "testGateway", { name }) : t("testExit")}</p>
      {way === "filters" ? (
        <>
          <NobodyAnswers />
          <Loaded name="filters">{(filters) => <Answers filters={filters} />}</Loaded>
        </>
      ) : null}
      <div className="row">
        {way === "filters" ? (
          <Button variant="primary" size="l" disabled={!ready || !resting || !provider} pending={pending ? t("sending") : null} onClick={() => void perform(app, "enable-filters")}>
            {t("run")}
          </Button>
        ) : canConnect ? (
          <Button variant="primary" size="l" disabled={!ready || !resting} pending={pending ? t("sending") : null} onClick={() => void perform(app, panel.main.action, panel)}>
            {t("connect")}
          </Button>
        ) : (
          <Button size="l" disabled={!ready} onClick={() => openDialog(app, { kind: "exit-add", source: way === "wireguard" ? "wireguard" : "server" })}>
            {t("add")}
          </Button>
        )}
        {way === "own" ? (
          <Button size="l" onClick={() => go(app, "devices")}>
            {t("gateway")}
          </Button>
        ) : null}
      </div>
      {failure ? (
        <Alert tone="bad" live="alert" title={errorText(failure, lang).title}>
          {errorText(failure, lang).next}
        </Alert>
      ) : null}
      <div className="box" role="status" aria-label={t("result")}>
        <div className="row">
          <StatusIcon tone={status.tone} state={status.confirmed ? state : undefined} />
          <strong>{status.title}</strong>
        </div>
        {status.detail ? <p className="cv-muted">{status.detail}</p> : null}
      </div>
    </>
  );
}
