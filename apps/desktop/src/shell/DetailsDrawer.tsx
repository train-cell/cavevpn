import { useCallback, useEffect, useRef, useState, type ReactElement } from "react";
import { Eye, EyeOff, MessageCircleQuestion, RefreshCw } from "lucide-react";
import type { Operation, ResponseOf, Snapshot } from "@cavevpn/contracts";
import { Alert, Button, Drawer, errorText, lackText, reasonText } from "@cavevpn/ui";
import { go, useAgent, useApp, useFailure, useLang, usePanel, usePending, useReady, useText, useUi } from "../app";
import { clock, useTicker } from "../lib/clock";
import { PROTECTS } from "../state/facts";
import { formatAge, formatBytes, formatClock, formatDuration, formatRate } from "../lib/format";
import { texts } from "../lib/text";
import { ACTIVE_STATES, newestOperation } from "../state/connection";
import { stageName, type CheckName, type StatusTone } from "../state/status";
import { AddressKindNote } from "../views/AddressKind";
import { CheckService, useCheckService } from "../views/CheckService";
import { AdviceText, useAdvice } from "./Advice";
import { StatusIcon, useStatus } from "./StatusStrip";

const T = texts({
  title: ["Λεπτομέρειες σύνδεσης", "Connection details"],
  close: ["Κλείσιμο λεπτομερειών", "Close details"],
  explain: ["Εξήγησέ το", "Explain this"],
  explaining: ["Ετοιμάζω…", "Preparing…"],
  meaning: ["Τι σημαίνει", "What it means"],
  byRules: ["Η υπηρεσία το εξηγεί με σταθερούς κανόνες, από τους ελέγχους παρακάτω.", "The service explains it by fixed rules, from the checks below."],
  proof: ["Στοιχεία ελέγχου", "Proof"],
  tunnel: ["Αυθεντικοποίηση σήραγγας", "Tunnel authentication"],
  route: ["Πραγματική διαδρομή", "Real route"],
  dns: ["DNS", "DNS"],
  egressV4: ["Έξοδος IPv4", "IPv4 exit"],
  egressV6: ["Έξοδος IPv6", "IPv6 exit"],
  block: ["Αποκλεισμός διαρροών", "Leak block"],
  exitIp: ["Δημόσια IP", "Public IP"],
  pass: ["Επιβεβαιώθηκε", "Confirmed"],
  fail: ["Απέτυχε", "Failed"],
  pending: ["Σε έλεγχο", "Checking"],
  unknown: ["Άγνωστο", "Unknown"],
  unsupported: ["Δεν υποστηρίζεται", "Not supported"],
  expired: ["Ο έλεγχος έληξε", "The check has expired"],
  never: ["Δεν έχει ελεγχθεί", "Never checked"],
  "ip.not-configured": ["Δεν ελέγχεται τώρα", "Not checked now"],
  expected: ["Η έξοδος έχει αναμενόμενη IP.", "The exit has an expected IP."],
  notExpected: ["Η έξοδος δεν έχει αναμενόμενη IP.", "The exit has no expected IP."],
  "ip.pending": ["Σε έλεγχο", "Checking"],
  "ip.verified": ["Είναι η αναμενόμενη", "It is the expected one"],
  "ip.observed": ["Παρατηρήθηκε, χωρίς πλήρη επιβεβαίωση", "Seen, not fully confirmed"],
  "ip.stale": ["Ο έλεγχος είναι παλιός", "The check is old"],
  "ip.mismatch": ["Διαφέρει από την αναμενόμενη", "It is not the expected one"],
  "ip.unreachable": ["Η υπηρεσία ελέγχου δεν απάντησε", "The check service did not answer"],
  recheck: ["Νέος έλεγχος", "Check again"],
  checking: ["Έλεγχος…", "Checking…"],
  reveal: ["Προβολή IP", "Show IP"],
  hide: ["Απόκρυψη", "Hide"],
  revealText: ["Η προβολή ρωτά την υπηρεσία ελέγχου μέσα από την τρέχουσα διαδρομή. Η τιμή κρύβεται μετά από 30 δευτερόλεπτα.", "Showing it asks the check service over the current route. The value is hidden after 30 seconds."],
  hidden: ["Κρυμμένη", "Hidden"],
  noIp: ["Δεν βρέθηκε δημόσια IP.", "No public IP was found."],
  confirm: ["Αυτή είναι η σωστή IP της εξόδου", "This is the right IP of the exit"],
  confirmText: ["Σύγκρινέ την με την IP του server σου. Από εδώ και πέρα κάθε άλλη θα θεωρείται λάθος.", "Compare it with the IP of your server. From now on any other one counts as wrong."],
  onlySeen: ["Επιβεβαιώνεις μόνο ό,τι φαίνεται εδώ. {family} δεν φάνηκε: αν η έξοδος δηλώνει και τέτοια διεύθυνση, η επιβεβαίωση μένει μισή μέχρι να φανεί.", "You confirm only what is shown here. No {family} was seen: if the exit declares such an address too, the confirmation stays incomplete until it is seen."],
  settings: ["Άνοιγμα ρυθμίσεων", "Open settings"],
  session: ["Συνεδρία", "Session"],
  down: ["Λήψη", "Download"],
  up: ["Αποστολή", "Upload"],
  total: ["σύνολο {n}", "{n} in total"],
  handshake: ["Τελευταία χειραψία", "Last handshake"],
  noTicks: ["Δεν υπάρχουν μετρήσεις για αυτή τη σύνδεση.", "There are no measurements for this connection."],
  filters: ["Ενεργά φίλτρα", "Active filters"],
  noFilters: ["Κανένα", "None"],
  ads: ["Διαφημίσεις", "Ads"],
  trackers: ["Ιχνηλάτες", "Trackers"],
  phishing: ["Phishing", "Phishing"],
  malware: ["Κακόβουλα", "Malware"],
  personal: ["Δικοί σου κανόνες", "Your rules"],
  quiet: ["Μέσα στη σήραγγα, χωρίς απάντηση ακόμη", "Inside the tunnel, no answer yet"],
  operation: ["Τελευταία ενέργεια", "Last action"],
  what: ["Ενέργεια", "Action"],
  stage: ["Στάδιο", "Step"],
  why: ["Αιτία", "Reason"],
  started: ["Ξεκίνησε", "Started"],
  code: ["Κωδικός", "ID"],
  codeText: ["Τον ίδιο κωδικό δείχνει και η εντολή «cavevpn status».", "The command “cavevpn status” shows the same ID."],
  offline: ["Δεν έχω στοιχεία από την υπηρεσία.", "There is no data from the service."],
  lacks: ["Λείπει από τη Συνδυασμένη προστασία", "Missing from combined protection"],
  "by.other": ["Τη σύνδεση την ελέγχει άλλος λογαριασμός.", "Another account controls the connection."],
  "by.administrator": ["Τη σύνδεση την άνοιξε ο διαχειριστής.", "An administrator started the connection."],
  size: ["Μέγεθος πακέτων", "Packet size"],
  sizeText: ["Σε κάποια δίκτυα χάνονται τα μεγάλα πακέτα και μερικές σελίδες κολλάνε. Ο έλεγχος ρωτά μόνο την έξοδο.", "On some networks large packets get lost, and some pages hang. The check asks only the exit."],
  sizeCheck: ["Έλεγχος μεγέθους", "Check the size"],
  sizeFound: ["Περνούν έως {n} bytes, και η σήραγγα στέλνει έως {tunnel}", "Up to {n} bytes get through, and the tunnel sends up to {tunnel}"],
});

const ACTIONS = texts<Operation["type"]>({
  connect: ["Σύνδεση", "Connect"],
  disconnect: ["Αποσύνδεση", "Disconnect"],
  switch: ["Αλλαγή εξόδου", "Switch exit"],
  pause: ["Παύση", "Pause"],
  resume: ["Συνέχιση", "Resume"],
  cancel: ["Ακύρωση", "Cancel"],
  "policy-apply": ["Εφαρμογή αλλαγής", "Apply a change"],
  "policy-rollback": ["Αναίρεση αλλαγής", "Undo a change"],
  "filter-update": ["Ενημέρωση φίλτρων", "Update filters"],
  "gateway-enroll": ["Ένταξη σε πύλη", "Join a gateway"],
  "update-install": ["Εγκατάσταση ενημέρωσης", "Install an update"],
  "recovery-restore": ["Ανάκτηση δικτύου", "Restore the network"],
  "exit-measure": ["Μέτρηση εξόδων", "Measure exits"],
  "speed-test": ["Τεστ ταχύτητας", "Speed test"],
});

const ORDER: readonly CheckName[] = ["tunnel", "route", "dns", "egressV4", "egressV6", "block"];
const TONE: Record<Snapshot["checks"]["dns"], StatusTone> = { pass: "ok", fail: "error", pending: "wait", unknown: "unknown", unsupported: "neutral" };
const IP_TONE: Record<Snapshot["exitIp"]["status"], StatusTone> = { "not-configured": "neutral", pending: "wait", verified: "ok", observed: "neutral", stale: "warn", mismatch: "error", unreachable: "warn" };
const SHOW_MS = 30_000;
const SIZE_GAP_MS = 1000;
const SIZE_TURNS = 30;

export function DetailsDrawer(): ReactElement | null {
  const app = useApp();
  const t = useText(T);
  const open = useUi((s) => s.details);
  const close = useCallback(() => app.ui.set({ details: false }), [app]);
  return (
    <Drawer open={open} title={t("title")} closeLabel={t("close")} onClose={close} className="details">
      {open ? <Details /> : null}
    </Drawer>
  );
}

function Line({ label, tone, value, note, why }: { label: string; tone: StatusTone; value: string; note?: string | null; why?: string | null }): ReactElement {
  return (
    <li className="proof">
      <StatusIcon tone={tone} size={18} />
      <div>
        <p className="proof__label">{label}</p>
        <p className="proof__value cv-num">{[value, note].filter(Boolean).join(" · ")}</p>
        {why ? <p className="proof__value">{why}</p> : null}
      </div>
    </li>
  );
}

function Details(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const status = useStatus();
  const snapshot = useAgent((s) => s.snapshot);
  const checking = usePending("health");
  const failure = useFailure("health");
  useTicker(true, 5000);
  const now = clock().now();
  if (!ready || !snapshot) {
    return (
      <Alert tone="neutral" title={status.title}>
        {t("offline")}
      </Alert>
    );
  }
  const evidence = (name: CheckName): Snapshot["evidence"][number] | undefined => snapshot.evidence.find((e) => e.check === name);
  const line = (name: CheckName): ReactElement => {
    const proof = evidence(name);
    const value = proof?.status ?? (name in snapshot.checks ? snapshot.checks[name as keyof Snapshot["checks"]] : "unknown");
    const old = value === "pass" && proof?.expiresAt ? Date.parse(proof.expiresAt) < now : false;
    const note = proof?.checkedAt ? `${formatClock(proof.checkedAt, lang)} · ${formatAge(proof.checkedAt, now, lang)}` : value === "unsupported" ? null : t("never");
    const reason = proof?.reasonCode ? reasonText(proof.reasonCode, lang) : null;
    const label = t(name as keyof typeof T);
    if (old) return <Line key={name} label={label} tone="warn" value={t("expired")} note={note} />;
    // It passed and still has something to say, so it is not green and both are shown.
    if (value === "pass" && reason) return <Line key={name} label={label} tone="neutral" value={t(name === "egressV4" || name === "egressV6" ? "quiet" : "pass")} note={note} why={`${reason.title}. ${reason.next}`.trim()} />;
    return <Line key={name} label={label} tone={value === "pass" && !PROTECTS.has(snapshot.state) ? "neutral" : TONE[value]} value={reason ? reason.title : t(value)} note={note} />;
  };
  return (
    <div className="stack">
      <Meaning snapshot={snapshot} />
      <section className="stack stack--tight" aria-labelledby="proof-title">
        <h3 id="proof-title">{t("proof")}</h3>
        <ul className="proofs">{ORDER.map(line)}</ul>
        <Button
          icon={<RefreshCw size={16} aria-hidden="true" />}
          pending={checking ? t("checking") : null}
          onClick={() => void app.actions.call("health", "health.run", { checks: [...ORDER] }).then((r) => r.ok && app.agent.resync())}
        >
          {t("recheck")}
        </Button>
        {failure ? <Alert tone="bad" live="alert" title={errorText(failure, lang).title}>{errorText(failure, lang).next}</Alert> : null}
      </section>
      {snapshot.missing?.length ? <Alert tone="wait" title={t("lacks")}>{lackText(snapshot.missing, lang)}</Alert> : null}
      <PublicIp snapshot={snapshot} />
      {ACTIVE_STATES.includes(snapshot.state) ? <Session /> : null}
      {snapshot.activeExitId !== null && ACTIVE_STATES.includes(snapshot.state) ? <PacketSize /> : null}
      <section className="stack stack--tight" aria-labelledby="filters-title">
        <h3 id="filters-title">{t("filters")}</h3>
        <p className="cv-muted">{snapshot.filtersActive.length ? snapshot.filtersActive.map((f) => t(f)).join(", ") : t("noFilters")}</p>
      </section>
      <LastAction />
    </div>
  );
}

/** So that somebody who also looks at the console, or asks for help, can tell which change is meant. */
function LastAction(): ReactElement | null {
  const t = useText(T);
  const lang = useLang();
  const action = useText(ACTIONS);
  const operation = useAgent(newestOperation);
  if (!operation) return null;
  const reason = operation.result === "error" && operation.reasonCode ? reasonText(operation.reasonCode, lang).title : null;
  return (
    <section className="stack stack--tight" aria-labelledby="operation-title" data-operation={operation.operationId}>
      <h3 id="operation-title">{t("operation")}</h3>
      <dl className="pairs">
        <div>
          <dt>{t("what")}</dt>
          <dd>{action(operation.type)}</dd>
        </div>
        <div>
          <dt>{t("stage")}</dt>
          <dd data-testid="operation-stage">{stageName(operation.stage, lang)}</dd>
        </div>
        {reason ? (
          <div>
            <dt>{t("why")}</dt>
            <dd>{reason}</dd>
          </div>
        ) : null}
        <div>
          <dt>{t("started")}</dt>
          <dd className="cv-num">{formatClock(operation.startedAt, lang)}</dd>
        </div>
        <div>
          <dt>{t("code")}</dt>
          <dd>
            <code>{operation.operationId}</code>
          </dd>
        </div>
      </dl>
      <p className="cv-field__hint">{t("codeText")}</p>
    </section>
  );
}

/** What the state means, in the words of the rules and, when the person has set one, of their own model. */
function Meaning({ snapshot }: { snapshot: Snapshot }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const failure = useFailure("advice:state");
  const wanted = useUi((s) => s.explain);
  const findings = snapshot.evidence.map((e) => [e.check, e.status, e.reasonCode].join(" "));
  const advice = useAdvice("state", [snapshot.state, snapshot.reasonCode, ...findings].join("|"));
  const { ask, drop } = advice;
  useEffect(() => {
    if (!wanted) return;
    app.ui.set({ explain: false });
    void ask();
  }, [app, wanted, ask]);
  useEffect(() => drop, [drop]);
  return (
    <section className="stack stack--tight" aria-labelledby="meaning-title">
      <div className="row row--between">
        <h3 id="meaning-title">{t("meaning")}</h3>
        <Button variant="quiet" icon={<MessageCircleQuestion size={16} aria-hidden="true" />} aria-expanded={advice.text !== null} pending={advice.asking ? t("explaining") : null} onClick={() => (advice.text ? drop() : void ask())}>
          {t("explain")}
        </Button>
      </div>
      {snapshot.controlledBy === "other" || snapshot.controlledBy === "administrator" ? <p className="cv-muted" data-testid="controlled-by">{t(`by.${snapshot.controlledBy}`)}</p> : null}
      {advice.text || failure ? null : <p className="cv-muted">{t("byRules")}</p>}
      <div role="status" data-testid="advice">
        {advice.text ? <AdviceText key={advice.text.adviceId} advice={advice.text} /> : null}
      </div>
      {failure ? <Alert tone="bad" live="alert" title={errorText(failure, lang).title}>{errorText(failure, lang).next}</Alert> : null}
    </section>
  );
}

/**
 * The address lives only in this component. It goes away after half a minute,
 * when the window loses the focus and when the drawer closes.
 */
function PublicIp({ snapshot }: { snapshot: Snapshot }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const panel = usePanel();
  const [seen, setSeen] = useState<{ v4: string | null; v6: string | null } | null>(null);
  const alive = useRef(true);
  const pending = usePending("reveal");
  const confirming = usePending("confirm-ip");
  const failure = useFailure("reveal") ?? null;
  const confirmFailure = useFailure("confirm-ip");
  const { status, checkedAt } = snapshot.exitIp;

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  useEffect(() => {
    if (!seen) return undefined;
    const hide = (): void => setSeen(null);
    const onHidden = (): void => {
      if (document.hidden) hide();
    };
    const stops = [clock().after(SHOW_MS, hide), app.agent.bridge.onWindowBlur(hide)];
    window.addEventListener("blur", hide);
    document.addEventListener("visibilitychange", onHidden);
    return () => {
      for (const stop of stops) stop();
      window.removeEventListener("blur", hide);
      document.removeEventListener("visibilitychange", onHidden);
    };
  }, [seen, app]);

  const show = async (): Promise<void> => {
    const result = await app.actions.call("reveal", "health.run", { checks: ["exitIp"], revealExitIp: true });
    // The answer may come after the person looked away.
    if (result.ok && alive.current && document.hasFocus()) setSeen({ v4: result.value.exitIpV4, v6: result.value.exitIpV6 });
  };
  const values = seen ? [seen.v4, seen.v6].filter((v): v is string => v !== null) : [];
  const asks = useCheckService();
  const nothing = status === "not-configured" && !seen;
  const unseen = seen && panel.active ? panel.active.families.filter((family) => seen[family === "ipv4" ? "v4" : "v6"] === null) : [];
  return (
    <section className="stack stack--tight" aria-labelledby="ip-title">
      <h3 id="ip-title">{t("exitIp")}</h3>
      <ul className="proofs">
        <Line label={t(`ip.${status}`)} tone={status === "verified" && !PROTECTS.has(snapshot.state) ? "neutral" : IP_TONE[status]} value={seen || nothing ? "" : t("hidden")} note={checkedAt ? formatClock(checkedAt, lang) : null} why={nothing && panel.active ? t(panel.active.exitIpStatus === "not-configured" ? "notExpected" : "expected") : null} />
      </ul>
      {seen ? (
        <div className="ip" data-testid="ip" role="status">
          {values.length ? values.map((v) => <code key={v}>{v}</code>) : <p>{t("noIp")}</p>}
        </div>
      ) : null}
      {panel.active?.addressKind ? <AddressKindNote kind={panel.active.addressKind} /> : null}
      <CheckService />
      {asks === false ? (
        <div className="row">
          <Button onClick={() => go(app, "settings")}>{t("settings")}</Button>
        </div>
      ) : (
        <>
          <p className="cv-field__hint">{t("revealText")}</p>
          <div className="row">
            <Button icon={seen ? <EyeOff size={16} aria-hidden="true" /> : <Eye size={16} aria-hidden="true" />} pending={pending ? t("checking") : null} onClick={() => (seen ? setSeen(null) : void show())}>
              {t(seen ? "hide" : "reveal")}
            </Button>
          </div>
        </>
      )}
      {seen && values.length > 0 && panel.active && status !== "verified" ? (
        <>
          <p className="cv-field__hint">{t("confirmText")}</p>
          {unseen.length ? <p className="cv-field__hint">{t("onlySeen", { family: unseen.map((family) => (family === "ipv4" ? "IPv4" : "IPv6")).join(", ") })}</p> : null}
          <Button pending={confirming ? t("checking") : null} onClick={() => void app.actions.call("confirm-ip", "exits.confirmIp", { exitId: panel.active!.exitId }).then((r) => (r.ok ? app.agent.load("exits") : undefined))}>
            {t("confirm")}
          </Button>
        </>
      ) : null}
      {[failure, confirmFailure].map((error, i) => (error ? <Alert key={i} tone="bad" live="alert" title={errorText(error, lang).title}>{errorText(error, lang).next}</Alert> : null))}
    </section>
  );
}

type PathSize = NonNullable<ResponseOf<"health.run">["pathSize"]>;
const SIZE_TONE: Record<PathSize["status"], StatusTone> = { pending: "wait", pass: "ok", fail: "warn", unknown: "neutral" };

/** How large a packet may be on the way to the exit. It runs only when somebody asks, and changes no state. */
function PacketSize(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const [size, setSize] = useState<PathSize | null>(null);
  const [searching, setSearching] = useState(false);
  const failure = useFailure("path-size");
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  const check = async (): Promise<void> => {
    setSearching(true);
    // Where packets get lost the search takes seconds, and the same question brings its result.
    for (let turn = 0; alive.current && turn < SIZE_TURNS; turn++) {
      const result = await app.actions.call("path-size", "health.run", { checks: ["pathSize"] });
      if (!alive.current) return;
      setSize(result.ok ? (result.value.pathSize ?? null) : null);
      if (!result.ok || result.value.pathSize?.status !== "pending") break;
      await new Promise<void>((done) => void clock().after(SIZE_GAP_MS, done));
    }
    if (alive.current) setSearching(false);
  };
  const reason = size?.reasonCode ? reasonText(size.reasonCode, lang) : null;
  return (
    <section className="stack stack--tight" aria-labelledby="size-title">
      <h3 id="size-title">{t("size")}</h3>
      <div role="status" data-testid="path-size">
        {size && reason ? (
          <ul className="proofs">
            <Line label={reason.title} tone={SIZE_TONE[size.status]} value={size.largest && size.tunnel ? t("sizeFound", { n: String(size.largest), tunnel: String(size.tunnel) }) : ""} why={reason.next} />
          </ul>
        ) : null}
      </div>
      <p className="cv-field__hint">{t("sizeText")}</p>
      <div className="row">
        <Button pending={searching ? t("checking") : null} onClick={() => void check()}>
          {t("sizeCheck")}
        </Button>
      </div>
      {failure ? <Alert tone="bad" live="alert" title={errorText(failure, lang).title}>{errorText(failure, lang).next}</Alert> : null}
    </section>
  );
}

/** Speed is the difference between two counts. A reset or a gap gives no number. */
function Session(): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const ticks = useAgent((s) => s.ticks);
  const last = ticks.at(-1);
  const before = ticks.at(-2);
  const rate = (name: "rxBytes" | "txBytes"): string => {
    const [a, b] = [before?.[name], last?.[name]];
    if (!before || !last || a === null || b === null || a === undefined || b === undefined || b < a) return t("unknown");
    const seconds = (Date.parse(last.at) - Date.parse(before.at)) / 1000;
    return seconds > 0 && seconds < 60 ? formatRate((b - a) / seconds, lang) : t("unknown");
  };
  return (
    <section className="stack stack--tight" aria-labelledby="session-title">
      <h3 id="session-title">{t("session")}</h3>
      {last ? (
        <dl className="pairs cv-num">
          {(["rxBytes", "txBytes"] as const).map((name) => (
            <div key={name}>
              <dt>{t(name === "rxBytes" ? "down" : "up")}</dt>
              <dd>
                {rate(name)}
                {last[name] === null ? null : <span className="cv-muted"> · {t("total", { n: formatBytes(last[name], lang) })}</span>}
              </dd>
            </div>
          ))}
          <div>
            <dt>{t("handshake")}</dt>
            <dd>{last.handshakeAgeSeconds === null ? t("unknown") : formatDuration(last.handshakeAgeSeconds * 1000)}</dd>
          </div>
        </dl>
      ) : (
        <p className="cv-muted">{t("noTicks")}</p>
      )}
    </section>
  );
}
