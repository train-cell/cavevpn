import { useEffect, useState, type ReactElement } from "react";
import { LifeBuoy, Lock, Plus, Trash2 } from "lucide-react";
import type { RequestOf } from "@cavevpn/contracts";
import { Badge, Button, Modal, Segmented, SelectField, Table, TextField, reasonText } from "@cavevpn/ui";
import { go, useAgent, useApp, useLang, useReady, useText } from "../app";
import { clock, useTicker } from "../lib/clock";
import { formatClock, formatMoment } from "../lib/format";
import { isRecord, keep, kept } from "../lib/keep";
import { texts } from "../lib/text";
import { isConfirmed, type Service } from "../state/agent";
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
  always: ["Μέχρι να αφαιρεθεί", "Until removed"],
  until: ["Έως {when}", "Until {when}"],
  expired: ["Έληξε", "Ended"],
  remove: ["Αφαίρεση", "Remove"],
  "s.this-device": ["Αυτός ο υπολογιστής", "This computer"],
  "s.lan-group": ["Συσκευές του τοπικού δικτύου", "Devices on the local network"],
  "v.all": ["Όλες", "All"],
  "v.any-lan": ["Όλες οι υπηρεσίες του τοπικού δικτύου", "Every service on the local network"],
  "v.printer": ["Εκτυπωτής", "Printer"],
  "v.cast": ["Προβολή σε τηλεόραση", "Casting to a TV"],
  "v.ssh": ["SSH", "SSH"],
  "v.custom-port": ["Συγκεκριμένη θύρα", "A specific port"],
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
  const [adding, setAdding] = useState(false);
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
                <Button variant="primary" disabled={!ready} icon={<Plus size={16} aria-hidden="true" />} onClick={() => setAdding(true)}>
                  {t("new")}
                </Button>
              }
            >
              {change.failure && !change.preview && !adding ? <Problem code={change.failure.reasonCode} /> : null}
              <Rules rules={service.rules.filter((rule) => !rule.builtin)} onRemove={ready ? (ruleId) => void change.check({ kind: "firewall-rule", removeRuleId: ruleId }) : null} />
            </Group>
            <Group title={t("basic")} text={t("basicText")}>
              <Rules rules={service.rules.filter((rule) => rule.builtin)} onRemove={null} fixed />
            </Group>
          </>
        )}
      </Loaded>
      {adding && !change.preview ? <NewRule busy={change.checking} code={change.failure?.reasonCode ?? null} onCheck={(rule) => void change.check({ kind: "firewall-rule", rule })} onClose={() => (setAdding(false), change.drop())} /> : null}
      <ReviewDialog
        change={change}
        onApplied={() => {
          setAdding(false);
          keep(DRAFT, null);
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
function word(t: (key: keyof typeof T) => string, prefix: "s" | "v", code: string): string {
  const key = `${prefix}.${code}`;
  return Object.hasOwn(T, key) ? t(key as keyof typeof T) : code;
}

function Rules({ rules, onRemove, fixed }: { rules: readonly Rule[]; onRemove: ((ruleId: string) => void) | null; fixed?: boolean }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  useTicker(rules.some((rule) => rule.expiresAt !== null), 10_000);
  const now = clock().now();
  if (rules.length === 0) return <p className="cv-muted">{t("noRules")}</p>;
  return (
    <Table
      hideCaption
      caption={t(fixed ? "basic" : "rules")}
      rows={rules}
      rowKey={(rule) => rule.ruleId}
      columns={[
        { key: "source", title: t("source"), header: true, cell: (r) => word(t, "s", r.source) },
        { key: "destination", title: t("destination"), cell: (r) => r.destination },
        { key: "service", title: t("service"), cell: (r) => word(t, "v", r.service) },
        { key: "action", title: t("action"), cell: (r) => <Badge tone={r.action === "allow" ? "info" : "neutral"}>{t(r.action === "allow" ? "allow" : "deny")}</Badge> },
        { key: "duration", title: t("duration"), cell: (r) => (r.expiresAt === null ? t("always") : Date.parse(r.expiresAt) > now ? t("until", { when: formatMoment(r.expiresAt, now, lang) }) : t("expired")) },
        { key: "reason", title: t("reason"), cell: (r) => (Object.hasOwn(REASONS, r.reason) ? REASONS[r.reason as keyof typeof REASONS][lang === "el" ? 0 : 1] : r.reason) },
        fixed
          ? { key: "lock", title: t("change"), cell: () => <Lock size={16} role="img" aria-label={reasonText("POLICY_MANAGED", lang).next} /> }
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

/** Reasons of the built-in rules, by the code that the agent sends. */
const REASONS = texts({
  KILL_SWITCH: ["Τίποτα δεν βγαίνει έξω από τη σήραγγα.", "Nothing leaves outside the tunnel."],
  DNS_GUARD: ["Τα ερωτήματα DNS δεν φεύγουν χωρίς κρυπτογράφηση.", "DNS queries never leave without encryption."],
  IPV6_GUARD: ["Το IPv6 δεν παρακάμπτει τη σήραγγα.", "IPv6 does not go around the tunnel."],
  TUNNEL_ENDPOINT: ["Η ίδια η σήραγγα πρέπει να φτάνει στον server.", "The tunnel itself must reach the server."],
  LOOPBACK: ["Τα προγράμματα του υπολογιστή μιλούν μεταξύ τους.", "Programs on this computer talk to each other."],
  DHCP: ["Ο υπολογιστής παίρνει διεύθυνση από το δίκτυο.", "The computer gets an address from the network."],
});

const DRAFT = "draft.rule";
const isDraft = (v: unknown): v is RuleDraft => isRecord(v) && typeof v["destination"] === "string" && typeof v["reason"] === "string" && typeof v["service"] === "string";
const SERVICES = ["any-lan", "printer", "cast", "ssh", "custom-port"] as const;

/** Private and link-local ranges only. A rule for the open Internet would go around the VPN. */
export function isLocalTarget(text: string): boolean {
  const match = text.trim().match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?:\/(\d{1,2}))?$/);
  if (match) {
    const [a, b, c, d] = match.slice(1, 5).map(Number) as [number, number, number, number];
    const bits = match[5] === undefined ? 32 : Number(match[5]);
    if ([a, b, c, d].some((n) => n > 255) || bits > 32) return false;
    return (a === 10 && bits >= 8) || (a === 172 && b >= 16 && b <= 31 && bits >= 12) || (a === 192 && b === 168 && bits >= 16) || (a === 169 && b === 254 && bits >= 16);
  }
  const six = text.trim().toLowerCase().match(/^(f[cd][0-9a-f]{2}|fe[89ab][0-9a-f]):[0-9a-f:]*(?:\/(\d{1,3}))?$/);
  return six !== null && Number(six[2] ?? 128) <= 128 && Number(six[2] ?? 128) >= 7;
}

function NewRule({ busy, code, onCheck, onClose }: { busy: boolean; code: string | null; onCheck: (rule: RuleDraft) => void; onClose: () => void }): ReactElement {
  const t = useText(T);
  const [draft, setDraft] = useState<RuleDraft>(() => kept(DRAFT, isDraft) ?? { source: "this-device", destination: "", service: "printer", action: "allow", minutes: 60, reason: "", port: null, protocol: "tcp" });
  const [tried, setTried] = useState(false);
  useEffect(() => keep(DRAFT, draft), [draft]);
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
      title={t("new")}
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
        <Segmented label={t("action")} name="rule-action" value={draft.action} onChange={(action) => set({ action })} choices={[{ value: "allow", label: t("allow") }, { value: "block", label: t("deny") }]} />
        <SelectField label={t("source")} value={draft.source} onChange={(e) => set({ source: e.target.value as RuleDraft["source"] })}>
          <option value="this-device">{t("s.this-device")}</option>
          <option value="lan-group">{t("s.lan-group")}</option>
        </SelectField>
        <TextField label={t("destination")} hint={t("destinationHint")} value={draft.destination} error={tried ? errors.destination : null} onChange={(e) => set({ destination: e.target.value })} />
        <SelectField label={t("service")} value={draft.service} onChange={(e) => set({ service: e.target.value as RuleDraft["service"] })}>
          {SERVICES.map((s) => (
            <option key={s} value={s}>
              {t(`v.${s}`)}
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
        {code ? <Problem code={code} /> : null}
      </form>
    </Modal>
  );
}

