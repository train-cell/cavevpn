import { useCallback, useEffect, useId, useState, type ReactElement, type ReactNode } from "react";
import { ArrowRight, Copy } from "lucide-react";
import type { ApiError, ChangePreview, RequestOf } from "@cavevpn/contracts";
import { Alert, Badge, Button, IconButton, Modal, Skeleton, errorText, useToast, type Lang } from "@cavevpn/ui";
import { reload, useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { clock, useTicker } from "../lib/clock";
import { formatAge, formatTime } from "../lib/format";
import { say, texts } from "../lib/text";
import type { ListName, Lists } from "../state/agent";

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
  devicesUnknown: ["Δεν είναι γνωστό πόσες συσκευές επηρεάζονται.", "It is not known how many devices are affected."],
  confirms: ["Μετά την εφαρμογή θα σου ζητηθεί επιβεβαίωση. Αν χάσεις την πρόσβαση ή κλείσει η εφαρμογή, η υπηρεσία επιστρέφει μόνη της στις προηγούμενες ρυθμίσεις.", "After you apply, you will be asked to confirm. If you lose access or the app closes, the service goes back to the earlier settings by itself."],
  same: ["Δεν υπάρχει διαφορά από ό,τι ισχύει τώρα.", "There is no difference from what is on now."],
  until: ["Ο έλεγχος ισχύει έως τις {time}.", "This review is valid until {time}."],
  expired: ["Ο έλεγχος έληξε. Κάνε νέο πριν από την εφαρμογή.", "The review has expired. Make a new one before you apply."],
  applied: ["Η αλλαγή στάλθηκε στην υπηρεσία.", "The change was sent to the service."],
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
  const text = errorText(error, useLang());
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

const P = texts({
  displayName: ["Όνομα", "Name"],
  routingMode: ["Διαδρομή", "Route"],
  dnsPolicy: ["DNS", "DNS"],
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
  rule: ["Κανόνας", "Rule"],
  source: ["Από", "From"],
  destination: ["Προς", "To"],
  service: ["Υπηρεσία", "Service"],
  action: ["Ενέργεια", "Action"],
  minutes: ["Διάρκεια σε λεπτά", "Duration in minutes"],
  reason: ["Αιτιολογία", "Reason"],
  label: ["Όνομα", "Name"],
  true: ["Ναι", "Yes"],
  false: ["Όχι", "No"],
  none: ["Κανένα", "None"],
  enabled: ["Ενεργό", "On"],
  disabled: ["Ανενεργό", "Off"],
  LOCAL_FILTER: ["Μόνο φίλτρα", "Filters only"],
  DIRECT: ["Απευθείας στην έξοδο", "Straight to the exit"],
  HOME_GATEWAY: ["Μέσω της πύλης", "Through the gateway"],
  GATEWAY_EXIT: ["Πύλη και μετά έξοδος", "Gateway, then exit"],
  gateway: ["Της πύλης", "Of the gateway"],
  "local-filter": ["Τοπικά φίλτρα", "Local filters"],
  tunnel: ["Της εξόδου, μέσα στη σήραγγα", "Of the exit, inside the tunnel"],
  strict: ["Αποκλεισμός του Internet", "Block the Internet"],
  manual: ["Ερώτηση σε εμένα", "Ask me"],
  movie: ["Ταινία", "Movie"],
  combined: ["Συνδυασμένη προστασία", "Combined protection"],
  allow: ["Επιτρέπεται", "Allow"],
  block: ["Αποκλείεται", "Block"],
  // Warnings of a preview
  LAN_ACCESS_OPENED: ["Οι συσκευές του τοπικού δικτύου θα έχουν πρόσβαση σε αυτόν τον υπολογιστή.", "Devices on the local network will reach this computer."],
  TRAFFIC_INTERRUPTED: ["Η σύνδεση θα διακοπεί για λίγα δευτερόλεπτα.", "The connection will stop for a few seconds."],
  PROTECTION_REDUCED: ["Η αλλαγή μειώνει την προστασία που ισχύει τώρα.", "The change lowers the protection that is on now."],
  warning: ["Η υπηρεσία σημείωσε: {code}", "The service noted: {code}"],
});

/** Turns a value of a preview into words. IDs of exits become their names. */
function valueText(value: string | null, names: ReadonlyMap<string, string>, lang: Lang): string {
  const t = say(P, lang);
  if (value === null || value === "" || value === "[]") return t("none");
  const parts = value.replace(/^\[|\]$/g, "").split(",").map((part) => part.trim().replace(/^"|"$/g, ""));
  return parts.map((part) => names.get(part) ?? (Object.hasOwn(P, part) ? t(part as keyof typeof P) : part)).join(", ");
}
function pathText(path: string, lang: Lang): string {
  const last = path.split(/[./]/).filter((p) => p !== "enabled").at(-1) ?? path;
  return Object.hasOwn(P, last) ? say(P, lang)(last as keyof typeof P) : path;
}

export function Diff({ preview }: { preview: ChangePreview }): ReactElement {
  const t = useText(T);
  const p = useText(P);
  const lang = useLang();
  const exits = useAgent((s) => s.exits.data);
  const names = new Map((exits ?? []).map((exit) => [exit.exitId, exit.label]));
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
                {valueText(line.before, names, lang)}
              </p>
              <p>
                <small>
                  <ArrowRight size={12} aria-hidden="true" /> {t("after")}
                </small>
                {valueText(line.after, names, lang)}
              </p>
            </div>
          </li>
        ))}
      </ul>
      {preview.warnings.map((code) => (
        <Alert key={code} tone="wait" title={Object.hasOwn(P, code) ? p(code as keyof typeof P) : p("warning", { code })} />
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

/** The dialog between "check" and "apply". */
export function ReviewDialog({ change, onApplied }: { change: PolicyChange; onApplied?: () => void }): ReactElement | null {
  const t = useText(T);
  const lang = useLang();
  const toast = useToast();
  const { preview } = change;
  useTicker(preview !== null, 5000);
  if (!preview) return null;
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
            disabled={expired || preview.lines.length === 0}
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
        <Diff preview={preview} />
        <p className="cv-muted cv-num">{expired ? t("expired") : t("until", { time: formatTime(preview.expiresAt, lang) })}</p>
        {change.failure ? <Problem error={change.failure} /> : null}
      </div>
    </Modal>
  );
}

const C = texts({
  copy: ["Αντιγραφή εντολής", "Copy command"],
  copied: ["Η εντολή αντιγράφηκε.", "The command was copied."],
  notCopied: ["Η αντιγραφή δεν έγινε. Επίλεξε το κείμενο και αντέγραψέ το.", "Nothing was copied. Select the text and copy it."],
});

/** A command for a terminal. It reaches the clipboard only when the person presses the button. */
export function CommandLine({ text }: { text: string }): ReactElement {
  const t = useText(C);
  const toast = useToast();
  return (
    <div className="command">
      <code>{text}</code>
      <IconButton label={t("copy")} icon={<Copy size={18} aria-hidden="true" />} onClick={() => void navigator.clipboard.writeText(text).then(() => toast(t("copied")), () => toast(t("notCopied")))} />
    </div>
  );
}
