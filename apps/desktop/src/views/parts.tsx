import { useCallback, useEffect, useId, useState, type ReactElement, type ReactNode } from "react";
import { ArrowRight, Copy } from "lucide-react";
import type { ApiError, ChangePreview, Exit, Profile, RequestOf } from "@cavevpn/contracts";
import { Alert, Badge, Button, IconButton, Modal, Skeleton, errorText, lackText, reasonText, useToast, type Lang, type ReasonText } from "@cavevpn/ui";
import { reload, useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { clock, useTicker } from "../lib/clock";
import { formatAge, formatTime } from "../lib/format";
import { isRecord } from "../lib/keep";
import { say, texts } from "../lib/text";
import type { ListName, Lists } from "../state/agent";
import { ruleText } from "../state/lanRules";

const T = texts({
  loading: ["Φόρτωση", "Loading"],
  again: ["Δοκιμή ξανά", "Try again"],
  stale: ["Αυτά ίσχυαν {age}", "This is from {age}"],
  offline: ["Χωρίς σύνδεση με την υπηρεσία. Μπορείς να διαβάσεις, όχι να αλλάξεις.", "No link to the service. You can read, not change."],
  denied: ["Αυτός ο λογαριασμός δεν έχει ακόμη πρόσβαση στο Cave VPN", "This account may not use Cave VPN yet"],
  runOnce: ["Εκτέλεσε μία φορά αυτή τη γραμμή σε τερματικό.", "Run this line in a terminal, once."],
  askAdmin: ["Ζήτησε από όποιον διαχειρίζεται τον υπολογιστή να σου δώσει πρόσβαση.", "Ask whoever manages this computer to give you access."],
  byItself: ["Μετά η εφαρμογή συνδέεται μόνη της. Εδώ δεν χρειάζεται να κάνεις κάτι άλλο.", "The app then connects by itself. Nothing else has to be done here."],
  noAccess: ["Θα φανεί μόλις αποκτήσεις πρόσβαση.", "This appears once you have access."],
  review: ["Έλεγχος αλλαγής", "Review the change"],
  close: ["Κλείσιμο", "Close"],
  apply: ["Εφαρμογή", "Apply"],
  applying: ["Εφαρμογή…", "Applying…"],
  cancel: ["Ακύρωση", "Cancel"],
  before: ["Πριν", "Before"],
  after: ["Μετά", "After"],
  "reduces-protection": ["Μειώνει την προστασία", "Lowers protection"],
  "interrupts-traffic": ["Διακόπτει για λίγο την κίνηση", "Interrupts traffic for a moment"],
  devices: ["Επηρεάζει {n} {n|συσκευή|συσκευές}.", "It affects {n} {n|device|devices}."],
  others: ["όχι τα ίδια με πριν", "not the same as before"],
  devicesUnknown: ["Δεν είναι γνωστό πόσες συσκευές επηρεάζονται.", "It is not known how many devices are affected."],
  confirms: ["Μετά την εφαρμογή θα σου ζητηθεί επιβεβαίωση. Αν χάσεις την πρόσβαση ή κλείσει η εφαρμογή, η υπηρεσία επιστρέφει μόνη της στις προηγούμενες ρυθμίσεις.", "After you apply, you will be asked to confirm. If you lose access or the app closes, the service goes back to the earlier settings by itself."],
  same: ["Δεν υπάρχει διαφορά από ό,τι ισχύει τώρα.", "There is no difference from what is on now."],
  until: ["Ο έλεγχος ισχύει έως τις {time}.", "This review is valid until {time}."],
  expired: ["Ο έλεγχος έληξε. Κάνε νέο πριν από την εφαρμογή.", "The review has expired. Make a new one before you apply."],
  applied: ["Η αλλαγή στάλθηκε στην υπηρεσία.", "The change was sent to the service."],
  here: ["Σε αυτό το δίκτυο", "On this network"],
  lacks: ["Αυτό το προφίλ δεν μπορεί να συνδεθεί ακόμη", "This profile cannot connect yet"],
});

/** A list from the agent in every state it can be in. */
export function Loaded<N extends ListName>({ name, children, rows }: { name: N; rows?: number; children: (data: NonNullable<Lists[N]["data"]>) => ReactNode }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const denied = useAgent((s) => s.link === "denied");
  const list = useAgent((s) => s[name]) as Lists[N];
  useEffect(() => {
    if (ready) reload(app, name);
  }, [app, name, ready]);
  const data = list.data as NonNullable<Lists[N]["data"]> | null;
  if (data === null) {
    // The top of the page says why and what to do. A page has several lists, and one notice is enough.
    if (denied) return <p className="cv-muted">{t("noAccess")}</p>;
    if (list.error || !ready) return <Problem error={list.error ?? NO_SERVICE} onRetry={() => void (ready ? app.agent.load(name) : app.actions.run("link", () => app.agent.resync()))} />;
    return <Skeleton label={t("loading")} {...(rows ? { rows } : {})} />;
  }
  return (
    <>
      {!ready || list.error ? (
        <Alert tone="neutral" title={list.at ? t("stale", { age: formatAge(new Date(list.at).toISOString(), clock().now(), lang) }) : t("offline")} actions={<Button onClick={() => void app.actions.run("link", () => app.agent.resync())}>{t("again")}</Button>}>
          {ready && list.error ? errorText(list.error, lang).title : t("offline")}
        </Alert>
      ) : null}
      {children(data)}
    </>
  );
}

/**
 * The service runs, and this account may not use it. The line comes from the
 * computer and is shown as it came: the app never makes up a command.
 */
export function AccessNeeded(): ReactElement | null {
  const t = useText(T);
  const denied = useAgent((s) => s.link === "denied");
  const command = useAgent((s) => s.accessCommand);
  if (!denied) return null;
  return (
    <Alert tone="wait" live="status" title={t("denied")} className="access">
      <p>{t(command ? "runOnce" : "askAdmin")}</p>
      {command ? <CommandLine text={command} /> : null}
      <p>{t("byItself")}</p>
    </Alert>
  );
}

export const NO_SERVICE = { reasonCode: "AGENT_UNREACHABLE" } as const;

export function Problem({ error, onRetry, children }: { error: Pick<ApiError, "reasonCode" | "safeParams">; onRetry?: () => void; children?: ReactNode }): ReactElement {
  const t = useText(T);
  const own = errorText(error, useLang());
  const text = useLimit(error)?.text ?? own;
  return (
    <Alert tone="bad" live="alert" title={text.title} actions={onRetry ? <Button onClick={onRetry}>{t("again")}</Button> : undefined}>
      {text.next}
      {children}
    </Alert>
  );
}

/** Shows the last problem of a named action and nothing when there is none. */
export function FailureOf({ name }: { name: string }): ReactElement | null {
  const failure = useFailure(name);
  return failure ? <Problem error={failure} /> : null;
}

export function Group({ title, text, actions, wide = false, children }: { title: string; text?: ReactNode; actions?: ReactNode; /** For tables, which need the whole line. */ wide?: boolean; children: ReactNode }): ReactElement {
  const id = useId();
  return (
    <section className={wide ? "group group--wide" : "group"} aria-labelledby={id}>
      <div className="row row--between">
        <div className="group__head">
          <h2 id={id}>{title}</h2>
          {text ? <p>{text}</p> : null}
        </div>
        {actions}
      </div>
      <div className="group__body">{children}</div>
    </section>
  );
}

const L = texts({
  title: ["Ο διαχειριστής ζητά περισσότερη προστασία", "The administrator asks for more protection"],
  where: ["Το εμπόδιο είναι στο πεδίο «{field}» αυτού του προφίλ. Άλλαξέ το ή χρησιμοποίησε το προφίλ του διαχειριστή.", "The setting in the way is “{field}” of this profile. Change it, or use the profile of the administrator."],
  whereAndWhat: ["Το εμπόδιο είναι στο πεδίο «{field}» αυτού του προφίλ. Στο προφίλ του διαχειριστή «{name}» είναι «{value}». Διάλεξε το ίδιο ή χρησιμοποίησε εκείνο το προφίλ.", "The setting in the way is “{field}” of this profile. In the administrator's profile “{name}” it is “{value}”. Choose the same, or use that profile."],
});

/** The words of the form, so that a difference and a refusal can be found there. */
const P = texts({
  displayName: ["Όνομα", "Name"],
  routingMode: ["Διαδρομή", "Route"],
  dnsPolicy: ["Ποιος απαντά στα ερωτήματα DNS", "Who answers DNS queries"],
  failureMode: ["Αν χαθεί η προστασία", "If protection is lost"],
  preferredExitId: ["Προτιμώμενη έξοδος", "Preferred exit"],
  allowedExitIds: ["Επιτρεπόμενες έξοδοι", "Allowed exits"],
  lanAccess: ["Πρόσβαση στο τοπικό δίκτυο", "Access to the local network"],
  preset: ["Τύπος προφίλ", "Profile type"],
  blockWithoutExitIp: ["Αποκλεισμός χωρίς επιβεβαιωμένη IP", "Block without a confirmed IP"],
  gatewayId: ["Πύλη", "Gateway"],
  onLogin: ["Σύνδεση στην είσοδο", "Connect at login"],
  onUntrustedWifi: ["Σύνδεση σε άγνωστο Wi-Fi", "Connect on unknown Wi-Fi"],
  trustedNetworkIds: ["Δίκτυα που εμπιστεύεσαι", "Networks you trust"],
  onlyOnAcPower: ["Μόνο με ρεύμα", "Only on mains power"],
  ads: ["Διαφημίσεις", "Ads"],
  trackers: ["Ιχνηλάτες", "Trackers"],
  phishing: ["Phishing", "Phishing"],
  malware: ["Κακόβουλα domains", "Malicious domains"],
  personal: ["Δικοί σου κανόνες", "Your own rules"],
  resolverId: ["Πάροχος DNS", "DNS provider"],
  resolver: ["Πάροχος DNS", "DNS provider"],
  rules: ["Κανόνας", "Rule"],
  source: ["Από", "From"],
  destination: ["Προς", "To"],
  service: ["Υπηρεσία", "Service"],
  action: ["Ενέργεια", "Action"],
  minutes: ["Διάρκεια σε λεπτά", "Duration in minutes"],
  reason: ["Αιτιολογία", "Reason"],
  label: ["Όνομα", "Name"],
  on: ["Ενεργό", "On"],
  off: ["Ανενεργό", "Off"],
  none: ["Κανένα", "None"],
  LOCAL_FILTER: ["Μόνο φίλτρα", "Filters only"],
  DIRECT: ["Απευθείας στην έξοδο", "Straight to the exit"],
  HOME_GATEWAY: ["Μέσω της πύλης", "Through the gateway"],
  GATEWAY_EXIT: ["Πύλη και μετά έξοδος", "Gateway, then exit"],
  gateway: ["Η πύλη του σπιτιού", "The home gateway"],
  "local-filter": ["Τα τοπικά φίλτρα", "The local filters"],
  tunnel: ["Η έξοδος, μέσα στη σήραγγα", "The exit, inside the tunnel"],
  strict: ["Αποκλεισμός", "Block"],
  manual: ["Απόφαση δική μου", "I decide"],
  movie: ["Ταινία", "Movie"],
  combined: ["Συνδυασμένη προστασία", "Combined protection"],
  allow: ["Επιτρέπεται", "Allow"],
  block: ["Αποκλείεται", "Block"],
});

/** Names that a person gave. A profile called "movie" keeps its name. */
const NAMES = ["displayName", "preferredExitId", "allowedExitIds", "resolver", "gatewayId"];
/** Turns a value of a preview into words. */
function valueText(path: string, value: string | null, lang: Lang): string {
  const t = say(P, lang);
  if (value === null || value === "") return t("none");
  if (path === "rules") return ruleText(value, lang);
  return !NAMES.includes(path) && Object.hasOwn(P, value) ? t(value as keyof typeof P) : value;
}
export function pathText(path: string, lang: Lang): string {
  const last = path.split(".").at(-1)!;
  return Object.hasOwn(P, last) ? say(P, lang)(last as keyof typeof P) : path;
}

/** What a field of a profile is set to, in words. Null for a field that this app does not know. */
function profileValue(profile: Profile, path: string, exits: readonly Exit[], lang: Lang): string | null {
  const value = path.split(".").reduce<unknown>((part, key) => (isRecord(part) ? part[key] : undefined), profile);
  const label = (id: string): string => exits.find((exit) => exit.exitId === id)?.label ?? "…";
  if (typeof value === "boolean") return valueText(path, value ? "on" : "off", lang);
  if (path === "allowedExitIds" && Array.isArray(value)) return value.length ? value.map((id) => label(String(id))).join(", ") : null;
  if (typeof value !== "string") return null;
  return path === "preferredExitId" ? label(value) : valueText(path, value, lang);
}

export interface Limit {
  /** The field that is in the way, as the profile calls it. */
  field: string;
  /** What the administrator has there, in words. */
  value: string | null;
  text: ReasonText;
}

/** The administrator asks for more protection than a profile has: at which field, and how much. */
export function limitOf(error: Pick<ApiError, "reasonCode" | "safeParams"> | null, profiles: readonly Profile[], exits: readonly Exit[], lang: Lang): Limit | null {
  const field = error?.reasonCode === "POLICY_MANAGED" ? error.safeParams?.["field"] : null;
  if (typeof field !== "string") return null;
  const t = say(L, lang);
  const own = profiles.find((profile) => profile.managed);
  const value = own ? profileValue(own, field, exits, lang) : null;
  const where = { field: pathText(field, lang), name: own?.displayName ?? "", value: value ?? "" };
  return { field, value, text: { title: t("title"), next: value === null ? t("where", where) : t("whereAndWhat", where) } };
}

/** The same for a component. */
export function useLimit(error: Pick<ApiError, "reasonCode" | "safeParams"> | null): Limit | null {
  const lang = useLang();
  const { profiles, exits } = useAgent((s) => ({ profiles: s.profiles.data, exits: s.exits.data }));
  return limitOf(error, profiles ?? [], exits ?? [], lang);
}

export function Diff({ preview }: { preview: ChangePreview }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const notes = preview.warnings.map((code) => ({ code, ...reasonText(code, lang) }));
  return (
    <div className="stack stack--tight">
      {preview.lines.length === 0 ? <p>{t("same")}</p> : null}
      <ul className="diff">
        {preview.lines.map((line) => (
          <li key={line.path} className="diff__line">
            <div className="row row--between">
              <strong>{pathText(line.path, lang)}</strong>
              {line.risk === "none" ? null : <Badge tone={line.risk === "reduces-protection" ? "bad" : "wait"}>{t(line.risk)}</Badge>}
            </div>
            <div className="diff__pair">
              <p>
                <small>{t("before")}</small>
                {valueText(line.path, line.before, lang)}
              </p>
              <p>
                <small>
                  <ArrowRight size={12} aria-hidden="true" /> {t("after")}
                </small>
                {valueText(line.path, line.after, lang)}
                {line.before === line.after ? ` (${t("others")})` : null}
              </p>
            </div>
          </li>
        ))}
      </ul>
      {preview.here?.notes.length ? (
        <section className="here" aria-labelledby="here-title">
          <h3 id="here-title">{t("here")}</h3>
          <ul>
            {preview.here.notes.map((code) => (
              <li key={code}>{reasonText(code, lang).title}.</li>
            ))}
          </ul>
        </section>
      ) : null}
      {preview.here?.missing?.length ? <Alert tone="wait" title={t("lacks")}>{lackText(preview.here.missing, lang)}</Alert> : null}
      {notes.map(({ code, title, next }) => (
        <Alert key={code} tone="wait" title={title}>
          {next || null}
        </Alert>
      ))}
      <p className="cv-muted">
        {preview.affectedDevices === null ? t("devicesUnknown") : t("devices", { n: preview.affectedDevices })} {preview.needsConfirmation ? t("confirms") : ""}
      </p>
    </div>
  );
}

export interface PolicyChange {
  preview: ChangePreview | null;
  checking: boolean;
  applying: boolean;
  failure: ApiError | null;
  check: (payload: RequestOf<"policy.preview">) => Promise<boolean>;
  apply: () => Promise<boolean>;
  drop: () => void;
}

/**
 * Every change of the policy goes the same way: ask the agent for a preview,
 * show it, then apply exactly that preview. A stale one is thrown away.
 */
export function usePolicyChange(name: string, applyWith?: () => Promise<boolean>): PolicyChange {
  const app = useApp();
  const [preview, setPreview] = useState<ChangePreview | null>(null);
  const checking = usePending(`${name}:check`);
  const applying = usePending(`${name}:apply`);
  const [first, second] = [useFailure(`${name}:check`), useFailure(`${name}:apply`)];
  const check = useCallback(
    async (payload: RequestOf<"policy.preview">) => {
      app.actions.forget(`${name}:apply`);
      const result = await app.actions.call(`${name}:check`, "policy.preview", payload);
      setPreview(result.ok ? result.value : null);
      return result.ok;
    },
    [app, name],
  );
  const apply = useCallback(async () => {
    if (!preview) return false;
    if (applyWith) {
      const done = await applyWith();
      if (done) setPreview(null);
      return done;
    }
    const result = await app.actions.call(`${name}:apply`, "policy.apply", { changeId: preview.changeId, draftHash: preview.draftHash });
    if (result.ok || result.error?.reasonCode === "STALE_REVISION") setPreview(null);
    return result.ok;
  }, [app, name, preview, applyWith]);
  const drop = useCallback(() => {
    setPreview(null);
    app.actions.forget(`${name}:check`, `${name}:apply`);
  }, [app, name]);
  return { preview, checking, applying, failure: second ?? first, check, apply, drop };
}

/**
 * The dialog between "check" and "apply". `also` are changes that the service
 * accepts and does not list, because only this window has the words for them.
 */
export function ReviewDialog({ change, also = [], onApplied }: { change: PolicyChange; also?: ChangePreview["lines"]; onApplied?: () => void }): ReactElement | null {
  const t = useText(T);
  const lang = useLang();
  const toast = useToast();
  const { preview } = change;
  useTicker(preview !== null, 5000);
  if (!preview) return null;
  const lines = [...preview.lines, ...also];
  const expired = Date.parse(preview.expiresAt) <= clock().now();
  return (
    <Modal
      open
      title={t("review")}
      closeLabel={t("close")}
      onClose={change.drop}
      footer={
        <>
          <Button onClick={change.drop}>{t("cancel")}</Button>
          <Button
            variant="primary"
            disabled={expired || lines.length === 0}
            pending={change.applying ? t("applying") : null}
            onClick={() =>
              void change.apply().then((ok) => {
                if (!ok) return;
                toast(t("applied"));
                onApplied?.();
              })
            }
          >
            {t("apply")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <Diff preview={{ ...preview, lines }} />
        <p className="cv-muted cv-num">{expired ? t("expired") : t("until", { time: formatTime(preview.expiresAt, lang) })}</p>
        {change.failure ? <Problem error={change.failure} /> : null}
      </div>
    </Modal>
  );
}

const C = texts({
  copy: ["Αντιγραφή εντολής", "Copy command"],
  copyKey: ["Αντιγραφή δημόσιου κλειδιού", "Copy public key"],
  copied: ["Αντιγράφηκε.", "Copied."],
  notCopied: ["Η αντιγραφή δεν έγινε. Επίλεξε το κείμενο και αντέγραψέ το.", "Nothing was copied. Select the text and copy it."],
});

/** After a refused form the keyboard goes on at the first field that needs another answer, unless the person has left meanwhile. */
export function toFirstError(form: HTMLElement): void {
  requestAnimationFrame(() => {
    const now = document.activeElement;
    // Safari gives a pressed button no focus. It is then on something around the form.
    if (!now || form.contains(now) || now.contains(form)) form.querySelector<HTMLElement>("[aria-invalid=true]")?.focus();
  });
}

/** A command for a terminal, or a public key. It reaches the clipboard only when the person presses the button. */
export function CommandLine({ text, isKey = false }: { text: string; isKey?: boolean }): ReactElement {
  const t = useText(C);
  const [told, tell] = useState<"copied" | "notCopied" | null>(null);
  // That it worked is soon old news. That it did not stays until the next try.
  useEffect(() => (told === "copied" ? clock().after(5000, () => tell(null)) : undefined), [told]);
  const copy = (): void => {
    tell(null);
    // Without a clipboard there is not even a promise.
    void (async () => navigator.clipboard.writeText(text))().then(() => tell("copied"), () => tell("notCopied"));
  };
  return (
    <div className="command">
      <code>{text}</code>
      <IconButton label={t(isKey ? "copyKey" : "copy")} icon={<Copy size={18} aria-hidden="true" />} onClick={copy} />
      {/* Here and not in a toast, because a dialog covers those, also for a screen reader. */}
      <p role="status" className={told === "notCopied" ? "command__failed" : undefined}>
        {told ? t(told) : null}
      </p>
    </div>
  );
}
