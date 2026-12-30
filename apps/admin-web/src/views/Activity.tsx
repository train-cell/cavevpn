import { Alert, Badge, Button, Segmented, Skeleton, Table } from "@cavevpn/ui";
import { useCallback, useEffect, useState, type ReactElement } from "react";
import type { Refusal } from "../api/client";
import type { Audit, Metrics } from "../api/types";
import { Problem, useNow, useThing, useTools } from "../shell/context";
import { Section } from "../shell/parts";
import { Cancelled } from "../state/change";
import { useFormat, useText } from "../text/text";

const text = {
  title: ["Δραστηριότητα", "Activity"],
  about: ["Σύνολα για όλη την πύλη. Δεν καταγράφεται ποια συσκευή, ποιος ιστότοπος ή ποια διεύθυνση.", "Totals for the whole gateway. No device, website or address is recorded."],
  window: ["Διάστημα", "Period"],
  session: ["Τελευταία ώρα", "Last hour"],
  "24h": ["24 ώρες", "24 hours"],
  "7d": ["7 ημέρες", "7 days"],
  numbers: ["Μετρήσεις", "Measurements"],
  loading: ["Φορτώνει", "Loading"],
  off: ["Το ιστορικό είναι κλειστό", "History is off"],
  offWhy: ["Η τελευταία ώρα μένει μόνο στη μνήμη. Για μεγαλύτερα διαστήματα άνοιξε το ιστορικό στις ρυθμίσεις.", "The last hour lives in memory only. Turn history on in the settings for longer periods."],
  settings: ["Ρυθμίσεις", "Settings"],
  received: ["Έλαβε από συσκευές", "Received from devices"],
  sent: ["Έστειλε σε συσκευές", "Sent to devices"],
  names: ["Ερωτήσεις ονομάτων", "Name lookups"],
  blocked: ["Κόπηκαν", "Blocked"],
  ratio: ["{p} του συνόλου", "{p} of all"],
  drops: ["Πακέτα που κόπηκαν", "Packets refused"],
  latency: ["Χρόνος απάντησης του παρόχου ονομάτων", "Answer time of the name service"],
  ms: ["{p50} ms συνήθως, {p95} ms στο 95%", "{p50} ms usually, {p95} ms at 95%"],
  few: ["Λίγα δείγματα ακόμη", "Too few samples yet"],
  memory: ["Μνήμη της πύλης", "Memory of the gateway"],
  cpu: ["Επεξεργαστής", "Processor"],
  cpuOf: ["{p} ενός πυρήνα", "{p} of one core"],
  none: ["Δεν υπάρχουν δεδομένα", "No data"],
  sampled: ["Τελευταίο δείγμα {when}", "Last sample {when}"],
  events: ["Τι συνέβη", "What happened"],
  noEvents: ["Τίποτα που να αφορά την προστασία.", "Nothing that concerned protection."],
  AGENT_UNREACHABLE: ["Το κομμάτι που ελέγχει το δίκτυο δεν απαντούσε", "The part that controls the network did not answer"],
  CHANGE_UNDONE: ["Μια αλλαγή αναιρέθηκε μόνη της", "A change was undone by itself"],
  other: ["Συμβάν {code}", "Event {code}"],
  audit: ["Ημερολόγιο διαχείρισης", "Administration log"],
  auditAbout: ["Κρατιέται για {n} ημέρες.", "Kept for {n} days."],
  auditOff: ["Το ημερολόγιο είναι κενό.", "The log is empty."],
  when: ["Πότε", "When"],
  what: ["Τι", "What"],
  who: ["Ποιος", "Who"],
  result: ["Αποτέλεσμα", "Result"],
  ok: ["Έγινε", "Done"],
  waiting: ["Περίμενε", "Waited"],
  refused: ["Δεν έγινε", "Refused"],
  older: ["Παλαιότερα", "Older"],
  clear: ["Διάγραψε το ημερολόγιο", "Delete the log"],
  clearHistory: ["Διάγραψε το ιστορικό", "Delete the history"],
  clearing: ["Διαγράφεται", "Deleting"],
  admin: ["Διαχειριστής", "Administrator"],
  console: ["Κονσόλα", "Console"],
  gateway: ["Η πύλη", "The gateway"],
  device: ["Συσκευή", "Device"],
  unknown: ["Άγνωστος", "Unknown"],
} as const;

/** The server's own list of events. A test compares it with its source. */
export const AUDIT = {
  "session.started": ["Σύνδεση στον πίνακα", "Signed in to the panel"],
  "session.refused": ["Λάθος κωδικός", "Wrong password"],
  "admin.password": ["Νέος κωδικός διαχειριστή", "New administrator password"],
  "admin.setup": ["Πρώτη ρύθμιση", "First setup"],
  "admin.recovery": ["Νέος κωδικός με κωδικό της κονσόλας", "New password with a code from the console"],
  "admin.code": ["Κωδικός μίας χρήσης στην κονσόλα", "One-time code on the console"],
  "device.invited": ["Πρόσκληση συσκευής", "Device invited"],
  "device.approved": ["Κλειδί συσκευής δεκτό", "Key of a device accepted"],
  "device.joined": ["Συσκευή επιβεβαίωσε", "Device confirmed"],
  "device.key": ["Νέο κλειδί συσκευής", "New key of a device"],
  "device.revoked": ["Ανάκληση συσκευής", "Device revoked"],
  "device.ended": ["Τέλος πρόσβασης επισκέπτη", "Access of a guest ended"],
  "change.applied": ["Εφαρμογή αλλαγής", "Change applied"],
  "change.confirmed": ["Η αλλαγή κρατήθηκε", "Change kept"],
  "change.undone": ["Η αλλαγή αναιρέθηκε", "Change undone"],
  "group.reopened": ["Άνοιγμα ομάδας", "Group opened"],
  "settings.changed": ["Αλλαγή ρυθμίσεων", "Settings changed"],
  "backup.made": ["Αντίγραφο ασφαλείας", "Backup made"],
  "backup.restored": ["Επαναφορά αντιγράφου", "Backup restored"],
  "history.deleted": ["Διαγραφή ιστορικού μετρήσεων", "History of measurements deleted"],
  "audit.deleted": ["Διαγραφή ημερολογίου", "Log deleted"],
} as const;

type Window = Metrics["window"];

const total = (m: Metrics, name: string, direction?: string): number | null => {
  const s = m.series.find((x) => x.name === name && (direction === undefined || (x.labels as Record<string, string>)["direction"] === direction));
  const known = (s?.points ?? []).flatMap((p) => (p.value === null ? [] : [p.value]));
  return s?.available && known.length > 0 ? known.reduce((a, b) => a + b, 0) : null;
};
/**
 * How much of one processor core the gateway used. A stored step has the length
 * of its table. In the last hour a step is as long as the time since the one
 * before, because the gateway looks more often while the panel is open.
 */
export function coreShare(m: Pick<Metrics, "window" | "resolutionSeconds" | "series">): number | null {
  const points = m.series.find((s) => s.name === "vpn_process_cpu_seconds_total")?.points ?? [];
  let [used, time] = [0, 0];
  points.forEach(({ at, value }, i) => {
    const before = points[i - 1];
    if (value === null || (m.window === "session" && !before)) return;
    used += value;
    time += m.window === "session" ? (Date.parse(at) - Date.parse(before!.at)) / 1000 : m.resolutionSeconds;
  });
  return time > 0 ? used / time : null;
}
const newest = (m: Metrics, name: string): number | null => m.series.find((x) => x.name === name)?.points.filter((p) => p.value !== null).at(-1)?.value ?? null;

function Numbers({ m }: { m: Metrics }): ReactElement {
  const say = useText(text);
  const f = useFormat();
  const show = (value: number | null, format: (n: number) => string): string => (value === null ? say("none") : format(value));
  const cpu = coreShare(m);
  const facts: readonly (readonly [label: string, value: string, more?: string])[] = [
    [say("received"), show(total(m, "vpn_transfer_bytes_total", "rx"), f.bytes)],
    [say("sent"), show(total(m, "vpn_transfer_bytes_total", "tx"), f.bytes)],
    [say("names"), show(m.dns.queries, f.number)],
    [say("blocked"), show(m.dns.blocked, f.number), m.dns.blockedRatio === null ? undefined : say("ratio", { p: f.percent(m.dns.blockedRatio) })],
    [say("drops"), show(total(m, "vpn_firewall_drops_total"), f.number)],
    [say("latency"), m.latency.enough && m.latency.p50Ms !== null && m.latency.p95Ms !== null ? say("ms", { p50: f.number(Math.round(m.latency.p50Ms)), p95: f.number(Math.round(m.latency.p95Ms)) }) : say("few")],
    [say("memory"), show(newest(m, "vpn_memory_bytes"), f.bytes)],
    [say("cpu"), cpu === null ? say("none") : say("cpuOf", { p: f.percent(cpu) })],
  ].map(([a, b, c]) => [a!, b!, c] as const);
  return (
    <dl className="gw-facts">
      {facts.map(([label, value, more]) => (
        <div key={label}>
          <dt>{label}</dt>
          <dd className="cv-num">
            {value}
            {more ? <small>{more}</small> : null}
          </dd>
        </div>
      ))}
    </dl>
  );
}

function useMetrics(window: Window): { data: Metrics | null; error: Refusal | null; load: () => void } {
  const { live } = useTools();
  const [state, set] = useState<{ window: Window; data: Metrics | null; error: Refusal | null }>({ window, data: null, error: null });
  const load = useCallback(() => {
    live.client.read<Metrics>("/v1/metrics/summary", { window }).then(
      (data) => set({ window, data, error: null }),
      (error: Refusal) => live.over(error) || set((s) => ({ window, data: s.window === window ? s.data : null, error })),
    );
  }, [live, window]);
  useEffect(() => {
    load();
    const timer = setInterval(() => document.visibilityState === "visible" && load(), window === "session" ? 10_000 : 60_000);
    return () => clearInterval(timer);
  }, [load, window]);
  return state.window === window ? { ...state, load } : { data: null, error: null, load };
}

function Log(): ReactElement {
  const { live, changes } = useTools();
  const say = useText(text);
  const names = useText(AUDIT);
  const f = useFormat();
  const [pages, setPages] = useState<readonly Audit[]>([]);
  const [error, setError] = useState<Refusal | null>(null);
  const [busy, setBusy] = useState("");
  const load = useCallback(
    async (before?: string): Promise<void> => {
      setBusy("load");
      try {
        const page = await live.client.read<Audit>("/v1/audit", before ? { before } : {});
        setPages((all) => (before ? [...all, page] : [page]));
        setError(null);
      } catch (e) {
        if (!live.over(e)) setError(e as Refusal);
      }
      setBusy("");
    },
    [live],
  );
  useEffect(() => void load(), [load]);
  const clear = async (): Promise<void> => {
    setBusy("clear");
    try {
      await changes.critical(() => live.client.write("DELETE", "/v1/audit"));
      await load();
    } catch (e) {
      if (!(e instanceof Cancelled) && !live.over(e)) setError(e as Refusal);
    }
    setBusy("");
  };
  const events = pages.flatMap((p) => p.events);
  const last = pages.at(-1);
  return (
    <Section
      wide
      title={say("audit")}
      about={last ? say("auditAbout", { n: last.keptDays }) : undefined}
      actions={
        events.length > 0 ? (
          <Button pending={busy === "clear" && say("clearing")} onClick={() => void clear()}>
            {say("clear")}
          </Button>
        ) : undefined
      }
    >
      <Problem error={error} />
      {pages.length === 0 && !error ? <Skeleton rows={4} label={say("loading")} /> : null}
      {last && events.length === 0 ? <p>{say("auditOff")}</p> : null}
      {events.length > 0 ? (
        <Table
          caption={say("audit")}
          hideCaption
          rows={events.map((e, i) => ({ ...e, key: `${e.at} ${i}` }))}
          rowKey={(e) => e.key}
          columns={[
            { key: "what", title: say("what"), header: true, cell: (e) => (e.type in AUDIT ? names(e.type as keyof typeof AUDIT) : e.type) },
            { key: "who", title: say("who"), cell: (e) => (e.role in text ? say(e.role as "admin") : e.role) },
            { key: "result", title: say("result"), cell: (e) => <Badge tone={e.result === "ok" ? "ok" : "neutral"}>{say(e.result === "ok" ? "ok" : e.result === "waiting" ? "waiting" : e.type === "change.undone" ? "ok" : "refused")}</Badge> },
            { key: "when", title: say("when"), numeric: true, cell: (e) => f.moment(e.at) },
          ]}
        />
      ) : null}
      {last?.next ? (
        <Button pending={busy === "load" && say("loading")} onClick={() => void load(last.next!)}>
          {say("older")}
        </Button>
      ) : null}
    </Section>
  );
}

export default function Activity(): ReactElement {
  const { live, go } = useTools();
  const say = useText(text);
  const f = useFormat();
  const now = useNow();
  const { data: settings } = useThing("settings");
  const [window, setWindow] = useState<Window>("session");
  const { data, error, load } = useMetrics(window);
  const off = error?.detail === "history-off";
  return (
    <div className="gw-page">
      <header className="gw-page__head">
        <h1>{say("title")}</h1>
        <p>{say("about")}</p>
        <Segmented<Window> label={say("window")} name="window" value={window} onChange={setWindow} choices={(["session", "24h", "7d"] as const).map((value) => ({ value, label: say(value) }))} />
      </header>
      <Section title={say("numbers")} about={data?.lastSampleAt ? say("sampled", { when: f.away(Math.min(now, Date.parse(data.lastSampleAt)), now) }) : undefined} wide>
        {off ? (
          <Alert tone="info" title={say("off")} actions={<Button onClick={() => go("settings")}>{say("settings")}</Button>}>
            <p>{say("offWhy")}</p>
          </Alert>
        ) : (
          <Problem error={error} onRetry={load} />
        )}
        {data ? <Numbers m={data} /> : error ? null : <Skeleton rows={3} label={say("loading")} />}
        {settings?.historyEnabled && window !== "session" ? (
          <Button onClick={() => void live.client.write("DELETE", "/v1/metrics/history").then(load, (e: Refusal) => live.over(e))}>{say("clearHistory")}</Button>
        ) : null}
      </Section>
      <Section title={say("events")}>
        {data && data.events.length > 0 ? (
          <ul className="gw-lines">
            {data.events.map((e) => (
              <li key={`${e.at} ${e.code}`} className="gw-row gw-row--between">
                <span>{e.code in text ? say(e.code as "CHANGE_UNDONE") : say("other", { code: e.code })}</span>
                <span className="cv-muted cv-num">{f.moment(e.at)}</span>
              </li>
            ))}
          </ul>
        ) : (
          <p>{say("noEvents")}</p>
        )}
      </Section>
      <Log />
    </div>
  );
}
