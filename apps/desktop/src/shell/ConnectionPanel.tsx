import { useRef, type ReactElement } from "react";
import { ArrowDownUp, ChevronsUpDown, Clock, Lock, Pause, Settings2, ShieldQuestion, X } from "lucide-react";
import { placeName } from "@cavevpn/atlas";
import type { ApiError, Operation } from "@cavevpn/contracts";
import { Alert, Button, IconButton, Menu, errorText, lackText, reasonText, useKeptFocus, type Lang } from "@cavevpn/ui";
import { CONNECTION, go, pause, perform, reload, useAgent, useApp, useFailure, useLang, usePanel, usePending, useText, useUi } from "../app";
import { geoIndex } from "../atlas/assets";
import { clock, endOf, useTicker } from "../lib/clock";
import { formatClock, formatDuration } from "../lib/format";
import { texts } from "../lib/text";
import { confirmHint, mismatchText } from "../places/exitText";
import { isUpUnproven, lastProof, neverAnswered, newestOperation } from "../state/connection";
import { actionLabel } from "../state/actionText";
import { factsOf, routeText } from "../state/facts";
import { FIRST_PROFILES } from "../state/firstProfiles";
import { NO_VERIFIER, type ActionId, type Panel } from "../state/panel";
import { gapText } from "../state/route";
import { runningTest } from "../state/speed";
import { findingOf, missingText, stageName } from "../state/status";
import { AccessNeeded, useLimit } from "../views/parts";
import { StatusIcon, useProofClock } from "./StatusStrip";

const T = texts({
  panel: ["Σύνδεση", "Connection"],
  profile: ["Προφίλ", "Profile"],
  noProfile: ["Κανένα προφίλ", "No profile"],
  manage: ["Διαχείριση προφίλ", "Manage profiles"],
  managed: ["του διαχειριστή", "of the administrator"],
  recommended: ["Προτεινόμενη έξοδος", "Recommended exit"],
  preferred: ["Προτιμώμενη έξοδος", "Preferred exit"],
  chosen: ["Επιλεγμένη έξοδος", "Selected exit"],
  last: ["Τελευταία έξοδος", "Last exit"],
  active: ["Ενεργή", "Active"],
  selected: ["Επιλεγμένη", "Selected"],
  exit: ["Έξοδος", "Exit"],
  noExit: ["Καμία έξοδος", "No exit"],
  noExitText: ["Πρόσθεσε έναν server ή ένα αρχείο WireGuard.", "Add a server or a WireGuard file."],
  pick: ["Διάλεξε έξοδο", "Choose an exit"],
  pickText: ["Από τη λίστα ή από τον χάρτη.", "From the list or from the map."],
  place: ["Επιλεγμένη τοποθεσία", "Selected place"],
  noneHere: ["Δεν έχεις έξοδο εδώ. Διάλεξε μία.", "You have no exit here. Choose one."],
  noneFits: ["Καμία έξοδος δεν ταιριάζει εδώ", "No exit fits here"],
  pickHere: ["{n} {n|έξοδος|έξοδοι}. Διάλεξε μία.", "{n} {n|exit|exits}. Choose one."],
  // Through the gateway at home
  gateway: ["Πύλη", "Gateway"],
  noGateway: ["Χωρίς πύλη", "No gateway"],
  otherGateway: ["Άλλη πύλη", "Another gateway"],
  viaHome: ["Οι σελίδες βλέπουν την IP του σπιτιού.", "Websites see the IP of your home."],
  viaExit: ["Την έξοδο την ορίζει η πύλη.", "The gateway sets the exit."],
  orOther: ["Μπορείς και να διαλέξεις άλλο προφίλ.", "You can also choose another profile."],
  gatewayUnread: ["Δεν ξέρω αν υπάρχει πύλη", "It is not known whether there is a gateway"],
  again: ["Δοκιμή ξανά", "Try again"],
  gone: ["Η έξοδος που είχες επιλέξει δεν υπάρχει πια", "The exit you selected no longer exists"],
  goneText: ["Καμία άλλη δεν πήρε τη θέση της. Διάλεξε εσύ την επόμενη.", "No other exit took its place. Choose the next one yourself."],
  unfit: ["Εδώ καμία έξοδος δεν καλύπτει το προφίλ «{profile}»", "No exit here meets the profile “{profile}”"],
  unfitText: ["Δεν άλλαξα ούτε τη χώρα ούτε το προφίλ. Αυτό το αποφασίζεις εσύ.", "Neither the country nor the profile was changed. That is for you to decide."],
  filtersOnly: ["Τοπικά φίλτρα", "Local filters"],
  filtersText: ["Η δημόσια IP σου δεν αλλάζει.", "Your public IP does not change."],
  localFilters: ["Τοπικά φίλτρα", "Local filters"],
  // While an answer is on its way
  sending: ["Αποστολή…", "Sending…"],
  cancelling: ["Ακύρωση…", "Cancelling…"],
  // Notices
  permission: ["Επιβεβαίωση στο λειτουργικό", "Confirm in the operating system"],
  permissionText: ["Το λειτουργικό ζητά άδεια για την αλλαγή δικτύου. Μέχρι να απαντήσεις δεν αλλάζει τίποτα.", "The operating system asks for permission to change the network. Nothing changes until you answer."],
  cannot: ["Αυτός ο συνδυασμός δεν λειτουργεί", "This combination does not work"],
  noStrict: ["Το προφίλ ζητά αυστηρή προστασία", "The profile asks for strict protection"],
  openProfile: ["Άνοιγμα προφίλ", "Open the profile"],
  recovering: ["Έλεγχος μετά την επανεκκίνηση", "Checking after the restart"],
  recoveringStrict: ["Η αυστηρή προστασία κρατά το Internet κλειστό. Ελέγχω ότι ο αποκλεισμός ισχύει ακόμη, το πολύ για 10 δευτερόλεπτα. Μπορείς να αποσυνδεθείς και τώρα.", "Strict protection keeps the Internet closed. I am checking that the block still holds, for 10 seconds at most. You can also disconnect now."],
  recoveringOpen: ["Ελέγχω τι έμεινε από την προηγούμενη σύνδεση. Μέχρι τότε δεν ξέρω αν υπάρχει προστασία.", "I am checking what is left of the last connection. Until then I do not know whether you are protected."],
  speed: ["Τεστ ταχύτητας", "Speed test"],
  speedRuns: ["Τεστ ταχύτητας, σε εξέλιξη", "Speed test, in progress"],
  explain: ["Εξήγησέ το", "Explain this"],
  to: ["Προς: {exit}", "To: {exit}"],
  slow: ["Αργεί περισσότερο από το συνηθισμένο", "This takes longer than usual"],
  slowText: ["Κωδικός TIMEOUT. Μπορείς να περιμένεις ή να ακυρώσεις.", "Code TIMEOUT. You can wait or cancel."],
  blocked: ["Η κίνηση μπλοκαρίστηκε", "Traffic is blocked"],
  blockedText: ["Τίποτα δεν βγαίνει στο Internet μέχρι να επιστρέψει η προστασία ή να αποσυνδεθείς εσύ.", "Nothing leaves for the Internet until protection is back or you disconnect."],
  blockedWaits: ["Τίποτα δεν βγαίνει στο Internet. Θα συνεχίσει μόνο του όταν απαντήσει η έξοδος.", "Nothing leaves for the Internet. It goes on by itself when the exit answers."],
  lastProof: ["Τελευταία επιβεβαίωση στις {time}.", "Last confirmed at {time}."],
  noProof: ["Δεν υπάρχει παλιότερη επιβεβαίωση.", "There is no earlier confirmation."],
  taken: ["Η υπηρεσία το φτιάχνει ξανά μόνη της. Αν ξανασυμβεί, κλείσε άλλα προγράμματα VPN.", "The service puts it right by itself. If it happens again, close other VPN programs."],
  noAddress: ["Δεν έγινε σύνδεση. Δοκίμασε ξανά, άλλαξε υπηρεσία στις Ρυθμίσεις ή συνδέσου χωρίς τον έλεγχο.", "Nothing was connected. Try again, change the service in Settings, or connect without the check."],
  asksIp: ["Το προφίλ ζητά έλεγχο της δημόσιας IP", "The profile asks for a check of the public IP"],
  openSettings: ["Άνοιγμα ρυθμίσεων", "Open Settings"],
  paused: ["Η προστασία επιστρέφει σε {left}", "Protection is back in {left}"],
  pause: ["Παύση", "Pause"],
  pauseFor: ["{n} λεπτά", "{n} minutes"],
  pauseHint: ["Η κίνηση θα βγαίνει χωρίς VPN", "Traffic will leave without the VPN"],
  pausedText: ["Μπορείς να τη συνεχίσεις νωρίτερα.", "You can continue it earlier."],
  elapsed: ["{time}", "{time}"],
  close: ["Κλείσιμο μηνύματος", "Dismiss"],
  openFilters: ["Άνοιγμα φίλτρων", "Open Filters"],
});

/** Reasons that mean "the server did not answer". */
const NO_ANSWER = new Set(["TIMEOUT", "NO_HANDSHAKE", "NO_HANDSHAKE_ON_WIFI", "TUNNEL_LOST", "TUNNEL_SILENT"]);

/** With these a block ends without anybody: the service keeps looking for the exit behind it. "Lost" says so in its own text. */
const COMES_BACK = new Set(["TIMEOUT", "NO_HANDSHAKE", "NO_HANDSHAKE_ON_WIFI"]);

/** After this long without a result the panel says so, with a code. */
const SLOW_MS = 30_000;

/** Something on this computer did it, and not the exit. The service makes it again, and another exit would not help. */
const TAKEN = new Set(["TUNNEL_CHANGED", "TUNNEL_DOWN", "ROUTE_MISSING"]);

/** The person has not chosen yet who answers what the filters let through. */
const lacksProvider = ({ safeParams }: Pick<ApiError, "safeParams">): boolean => {
  const missing = safeParams?.["missing"];
  return Array.isArray(missing) && missing.includes("dns-provider");
};

const waitText = (action: ActionId): "cancelling" | "sending" => (action === "cancel" ? "cancelling" : "sending");

export function ConnectionPanel(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const panel = usePanel();
  const { link, snapshot } = useAgent((s) => ({ link: s.link, snapshot: s.snapshot }));
  const operation = useAgent(newestOperation)?.operationId;
  const now = useProofClock();
  const pending = usePending(CONNECTION);
  const cancelling = usePending("cancel");
  const linking = usePending("link");
  const root = useRef<HTMLElement>(null);
  useKeptFocus(root, ".panel__main");
  const busy = panel.main.action === "cancel" ? cancelling : panel.main.action === "retry-link" ? linking : pending;

  // One more action fits beside the main one. Two names of exits, a running step, the long word for "continue" or the advice for the first exit leave no room for it.
  const below = panel.others.length > 1 || (["change", "paused", "moving", "empty"].includes(panel.kind) && panel.others.length > 0);
  const other = (action: ActionId): ReactElement => (
    <Button key={action} variant="quiet" className="panel__other" waiting={pending} onClick={() => void perform(app, action, panel)}>
      {action === "enable-filters" ? t("localFilters") : actionLabel(action, lang)}
    </Button>
  );

  // Without the proof the map shows no exit in use. The line of facts names it, with a warning.
  const unproven = useAgent((state) => (state.snapshot && isUpUnproven(state.snapshot) ? (state.exits.data?.find((exit) => exit.exitId === state.snapshot!.activeExitId) ?? null) : null));
  return (
    <section ref={root} className="panel" aria-label={t("panel")} data-kind={panel.kind} data-operation={operation} data-testid="panel">
      <Notice panel={panel} />
      <div className="panel__top">
        <ProfileButton panel={panel} />
        <Destination panel={panel} />
        <div className="panel__actions">
          <Button
            size="l"
            className="panel__main"
            data-testid="main-action"
            variant={["disconnect", "disable-filters", "cancel", "wait"].includes(panel.main.action) ? "secondary" : "primary"}
            waiting={!panel.main.enabled}
            pending={busy ? t(waitText(panel.main.action)) : null}
            onClick={() => void perform(app, panel.main.action, panel)}
          >
            {actionLabel(panel.main.action, lang)}
          </Button>
          {panel.canPause ? <PauseMenu /> : null}
          {below ? null : panel.others.map(other)}
        </div>
      </div>
      <div className="panel__bottom">
        <div className="panel__facts">
          <dl className="facts">
            {factsOf({ link, snapshot }, panel.active ?? unproven, now, lang).map((fact) => (
              <div key={fact.id} className="facts__item" data-testid={`fact-${fact.id}`} data-tone={fact.tone}>
                <dt>{fact.label}</dt>
                <dd>
                  <StatusIcon tone={fact.tone} size={14} />
                  <span title={fact.value}>{fact.value}</span>
                </dd>
              </div>
            ))}
          </dl>
          <SpeedButton />
        </div>
        {below ? <div className="panel__others">{panel.others.map(other)}</div> : null}
      </div>
    </section>
  );
}

/** The way to the speed test. It only opens the page: a test uses data, so it starts there and with a press of its own. */
function SpeedButton(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const testing = useAgent((s) => runningTest(s) !== null);
  const comparing = useUi((s) => s.compare?.state === "running");
  const running = testing || comparing;
  return <IconButton className="panel__speed" label={t(running ? "speedRuns" : "speed")} side="top" data-running={running || undefined} icon={<ArrowDownUp size={18} aria-hidden="true" />} onClick={() => go(app, "metrics")} />;
}

function ProfileButton({ panel }: { panel: Panel }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const data = useAgent((s) => s.profiles.data);
  const known = data !== null;
  const profiles = data ?? [];
  const locked = panel.kind === "moving" || panel.kind === "permission";
  return (
    <Menu
      align="start"
      side="top"
      items={[
        ...profiles.map((profile) => ({
          id: profile.profileId,
          label: profile.displayName,
          hint: profile.managed ? `${routeText(profile.routingMode, lang)} · ${t("managed")}` : routeText(profile.routingMode, lang),
          ...(profile.managed ? { icon: <Lock size={16} aria-hidden="true" /> } : {}),
          current: profile.profileId === panel.profile?.profileId,
          onSelect: () => app.ui.set({ profileId: profile.profileId }),
        })),
        { id: "manage", label: t("manage"), icon: <Settings2 size={16} aria-hidden="true" />, onSelect: () => go(app, "profiles") },
      ]}
      trigger={(props) => (
        <button type="button" className="panel__pick" disabled={locked} {...props}>
          <span className="panel__label">{t("profile")}</span>
          <span className="panel__name">
            <span title={panel.profile?.displayName}>{panel.profile?.displayName ?? (known ? t("noProfile") : "…")}</span>
            <ChevronsUpDown size={16} aria-hidden="true" />
          </span>
          <span className="panel__sub">{panel.profile ? routeText(panel.profile.routingMode, lang) : "\u00a0"}</span>
        </button>
      )}
    />
  );
}

function placeOf(locationId: string | null, lang: Lang): string | null {
  const place = geoIndex.place(locationId) ?? geoIndex.countryOf(locationId);
  if (!place) return null;
  const country = geoIndex.countryOf(locationId);
  return country && country.id !== place.id ? `${placeName(place, lang)}, ${placeName(country, lang)}` : placeName(place, lang);
}

function Destination({ panel }: { panel: Panel }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const picked = useUi((s) => s.exitId);
  const last = useAgent((s) => s.last?.exitId ?? null);
  const box = (label: string, name: string, sub: string | null): ReactElement => (
    <div className="panel__place">
      <span className="panel__label">{label}</span>
      <span className="panel__name" title={name}>
        <span>{name}</span>
      </span>
      <span className="panel__sub">{sub ?? "\u00a0"}</span>
    </div>
  );
  const wayText = (profile: Panel["profile"]): string | null => (profile?.routingMode === "HOME_GATEWAY" ? t("viaHome") : profile?.routingMode === "GATEWAY_EXIT" ? t("viaExit") : null);
  if (panel.operation && (panel.kind === "moving" || panel.kind === "permission")) return <Progress operation={panel.operation} towards={panel.towards} />;
  if (panel.kind === "change") {
    return (
      <dl className="panel__change" data-testid="change">
        <div>
          <dt>{t("active")}</dt>
          <dd>{panel.through ?? panel.activeProfile?.displayName ?? "…"}</dd>
        </div>
        <div>
          <dt>{t("selected")}</dt>
          <dd>{panel.chosen?.label ?? panel.gateway?.label ?? panel.profile?.displayName ?? t("pick")}</dd>
        </div>
      </dl>
    );
  }
  if (panel.kind === "active") {
    const name = panel.through ?? panel.activeProfile?.displayName;
    if (name) return box(t("active"), name, panel.active ? placeOf(panel.active.locationId, lang) : wayText(panel.activeProfile));
  }
  if (panel.kind === "filters") return box(t("exit"), t("filtersOnly"), t("filtersText"));
  if (panel.kind === "empty") return box(t("exit"), t("noExit"), t("noExitText"));
  if (panel.gateway && !panel.chosen) {
    const { label, gap } = panel.gateway;
    return box(t("gateway"), label ?? (gap === "unread" ? "…" : t(gap === "other" ? "otherGateway" : "noGateway")), gap ? null : wayText(panel.profile));
  }
  if (panel.chosen) {
    const label = picked || panel.place ? "chosen" : panel.chosen.exitId === panel.profile?.preferredExitId ? "preferred" : panel.chosen.exitId === last ? "last" : panel.chosen.rank === 1 ? "recommended" : "exit";
    return box(t(label), panel.chosen.label, placeOf(panel.chosen.locationId, lang));
  }
  if (panel.kind !== "choose") return box(t("exit"), "…", null);
  if (!panel.place) return box(t("exit"), t("pick"), t("pickText"));
  const { id, exits, missing } = panel.place;
  return box(t("place"), placeOf(id, lang) ?? "…", exits === 0 ? t("noneHere") : missing.length ? t("noneFits") : t("pickHere", { n: exits }));
}

/** The real step and the real time. There is no percentage, because nobody can compute one. */
function Progress({ operation, towards }: { operation: Operation; towards: string | null }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  useTicker(true);
  return (
    <div className="panel__place" role="status" aria-atomic="false">
      <span className="panel__label cv-num" aria-hidden="true">
        <Clock size={12} aria-hidden="true" /> {formatDuration(clock().now() - Date.parse(operation.startedAt))}
      </span>
      <span className="panel__name" data-testid="stage">
        <span>{stageName(operation.stage, lang)}</span>
      </span>
      <span className="panel__sub">{towards ? t("to", { exit: towards }) : "\u00a0"}</span>
    </div>
  );
}

function Notice({ panel }: { panel: Panel }): ReactElement | null {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const failure = useFailure(CONNECTION);
  const noProfile = useFailure(FIRST_PROFILES);
  const snapshot = useAgent((s) => s.snapshot);
  const denied = useAgent((s) => s.link === "denied");
  const unread = useAgent((s) => (s.gateway.data === null ? s.gateway.error : null));
  const { operation } = panel;
  const limit = useLimit(failure);
  const finding = snapshot && findingOf(snapshot);
  /** What helps now. What exactly was found comes first, because the reason of the state only says what is missing. */
  const advice = (code: string): string => {
    if (finding && !NO_ANSWER.has(finding)) {
      const { title, next } = reasonText(finding, lang);
      return `${title}. ${next || (TAKEN.has(finding) ? t("taken") : reasonText(code, lang).next)}`;
    }
    return silent(code) ?? (TAKEN.has(code) ? t("taken") : reasonText(code, lang).next);
  };
  // Only when the exit itself is silent. A refused permission has another reason.
  const silent = (code: string | null | undefined): string | null => (code && NO_ANSWER.has(code) && panel.chosen && neverAnswered(panel.chosen) ? confirmHint(lang) : null);
  const moving = panel.kind === "moving" || panel.kind === "permission";
  useTicker(moving || panel.kind === "paused");
  if (denied) return <AccessNeeded />;
  if (failure) {
    const text = limit?.text ?? errorText(failure, lang);
    return (
      <Alert
        tone="bad"
        live="alert"
        title={text.title}
        actions={
          <>
            {limit ? <OpenProfile panel={panel} /> : null}
            {lacksProvider(failure) ? (
              <Button
                onClick={() => {
                  app.actions.forget(CONNECTION);
                  go(app, "filters");
                }}
              >
                {t("openFilters")}
              </Button>
            ) : null}
            <Button variant="quiet" icon={<X size={16} aria-hidden="true" />} onClick={() => app.actions.forget(CONNECTION)}>
              {t("close")}
            </Button>
          </>
        }
      >
        {silent(failure.reasonCode) ?? text.next}
      </Alert>
    );
  }
  // Nothing connects without a profile, so this comes before what the panel says about exits.
  if (noProfile) {
    const text = errorText(noProfile, lang);
    return (
      <Alert tone="bad" live="alert" title={text.title} actions={<Button onClick={() => app.actions.forget(FIRST_PROFILES)}>{t("again")}</Button>}>
        {text.next}
      </Alert>
    );
  }
  if (panel.kind === "permission") {
    return (
      <Alert tone="wait" live="status" title={t("permission")}>
        {t("permissionText")}
      </Alert>
    );
  }
  // Putting the network back on request has its own page, which says what it does.
  if (snapshot?.state === "RECOVERING" && panel.main.action === "disconnect") {
    return (
      <Alert tone="wait" live="status" title={t("recovering")}>
        {t(panel.strict ? "recoveringStrict" : "recoveringOpen")}
      </Alert>
    );
  }
  if (operation && moving && clock().now() - Date.parse(operation.startedAt) > SLOW_MS) {
    return (
      <Alert tone="wait" live="status" title={t("slow")}>
        {silent("TIMEOUT") ?? t("slowText")}
      </Alert>
    );
  }
  if (panel.kind === "blocked" && snapshot) {
    const proof = lastProof(snapshot);
    return (
      <Alert tone="bad" live="alert" title={t("blocked")}>
        <p>
          {t(COMES_BACK.has(snapshot.reasonCode ?? "") ? "blockedWaits" : "blockedText")} {proof ? t("lastProof", { time: formatClock(proof, lang) }) : t("noProof")} {snapshot.reasonCode ? advice(snapshot.reasonCode) : null} <Explain />
        </p>
      </Alert>
    );
  }
  if (snapshot && (panel.kind === "unsure" || (snapshot.state === "DEGRADED" && panel.kind === "active"))) {
    const reason = snapshot.reasonCode ? reasonText(snapshot.reasonCode, lang) : null;
    const missing = missingText(snapshot, lang);
    // The strip above already names the missing part of a limited protection.
    const names = panel.kind === "unsure" ? missing : null;
    const bad = panel.kind === "unsure" && !isUpUnproven(snapshot);
    if (reason || names) {
      return (
        <Alert tone={bad ? "bad" : "wait"} {...(panel.kind === "unsure" ? { icon: <ShieldQuestion size={18} aria-hidden="true" /> } : {})} title={reason ? reason.title : names}>
          <p>
            {snapshot.missing?.length ? lackText(snapshot.missing, lang) : snapshot.reasonCode ? advice(snapshot.reasonCode) : null} {reason ? names : null} <Explain />
          </p>
        </Alert>
      );
    }
  }
  if (panel.kind === "paused" && snapshot?.pausedUntil) {
    return (
      <Alert tone="wait" title={<span className="cv-num">{t("paused", { left: formatDuration(endOf(snapshot.pausedUntil) - clock().now()) })}</span>}>
        {t("pausedText")}
      </Alert>
    );
  }
  if (panel.gone) {
    return (
      <Alert
        tone="wait"
        live="alert"
        title={t("gone")}
        actions={
          <Button variant="quiet" icon={<X size={16} aria-hidden="true" />} onClick={() => app.ui.set({ exitId: null, placeId: null })}>
            {t("close")}
          </Button>
        }
      >
        {t("goneText")}
      </Alert>
    );
  }
  if (panel.gateway?.gap && !panel.chosen && ["gateway", "ready", "change"].includes(panel.kind)) {
    if (panel.gateway.gap !== "unread") {
      const text = gapText(panel.gateway.gap, lang);
      return (
        <Alert tone="wait" title={text.title}>
          {text.next} {t("orOther")}
        </Alert>
      );
    }
    if (unread) {
      return (
        <Alert tone="wait" title={t("gatewayUnread")} actions={<Button onClick={() => reload(app, "gateway")}>{t("again")}</Button>}>
          {errorText(unread, lang).title}
        </Alert>
      );
    }
  }
  if (panel.lacks.length && (!panel.main.enabled || panel.kind === "choose")) {
    const onlyIp = panel.lacks.every((one) => one === NO_VERIFIER);
    return (
      <Alert
        tone="wait"
        title={t(onlyIp ? "asksIp" : "noStrict")}
        actions={onlyIp ? <Button onClick={() => go(app, "settings")}>{t("openSettings")}</Button> : <OpenProfile panel={panel} />}
      >
        {lackText(panel.lacks, lang)}
      </Alert>
    );
  }
  if (panel.mismatches[0] && !panel.main.enabled) {
    return (
      <Alert tone="wait" title={t("cannot")} actions={panel.mismatches.includes("no-dns") ? <OpenProfile panel={panel} /> : undefined}>
        {panel.mismatches.map((code) => mismatchText(code, lang)).join(" ")}
      </Alert>
    );
  }
  if (panel.place?.missing.length && !panel.chosen && (panel.kind === "choose" || panel.kind === "change")) {
    return (
      <Alert tone="wait" live="status" title={t("unfit", { profile: panel.profile?.displayName ?? "" })}>
        {panel.place.missing.map((code) => mismatchText(code, lang)).join(" ")} {t("unfitText")}
      </Alert>
    );
  }
  // An attempt that ended badly while nothing is on. The state itself is calm again.
  const last = snapshot?.operation;
  // The words for this reason speak of a connection that stays, and here there is none.
  const unverified = panel.others.includes("connect-unverified");
  if (last?.result === "error" && last.reasonCode && (snapshot?.reasonCode !== last.reasonCode || unverified) && (panel.kind === "ready" || panel.kind === "filters" || panel.kind === "choose" || panel.kind === "empty")) {
    const text = reasonText(last.reasonCode, lang);
    return (
      <Alert tone="bad" title={text.title} actions={last.reasonCode === "GATEWAY_OTHER_ROUTE" ? <OpenProfile panel={panel} /> : undefined}>
        {unverified ? t("noAddress") : (silent(last.reasonCode) ?? text.next)}
      </Alert>
    );
  }
  // Said before somebody presses a button that the service would refuse.
  if (snapshot?.controlledBy === "other") {
    const text = reasonText("CONTROLLED_BY_OTHER", lang);
    return (
      <Alert tone="neutral" title={text.title}>
        {text.next}
      </Alert>
    );
  }
  return null;
}

function OpenProfile({ panel }: { panel: Panel }): ReactElement {
  const app = useApp();
  const t = useText(T);
  return (
    <Button
      onClick={() => {
        app.ui.set({ profileId: panel.profile?.profileId ?? null });
        go(app, "profiles");
      }}
    >
      {t("openProfile")}
    </Button>
  );
}

/** Opens the details with the explanation. It stands in the last line of the text, because one more line would cover the tools of the map in the smallest window. */
function Explain(): ReactElement {
  const app = useApp();
  const t = useText(T);
  return (
    <button type="button" className="text-button" onClick={() => app.ui.set({ details: true, explain: true })}>
      {t("explain")}
    </button>
  );
}

function PauseMenu(): ReactElement {
  const app = useApp();
  const t = useText(T);
  return (
    <Menu
      side="top"
      items={([5, 15, 30] as const).map((minutes) => ({ id: String(minutes), label: t("pauseFor", { n: minutes }), hint: t("pauseHint"), onSelect: () => void pause(app, minutes) }))}
      trigger={(props) => (
        <Button size="l" variant="quiet" className="panel__other" icon={<Pause size={16} aria-hidden="true" />} {...props}>
          {t("pause")}
        </Button>
      )}
    />
  );
}

