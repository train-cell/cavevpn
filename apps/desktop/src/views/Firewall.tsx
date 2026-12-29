import { useEffect, useState, type ReactElement } from "react";
import { LifeBuoy, Lock, Plus, Trash2 } from "lucide-react";
import type { ApiError, RequestOf } from "@cavevpn/contracts";
import { Badge, Button, Modal, SelectField, Table, TextField, reasonText, type Lang } from "@cavevpn/ui";
import { go, reload, useAgent, useApp, useLang, useReady, useText } from "../app";
import { clock, endOf, useEnds } from "../lib/clock";
import { formatClock, formatMoment } from "../lib/format";
import { isRecord, keep, kept } from "../lib/keep";
import { isLocalTarget } from "../lib/localTarget";
import { texts } from "../lib/text";
import { isConfirmed, type Service } from "../state/agent";
import { serviceText, targetText } from "../state/lanRules";
import { StatusIcon } from "../shell/StatusStrip";
import { Group, Loaded, Problem, ReviewDialog, usePolicyChange } from "./parts";

const T = texts({
  now: ["Τι ισχύει τώρα", "What is on now"],
  version: ["Έκδοση πολιτικής", "Policy version"],
  device: ["Εφαρμόζεται σε", "Applied on"],
  thisDevice: ["Αυτόν τον υπολογιστή", "This computer"],
  block: ["Αποκλεισμός διαρροών", "Leak block"],
  checked: ["Τελευταία επαλήθευση", "Last verified"],
  never: ["Δεν έχει επαληθευτεί", "Not verified"],
  pass: ["Επιβεβαιωμένος", "Confirmed"],
  fail: ["Απέτυχε ο έλεγχος", "The check failed"],
  pending: ["Σε έλεγχο", "Checking"],
  unknown: ["Άγνωστο", "Unknown"],
  off: ["Ανενεργός", "Off"],
  unsupported: ["Δεν υποστηρίζεται", "Not supported"],
  recovery: ["Ανάκτηση δικτύου", "Network recovery"],
  rules: ["Κανόνες", "Rules"],
  rulesText: ["Κανόνες που πρόσθεσες εσύ. Κάθε αλλαγή δείχνει πρώτα τι θα διαφέρει.", "Rules that you added. Every change first shows what will differ."],
  noRules: ["Δεν έχεις προσθέσει κανόνα. Ισχύουν μόνο οι βασικές εγγυήσεις.", "You have not added a rule. Only the basic guarantees apply."],
  basic: ["Βασικές εγγυήσεις", "Basic guarantees"],
  basicText: ["Προστατεύουν τη σύνδεση και δεν αλλάζουν από εδώ, ώστε ένας κανόνας να μην μπορεί να ανοίξει διαρροή κατά λάθος.", "They protect the connection and cannot be changed here, so that a rule can never open a leak by mistake."],
  new: ["Νέος κανόνας", "New rule"],
  source: ["Από", "From"],
  destination: ["Προς", "To"],
  service: ["Υπηρεσία", "Service"],
  action: ["Ενέργεια", "Action"],
  duration: ["Διάρκεια", "Duration"],
  reason: ["Αιτιολογία", "Reason"],
  change: ["Αλλαγή", "Change"],
  allow: ["Επιτρέπεται", "Allow"],
  deny: ["Αποκλείεται", "Block"],
  inactive: ["Δεν ισχύει τώρα", "Not in force now"],
  again: ["Προσθήκη ξανά εδώ", "Add again here"],
  againTitle: ["Προσθήκη κανόνα σε αυτό το δίκτυο", "Add the rule on this network"],
  againText: ["Ο παλιός κανόνας μένει στη λίστα χωρίς να ανοίγει τίποτα, μέχρι να τον αφαιρέσεις.", "The old rule stays in the list, where it opens nothing, until you remove it."],
  here: ["Ο κανόνας θα ισχύει μόνο στο δίκτυο που είσαι τώρα. Το Wi-Fi και το καλώδιο του ίδιου σπιτιού είναι δύο διαφορετικά δίκτυα.", "The rule will apply only on the network you are on now. Wi-Fi and cable in the same home are two different networks."],
  castHint: ["Ανοίγει μόνο τον χειρισμό αυτής της τηλεόρασης. Το βίντεο το παίρνει συνήθως η ίδια, με την οικιακή IP και χωρίς το VPN αυτού του υπολογιστή.", "Opens only the control of this TV. It usually fetches the video itself, with the home IP and without the VPN of this computer."],
  opens: ["Ο κανόνας επιτρέπει σε αυτόν τον υπολογιστή μία υπηρεσία του τοπικού δικτύου. Για ό,τι δεν επιτρέπεις εδώ ισχύει το προφίλ.", "The rule lets this computer use one service on the local network. The profile decides about everything that you do not allow here."],
  always: ["Μέχρι να αφαιρεθεί", "Until removed"],
  until: ["Έως {when}", "Until {when}"],
  expired: ["Έληξε", "Ended"],
  remove: ["Αφαίρεση", "Remove"],
  "s.this-device": ["Αυτός ο υπολογιστής", "This computer"],
  destinationHint: ["Διεύθυνση ή δίκτυο μέσα στο σπίτι, όπως 192.168.1.40 ή 192.168.1.0/24", "An address or network at home, such as 192.168.1.40 or 192.168.1.0/24"],
  badDestination: ["Γράψε μια τοπική διεύθυνση ή δίκτυο, όπως 192.168.1.40.", "Write a local address or network, such as 192.168.1.40."],
  port: ["Θύρα", "Port"],
  badPort: ["Γράψε έναν αριθμό από 1 έως 65535.", "Write a number from 1 to 65535."],
  protocol: ["Πρωτόκολλο", "Protocol"],
  reasonHint: ["Για να θυμάσαι γιατί τον πρόσθεσες.", "So that you remember why you added it."],
  badReason: ["Γράψε σε λίγες λέξεις τον λόγο.", "Write the reason in a few words."],
  "m.0": ["Μέχρι να αφαιρεθεί", "Until removed"],
  "m.60": ["1 ώρα", "1 hour"],
  "m.480": ["8 ώρες", "8 hours"],
  "m.1440": ["24 ώρες", "24 hours"],
  check: ["Έλεγχος", "Check"],
  checking: ["Έλεγχος…", "Checking…"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
});

type Rule = Service["rules"][number];
type RuleDraft = NonNullable<RequestOf<"policy.preview">["rule"]>;

export default function Firewall(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const change = usePolicyChange("rule");
  // An empty form, or one that starts with a rule that has lost its network.
  const [adding, setAdding] = useState<"new" | Rule | null>(null);
  const state = useAgent((s) => s.snapshot?.state);
  // A rule counts on one network only, and no event says that the network is another one now.
  useEffect(() => {
    if (ready) reload(app, "service");
  }, [app, ready, state]);
  return (
    <>
      <Now />
      <Loaded name="service">
        {(service) => (
          <>
            <Group
              title={t("rules")}
              text={t("rulesText")}
              actions={
                <Button variant="primary" disabled={!ready} icon={<Plus size={16} aria-hidden="true" />} onClick={() => setAdding("new")}>
                  {t("new")}
                </Button>
              }
            >
              {change.failure && !change.preview && !adding ? <Problem error={change.failure} /> : null}
              <Rules rules={service.rules.filter((rule) => !rule.builtin)} onRemove={ready ? (ruleId) => void change.check({ kind: "firewall-rule", removeRuleId: ruleId }) : null} onAgain={ready ? setAdding : null} />
            </Group>
            <Group title={t("basic")} text={t("basicText")}>
              <Rules rules={service.rules.filter((rule) => rule.builtin)} onRemove={null} fixed />
            </Group>
          </>
        )}
      </Loaded>
      {adding && !change.preview ? <NewRule {...(adding === "new" ? {} : { from: adding })} busy={change.checking} failure={change.failure} onCheck={(rule) => void change.check({ kind: "firewall-rule", rule })} onClose={() => (setAdding(null), change.drop())} /> : null}
      <ReviewDialog
        change={change}
        onApplied={() => {
          if (adding === "new") keep(DRAFT, null);
          setAdding(null);
          void app.agent.load("service");
        }}
      />
    </>
  );
}

function Now(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const confirmed = useReady();
  const snapshot = useAgent((s) => (isConfirmed(s) ? s.snapshot : null));
  const proof = snapshot?.evidence.find((e) => e.check === "block");
  const value = snapshot?.checks.block ?? "unknown";
  const off = snapshot?.state === "OFF" && value !== "pass";
  return (
    <Group
      title={t("now")}
      actions={
        <Button icon={<LifeBuoy size={16} aria-hidden="true" />} onClick={() => go(app, "recovery")}>
          {t("recovery")}
        </Button>
      }
    >
      <dl className="tiles">
        <div className="tile">
          <dt className="tile__label">{t("version")}</dt>
          <dd className="tile__value">{snapshot ? snapshot.revision : "—"}</dd>
        </div>
        <div className="tile">
          <dt className="tile__label">{t("device")}</dt>
          <dd>{t("thisDevice")}</dd>
        </div>
        <div className="tile">
          <dt className="tile__label">{t("block")}</dt>
          <dd className="row">
            <StatusIcon size={18} tone={!confirmed ? "unknown" : off ? "neutral" : value === "pass" ? "ok" : value === "fail" ? "error" : value === "pending" ? "wait" : "unknown"} />
            {t(off ? "off" : value)}
          </dd>
        </div>
        <div className="tile">
          <dt className="tile__label">{t("checked")}</dt>
          <dd className="cv-num">{proof?.checkedAt ? formatClock(proof.checkedAt, lang) : t("never")}</dd>
        </div>
      </dl>
    </Group>
  );
}

/** Rule texts come from the agent as short codes. A code without a text is shown as it is. */
function word(t: (key: keyof typeof T) => string, prefix: "s", code: string): string {
  const key = `${prefix}.${code}`;
  return Object.hasOwn(T, key) ? t(key as keyof typeof T) : code;
}

function Rules({ rules, onRemove, onAgain, fixed }: { rules: readonly Rule[]; onRemove: ((ruleId: string) => void) | null; onAgain?: ((rule: Rule) => void) | null; fixed?: boolean }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  useEnds(rules.map((rule) => rule.expiresAt));
  const now = clock().now();
  const over = (rule: Rule): boolean => rule.expiresAt !== null && endOf(rule.expiresAt) <= now;
  const idle = (rule: Rule): boolean => Boolean(rule.inactiveReason) || over(rule);
  if (rules.length === 0) return <p className="cv-muted">{t("noRules")}</p>;
  return (
    <Table
      hideCaption
      caption={t(fixed ? "basic" : "rules")}
      rows={rules}
      rowKey={(rule) => rule.ruleId}
      note={(rule) => (rule.inactiveReason ? <Inactive rule={rule} reason={rule.inactiveReason} onAgain={onAgain ?? null} /> : null)}
      columns={[
        { key: "source", title: t("source"), header: true, cell: (r) => word(t, "s", r.source) },
        { key: "destination", title: t("destination"), cell: (r) => targetText(r.destination, lang) },
        { key: "service", title: t("service"), cell: (r) => serviceText(r.service, lang) },
        { key: "action", title: t("action"), cell: (r) => <Badge tone={r.action === "allow" && !idle(r) ? "info" : "neutral"}>{t(idle(r) ? "inactive" : r.action === "allow" ? "allow" : "deny")}</Badge> },
        { key: "duration", title: t("duration"), cell: (r) => (r.expiresAt === null ? t("always") : over(r) ? t("expired") : t("until", { when: formatMoment(endOf(r.expiresAt), now, lang) })) },
        { key: "reason", title: t("reason"), cell: (r) => (r.builtin ? reasonText(r.reason, lang).title : r.reason) },
        fixed
          ? { key: "lock", title: t("change"), cell: () => <Lock size={16} role="img" aria-label={reasonText("POLICY_MANAGED", lang).title} /> }
          : {
              key: "remove",
              title: t("change"),
              cell: (r) => (
                <Button variant="quiet" disabled={!onRemove} icon={<Trash2 size={16} aria-hidden="true" />} aria-label={`${t("remove")}: ${r.reason}`} onClick={() => onRemove?.(r.ruleId)}>
                  {t("remove")}
                </Button>
              ),
            },
      ]}
    />
  );
}

/** Why a rule opens nothing here, and the way back for one that has lost its network. */
function Inactive({ rule, reason, onAgain }: { rule: Rule; reason: string; onAgain: ((rule: Rule) => void) | null }): ReactElement {
  const t = useText(T);
  const { title, next } = reasonText(reason, useLang());
  return (
    <div className="row row--between">
      <p className="cv-muted">{[title, next].filter(Boolean).join(". ")}</p>
      {reason === "RULE_NAMES_NO_NETWORK" ? (
        <Button disabled={!onAgain} icon={<Plus size={16} aria-hidden="true" />} aria-label={`${t("again")}: ${rule.reason}`} onClick={() => onAgain?.(rule)}>
          {t("again")}
        </Button>
      ) : null}
    </div>
  );
}

const DRAFT = "draft.rule";
const isDraft = (v: unknown): v is RuleDraft => isRecord(v) && typeof v["destination"] === "string" && typeof v["reason"] === "string" && typeof v["service"] === "string";
const SERVICES = ["any-lan", "printer", "cast", "ssh", "custom-port"] as const;

const EMPTY: RuleDraft = { source: "this-device", destination: "", service: "printer", action: "allow", minutes: 60, reason: "", port: null, protocol: "tcp" };
/** The same rule as a draft. How long it still had to run is no choice of the form, so an end becomes one hour. */
function draftOf(rule: Rule, lang: Lang): RuleDraft {
  const port = rule.service.match(/^(tcp|udp)\/(\d+)$/);
  const service = SERVICES.find((s) => s === rule.service) ?? "custom-port";
  return { ...EMPTY, destination: targetText(rule.destination, lang), service, minutes: rule.expiresAt === null ? null : 60, reason: rule.reason, ...(port ? { protocol: port[1] as "tcp" | "udp", port: Number(port[2]) } : {}) };
}

function NewRule({ from, busy, failure, onCheck, onClose }: { from?: Rule; busy: boolean; failure: ApiError | null; onCheck: (rule: RuleDraft) => void; onClose: () => void }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const [draft, setDraft] = useState<RuleDraft>(() => (from ? draftOf(from, lang) : (kept(DRAFT, isDraft) ?? EMPTY)));
  const [tried, setTried] = useState(false);
  useEffect(() => {
    if (!from) keep(DRAFT, draft);
  }, [draft, from]);
  const set = (patch: Partial<RuleDraft>): void => setDraft((d) => ({ ...d, ...patch }));
  const custom = draft.service === "custom-port";
  const errors = {
    destination: isLocalTarget(draft.destination) ? null : t("badDestination"),
    port: !custom || (Number.isInteger(draft.port) && draft.port! >= 1 && draft.port! <= 65535) ? null : t("badPort"),
    reason: draft.reason.trim() ? null : t("badReason"),
  };
  return (
    <Modal
      open
      title={t(from ? "againTitle" : "new")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button variant="primary" type="submit" form="rule-new" pending={busy ? t("checking") : null}>
            {t("check")}
          </Button>
        </>
      }
    >
      <form
        id="rule-new"
        className="form"
        onSubmit={(event) => {
          event.preventDefault();
          setTried(true);
          const form = event.currentTarget;
          if (Object.values(errors).some(Boolean)) {
            requestAnimationFrame(() => form.querySelector<HTMLElement>("[aria-invalid=true]")?.focus());
            return;
          }
          onCheck({ ...draft, destination: draft.destination.trim(), reason: draft.reason.trim(), ...(custom ? {} : { port: null }) });
        }}
      >
        <p className="cv-muted">
          {t("opens")} {t("here")} {from ? t("againText") : ""}
        </p>
        <TextField label={t("destination")} hint={t("destinationHint")} value={draft.destination} error={tried ? errors.destination : null} onChange={(e) => set({ destination: e.target.value })} />
        <SelectField label={t("service")} hint={draft.service === "cast" ? t("castHint") : undefined} value={draft.service} onChange={(e) => set({ service: e.target.value as RuleDraft["service"] })}>
          {SERVICES.map((s) => (
            <option key={s} value={s}>
              {serviceText(s, lang)}
            </option>
          ))}
        </SelectField>
        {custom ? (
          <div className="form__pair">
            <TextField label={t("port")} inputMode="numeric" value={draft.port ?? ""} error={tried ? errors.port : null} onChange={(e) => set({ port: e.target.value ? Number(e.target.value) : null })} />
            <SelectField label={t("protocol")} value={draft.protocol ?? "tcp"} onChange={(e) => set({ protocol: e.target.value as "tcp" | "udp" })}>
              <option value="tcp">TCP</option>
              <option value="udp">UDP</option>
            </SelectField>
          </div>
        ) : null}
        <SelectField label={t("duration")} value={String(draft.minutes ?? 0)} onChange={(e) => set({ minutes: Number(e.target.value) || null })}>
          {(["60", "480", "1440", "0"] as const).map((m) => (
            <option key={m} value={m}>
              {t(`m.${m}`)}
            </option>
          ))}
        </SelectField>
        <TextField label={t("reason")} hint={t("reasonHint")} maxLength={120} value={draft.reason} error={tried ? errors.reason : null} onChange={(e) => set({ reason: e.target.value })} />
        {failure ? <Problem error={failure} /> : null}
      </form>
    </Modal>
  );
}

