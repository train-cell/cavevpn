import { useCallback, useEffect, useMemo, useState, type ReactElement } from "react";
import { Download, Trash2 } from "lucide-react";
import type { DiagnosticsPreview, MetricSummary } from "@cavevpn/contracts";
import { Alert, Button, EmptyState, Modal, SelectField, Segmented, Skeleton, Table, hasReason, reasonText, useToast, type Lang } from "@cavevpn/ui";
import { useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { clock } from "../lib/clock";
import { formatAge, formatClock, formatDateTime, formatMs, formatNumber, formatRate } from "../lib/format";
import { texts } from "../lib/text";
import { TrafficChart } from "../metrics/TrafficChart";
import { trafficOf } from "../metrics/series";
import { SpeedTest } from "../metrics/SpeedTest";
import { NO_SERVICE, FailureOf, Group, Problem } from "./parts";

const T = texts({
  window: ["Περίοδος", "Period"],
  session: ["Συνεδρία", "Session"],
  "24h": ["24 ώρες", "24 hours"],
  "7d": ["7 ημέρες", "7 days"],
  traffic: ["Κίνηση μέσα από το VPN", "Traffic through the VPN"],
  trafficText: ["Μία μέτρηση κάθε {step}. Τα κενά είναι στιγμές χωρίς μέτρηση.", "One sample every {step}. Gaps are moments without a sample."],
  "step.s": ["{n} δευτερόλεπτα", "{n} seconds"],
  "step.m": ["{n} {n|λεπτό|λεπτά}", "{n} {n|minute|minutes}"],
  "step.h": ["{n} {n|ώρα|ώρες}", "{n} {n|hour|hours}"],
  loading: ["Φόρτωση μετρήσεων", "Loading metrics"],
  noSamples: ["Δεν υπάρχουν αρκετές μετρήσεις ακόμη", "There are not enough samples yet"],
  noSamplesText: ["Η πρώτη τιμή εμφανίζεται λίγα δευτερόλεπτα αφού ανοίξει η σύνδεση.", "The first value appears a few seconds after the connection opens."],
  notAvailable: ["Αυτή η μέτρηση δεν είναι διαθέσιμη εδώ", "This measurement is not available here"],
  NO_SESSION: ["Δεν υπάρχει ανοιχτή σύνδεση", "There is no open connection"],
  "NO_SESSION.text": ["Οι μετρήσεις της συνεδρίας ξεκινούν όταν συνδεθείς και σβήνουν όταν αποσυνδεθείς.", "Session measurements start when you connect and go away when you disconnect."],
  NOT_MEASURED: ["Δεν έγινε αυτή η μέτρηση", "This was not measured"],
  "NOT_MEASURED.text": ["Η υπηρεσία δεν μπόρεσε να διαβάσει αυτόν τον αριθμό σε αυτή την περίοδο. Η σύνδεση δεν επηρεάζεται.", "The service could not read this number in this period. The connection is not affected."],
  HISTORY_OFF: ["Δεν υπάρχει αποθηκευμένο ιστορικό", "There is no stored history"],
  "HISTORY_OFF.text": ["Για 24 ώρες και 7 ημέρες χρειάζεται τοπική αποθήκευση. Όσα πέρασαν δεν μπορούν να εμφανιστούν εκ των υστέρων.", "The 24 hour and 7 day views need local storage. What has passed cannot be shown afterwards."],
  HISTORY_UNUSABLE: ["Το αρχείο ιστορικού δεν διαβάζεται", "The history file cannot be read"],
  "HISTORY_UNUSABLE.text": ["Η σύνδεση δεν επηρεάζεται. Με «Διαγραφή ιστορικού» ξεκινά καινούριο αρχείο.", "The connection is not affected. “Delete history” starts a new file."],
  oldOnly: ["Η αποθήκευση έχει διακοπεί", "Storing has stopped"],
  oldOnlyText: ["Βλέπεις όσα είχαν ήδη αποθηκευτεί. Σβήνουν μόνα τους μετά από 24 ώρες ή 7 ημέρες.", "You see what was already stored. It goes away by itself after 24 hours or 7 days."],
  table: ["Τιμές ως πίνακας, οι πιο πρόσφατες πρώτα", "Values as a table, newest first"],
  tableLast: ["Οι τελευταίες {n} τιμές, οι πιο πρόσφατες πρώτα", "The last {n} values, newest first"],
  showTable: ["Εμφάνιση πίνακα", "Show table"],
  hideTable: ["Απόκρυψη πίνακα", "Hide table"],
  time: ["Ώρα", "Time"],
  rx: ["Λήψη", "Download"],
  tx: ["Αποστολή", "Upload"],
  gap: ["Χωρίς μέτρηση", "No sample"],
  summary: ["Σύνοψη", "Summary"],
  latency: ["Καθυστέρηση", "Latency"],
  p50: ["Οι μισές μετρήσεις είναι κάτω από αυτό", "Half of the samples are below this"],
  p95: ["95 στις 100 είναι κάτω από {p95}. Δείγματα: {n}", "95 in 100 are below {p95}. Samples: {n}"],
  fewSamples: ["{n} {n|δείγμα|δείγματα} ως τώρα. Ένας αξιόπιστος αριθμός χρειάζεται 20.", "{n} {n|sample|samples} so far. A reliable number needs 20."],
  noLatency: ["Κανένα δείγμα σε αυτή την περίοδο", "No sample in this period"],
  queries: ["Ερωτήματα DNS", "DNS queries"],
  blocked: ["Μπλοκαρισμένα", "Blocked"],
  ratio: ["{p}% των ερωτημάτων", "{p}% of the queries"],
  noDns: ["Ο resolver δεν δίνει αυτή τη μέτρηση", "The resolver does not give this measurement"],
  noQueries: ["Δεν έγινε ερώτημα", "No query was made"],
  notAvailableShort: ["Μη διαθέσιμο", "Not available"],
  last: ["Τελευταία μέτρηση {age}", "Last sample {age}"],
  events: ["Συμβάντα πολιτικής", "Policy events"],
  noEvents: ["Κανένα συμβάν σε αυτή την περίοδο.", "No event in this period."],
  event: ["Συμβάν", "Event"],
  took: ["σε {time}", "in {time}"],
  "e.CONNECTED": ["Η σύνδεση άνοιξε", "The connection opened"],
  "e.CONNECT_FAILED": ["Η σύνδεση απέτυχε", "The connection failed"],
  "e.RECONNECTED": ["Η σύνδεση επανήλθε", "The connection came back"],
  "e.PROTECTION_LIMITED": ["Η προστασία περιορίστηκε", "Protection became limited"],
  "e.PROTECTION_RESTORED": ["Η προστασία επανήλθε πλήρως", "Protection is complete again"],
  "e.PROTECTION_UNCONFIRMED": ["Η προστασία δεν επιβεβαιώθηκε", "Protection was not confirmed"],
  "e.TRAFFIC_BLOCKED": ["Η κίνηση μπλοκαρίστηκε", "Traffic was blocked"],
  // Two states in one moment, so the usual "not confirmed, because" would leave the end out.
  guardBack: ["Άλλο πρόγραμμα αφαίρεσε για μια στιγμή τον αποκλεισμό διαρροών και το Cave VPN τον έβαλε ξανά", "Another program removed the leak block for a moment, and Cave VPN put it back"],
  "e.PAUSED": ["Έγινε παύση", "Protection was paused"],
  "e.SETTINGS_ROLLED_BACK": ["Οι προηγούμενες ρυθμίσεις επέστρεψαν", "The earlier settings came back"],
  storage: ["Αποθήκευση και ιδιωτικότητα", "Storage and privacy"],
  storageStored: ["Η αποθήκευση είναι ανοιχτή", "Storing is on"],
  storageStopped: ["Η αποθήκευση είναι κλειστή", "Storing is off"],
  storageOn: ["Το ιστορικό αποθηκεύεται μόνο σε αυτόν τον υπολογιστή, ανά λεπτό για 24 ώρες και ανά ώρα για 7 ημέρες.", "History is stored on this computer only, by the minute for 24 hours and by the hour for 7 days."],
  storageOff: ["Αν το ανοίξεις θα αποθηκεύονται μόνο αριθμοί: όγκος κίνησης, καθυστέρηση, πλήθος ερωτημάτων και μπλοκαρισμάτων. Ποτέ domains, διευθύνσεις IP ή ονόματα εφαρμογών. Μόνο τα αποτελέσματα του τεστ ταχύτητας κρατούν και ποιος server και ποια έξοδος μετρήθηκε. Μένουν σε αυτόν τον υπολογιστή, ανά λεπτό για 24 ώρες και ανά ώρα για 7 ημέρες.", "If you turn it on, only numbers are stored: traffic volume, latency, the count of queries and of blocks. Never domains, IP addresses or app names. Only the results of the speed test also keep which server and which exit was measured. They stay on this computer, by the minute for 24 hours and by the hour for 7 days."],
  start: ["Έναρξη αποθήκευσης", "Start storing"],
  stop: ["Διακοπή αποθήκευσης", "Stop storing"],
  startHint: ["Αποθηκεύονται μόνο όσα μετρηθούν από εδώ και πέρα.", "Only what is measured from now on is stored."],
  stopHint: ["Δεν γράφεται τίποτα νέο. Όσα έχουν αποθηκευτεί μένουν και σβήνουν μόνα τους μετά από 24 ώρες ή 7 ημέρες.", "Nothing new is written. What is stored stays and goes away by itself after 24 hours or 7 days."],
  clearHint: ["Σβήνει αμέσως όσα έχουν αποθηκευτεί. Δεν ανοίγει και δεν κλείνει την αποθήκευση.", "Deletes at once what is stored. It does not turn storing on or off."],
  diagnosticsHint: ["Δείχνει πρώτα κάθε πεδίο. Εσύ διαλέγεις πού θα σωθεί το αρχείο.", "Shows every field first. You choose where the file is saved."],
  clear: ["Διαγραφή ιστορικού", "Delete history"],
  clearTitle: ["Διαγραφή ιστορικού", "Delete history"],
  clearText: ["Δεν μπορεί να αναιρεθεί. Η τρέχουσα σύνδεση, οι ρυθμίσεις και η επιλογή αποθήκευσης δεν αλλάζουν.", "This cannot be undone. The current connection, the settings and the choice to store do not change."],
  scope: ["Τι θα διαγραφεί", "What will be deleted"],
  "scope.metrics": ["Μόνο οι μετρήσεις", "Measurements only"],
  "scope.audit": ["Μόνο το αρχείο ενεργειών", "The action log only"],
  "scope.all": ["Μετρήσεις και αρχείο ενεργειών", "Measurements and the action log"],
  cleared: ["Το ιστορικό διαγράφηκε.", "The history was deleted."],
  diagnostics: ["Αρχείο διαγνωστικών", "Diagnostics file"],
  diagnosticsText: ["Αυτά ακριβώς θα γραφτούν στο αρχείο. Δεν στέλνεται πουθενά.", "This is exactly what the file will hold. It is not sent anywhere."],
  open: ["Προεπισκόπηση διαγνωστικών", "Preview diagnostics"],
  diagnosticsField: ["Πεδίο", "Field"],
  diagnosticsValue: ["Τιμή", "Value"],
  excluded: ["Δεν περιλαμβάνονται: {list}.", "Not included: {list}."],
  "x.ip-addresses": ["διευθύνσεις IP", "IP addresses"],
  "x.domains": ["domains", "domains"],
  "x.keys": ["κλειδιά", "keys"],
  "x.network-names": ["ονόματα δικτύων", "network names"],
  "x.file-paths": ["διαδρομές αρχείων", "file paths"],
  "x.server-names": ["ονόματα server", "server names"],
  "x.locations": ["τοποθεσίες", "locations"],
  size: ["Μέγεθος: {n} bytes", "Size: {n} bytes"],
  save: ["Αποθήκευση αρχείου", "Save file"],
  saving: ["Αποθήκευση…", "Saving…"],
  saved: ["Το αρχείο αποθηκεύτηκε.", "The file was saved."],
  expired: ["Η προεπισκόπηση έληξε. Άνοιξέ την ξανά.", "The preview has expired. Open it again."],
  working: ["Αποστολή…", "Sending…"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
});

const TABLE_ROWS = 60;
type Window = MetricSummary["window"];
type Text = (key: keyof typeof T, params?: Record<string, string | number>) => string;

/** Every reason for a missing number has its own sentence. */
const REASONS = ["NO_SESSION", "NOT_MEASURED", "HISTORY_OFF", "HISTORY_UNUSABLE"] as const;
const reasonKey = (code: string | null): (typeof REASONS)[number] | null => REASONS.find((r) => r === code) ?? null;

const stepText = (seconds: number, t: Text): string => (seconds % 3600 === 0 ? t("step.h", { n: seconds / 3600 }) : seconds % 60 === 0 ? t("step.m", { n: seconds / 60 }) : t("step.s", { n: seconds }));

/** What happened, how long it took and why, from codes and numbers only. */
function eventText(event: MetricSummary["events"][number], t: Text, lang: Lang): string {
  const key = `e.${event.code}`;
  const name = Object.hasOwn(T, key) ? t(key as "e.PAUSED") : hasReason(event.code) ? reasonText(event.code, lang).title : event.code;
  const { seconds, reasonCode } = event.params;
  if (reasonCode === "GUARD_TAMPERED") return t("guardBack");
  const took = typeof seconds === "number" && seconds > 0 ? ` ${t("took", { time: `${formatNumber(seconds, lang, 1)} s` })}` : "";
  const why = typeof reasonCode === "string" && reasonCode ? `. ${reasonText(reasonCode, lang).title}` : "";
  return `${name}${took}${why}`;
}

export default function Metrics(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const denied = useAgent((s) => s.link === "denied");
  const [span, setSpan] = useState<Window>("session");
  const [summary, setSummary] = useState<MetricSummary | null>(null);
  const failure = useFailure("metrics");
  const history = useAgent((s) => s.service.data?.preferences.historyEnabled ?? null);
  const load = useCallback(async () => {
    const result = await app.actions.call("metrics", "metrics.summary", { window: span });
    if (result.ok) setSummary(result.value);
  }, [app, span]);
  useEffect(() => {
    setSummary((old) => (old?.window === span ? old : null));
    if (!ready) return undefined;
    void load();
    return clock().every(span === "session" ? 10_000 : 60_000, () => {
      if (!document.hidden) void load();
    });
  }, [load, span, ready, history]);
  const shown = summary?.window === span ? summary : null;
  const now = clock().now();
  return (
    <>
      {denied || ready ? null : <Problem error={NO_SERVICE} onRetry={() => void app.actions.run("link", () => app.agent.resync())} />}
      <SpeedTest />
      <div className="row row--between page__part">
        <Segmented<Window> label={t("window")} name="window" value={span} onChange={setSpan} choices={(["session", "24h", "7d"] as const).map((value) => ({ value, label: t(value) }))} />
        {shown?.lastSampleAt ? <p className="cv-muted cv-num">{t("last", { age: formatAge(shown.lastSampleAt, now, lang) })}</p> : null}
      </div>
      {ready && failure ? <Problem error={failure} onRetry={() => void load()} /> : null}
      {shown ? <Shown summary={shown} /> : ready && !failure ? <Skeleton label={t("loading")} /> : null}
      <Storage enabled={history} />
    </>
  );
}

function Shown({ summary }: { summary: MetricSummary }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const traffic = useMemo(() => trafficOf(summary), [summary]);
  const [table, setTable] = useState(false);
  const known = [...traffic.rx, ...traffic.tx].some((p) => p.value !== null);
  const { latency, dns } = summary;
  const why = reasonKey(traffic.reasonCode) ?? (summary.window !== "session" && !summary.historyEnabled ? "HISTORY_OFF" : null);
  const dnsWhy = reasonKey(summary.series.find((s) => s.name === "vpn_dns_queries_total")?.reasonCode ?? null);
  const rows = useMemo(() => {
    const tx = new Map(traffic.tx.map((p) => [p.at, p.value]));
    return traffic.rx.map((p) => ({ at: p.at, rx: p.value, tx: tx.get(p.at) ?? null })).slice(-TABLE_ROWS).reverse();
  }, [traffic]);
  const rate = (value: number | null): string => (value === null ? t("gap") : formatRate(value, lang));
  return (
    <>
      <Group title={t("traffic")} text={!known ? undefined : t("trafficText", { step: stepText(summary.resolutionSeconds, t) })}>
        <div className="box">
          {known ? (
            <>
              {summary.window !== "session" && !summary.historyEnabled ? (
                <Alert tone="info" title={t("oldOnly")}>
                  {t("oldOnlyText")}
                </Alert>
              ) : null}
              <TrafficChart traffic={traffic} window={summary.window} lang={lang} />
              <div className="row">
                <Button variant="quiet" aria-expanded={table} onClick={() => setTable((v) => !v)}>
                  {t(table ? "hideTable" : "showTable")}
                </Button>
              </div>
              {table ? (
                <Table
                  caption={traffic.rx.length > TABLE_ROWS ? t("tableLast", { n: TABLE_ROWS }) : t("table")}
                  rows={rows}
                  rowKey={(r) => String(r.at)}
                  columns={[
                    { key: "at", title: t("time"), header: true, cell: (r) => (summary.window === "session" ? formatClock(r.at, lang) : formatDateTime(r.at, lang)) },
                    { key: "rx", title: t("rx"), numeric: true, cell: (r) => rate(r.rx) },
                    { key: "tx", title: t("tx"), numeric: true, cell: (r) => rate(r.tx) },
                  ]}
                />
              ) : null}
            </>
          ) : (
            <EmptyState compact scene={null} title={t(traffic.available ? "noSamples" : (why ?? "notAvailable"))}>
              {traffic.available ? t("noSamplesText") : why ? t(`${why}.text`) : traffic.reasonCode ? reasonText(traffic.reasonCode, lang).next : null}
            </EmptyState>
          )}
        </div>
      </Group>
      <Group title={t("summary")}>
        <dl className="tiles">
          <div className="tile">
            <dt className="tile__label">{t("latency")}</dt>
            {latency.enough && latency.p50Ms !== null ? (
              <>
                <dd className="tile__value">{formatMs(latency.p50Ms, lang)}</dd>
                <dd className="tile__note">
                  {t("p50")}. {latency.p95Ms === null ? "" : t("p95", { p95: formatMs(latency.p95Ms, lang), n: latency.sampleCount })}
                </dd>
              </>
            ) : (
              <>
                <dd className="tile__value">{t("notAvailableShort")}</dd>
                <dd className="tile__note">{latency.sampleCount ? t("fewSamples", { n: latency.sampleCount }) : t("noLatency")}</dd>
              </>
            )}
          </div>
          {(["queries", "blocked"] as const).map((name) => (
            <div key={name} className="tile">
              <dt className="tile__label">{t(name)}</dt>
              <dd className="tile__value">{dns.available && dns[name] !== null ? formatNumber(dns[name], lang) : t("notAvailableShort")}</dd>
              <dd className="tile__note">
                {!dns.available || dns[name] === null ? t(dnsWhy ?? "noDns") : name === "blocked" ? (dns.queries ? (dns.blockedRatio === null ? "" : t("ratio", { p: formatNumber(dns.blockedRatio * 100, lang, 1) })) : t("noQueries")) : ""}
              </dd>
            </div>
          ))}
        </dl>
      </Group>
      <Group title={t("events")}>
        {summary.events.length ? (
          <Table
            hideCaption
            caption={t("events")}
            rows={[...summary.events].reverse()}
            rowKey={(e) => `${e.at}${e.code}`}
            columns={[
              { key: "at", title: t("time"), cell: (e) => formatDateTime(e.at, lang) },
              { key: "code", title: t("event"), header: true, cell: (e) => eventText(e, t, lang) },
            ]}
          />
        ) : (
          <p className="cv-muted">{t("noEvents")}</p>
        )}
      </Group>
    </>
  );
}

function Storage({ enabled }: { enabled: boolean | null }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const toast = useToast();
  const ready = useReady();
  const pending = usePending("history");
  const reading = usePending("diagnostics");
  const clearing = usePending("history:clear");
  const [clear, setClear] = useState(false);
  const [scope, setScope] = useState<"metrics" | "audit" | "all">("metrics");
  const [preview, setPreview] = useState<DiagnosticsPreview | null>(null);
  return (
    <Group title={t("storage")} text={t(enabled ? "storageOn" : "storageOff")}>
      <div className="lines">
        <div className="row row--between">
          <div className="line__text">
            <strong>{t(enabled ? "storageStored" : "storageStopped")}</strong>
            <p className="cv-muted">{t(enabled ? "stopHint" : "startHint")}</p>
          </div>
          <Button
            disabled={!ready || enabled === null}
            pending={pending ? t("working") : null}
            onClick={() =>
              void app.actions.call("history", "preferences.patch", { historyEnabled: !enabled }).then((r) => {
                if (r.ok) app.agent.patch("service", (s) => ({ ...s, preferences: r.value }));
              })
            }
          >
            {t(enabled ? "stop" : "start")}
          </Button>
        </div>
        <div className="row row--between">
          <div className="line__text">
            <strong>{t("clear")}</strong>
            <p className="cv-muted">{t("clearHint")}</p>
          </div>
          <Button variant="danger" disabled={!ready} icon={<Trash2 size={16} aria-hidden="true" />} onClick={() => setClear(true)}>
            {t("clear")}
          </Button>
        </div>
        <div className="row row--between">
          <div className="line__text">
            <strong>{t("diagnostics")}</strong>
            <p className="cv-muted">{t("diagnosticsHint")}</p>
          </div>
          <Button disabled={!ready} pending={reading ? t("working") : null} onClick={() => void app.actions.call("diagnostics", "diagnostics.preview", { includeRecentCodes: true }).then((r) => r.ok && setPreview(r.value))}>
            {t("open")}
          </Button>
        </div>
      </div>
      <FailureOf name="history" />
      <FailureOf name="diagnostics" />
      <Modal
        open={clear}
        title={t("clearTitle")}
        closeLabel={t("close")}
        onClose={() => setClear(false)}
        footer={
          <>
            <Button onClick={() => setClear(false)}>{t("cancel")}</Button>
            <Button
              variant="danger"
              pending={clearing ? t("working") : null}
              onClick={() =>
                void app.actions.call("history:clear", "history.clear", { scope }).then((r) => {
                  if (!r.ok) return;
                  setClear(false);
                  toast(t("cleared"));
                  // The results of the speed test went with it.
                  void app.agent.load("speed");
                })
              }
            >
              {t("clear")}
            </Button>
          </>
        }
      >
        <div className="stack stack--tight">
          <SelectField label={t("scope")} value={scope} onChange={(e) => setScope(e.target.value as typeof scope)}>
            {(["metrics", "audit", "all"] as const).map((s) => (
              <option key={s} value={s}>
                {t(`scope.${s}`)}
              </option>
            ))}
          </SelectField>
          <p>{t("clearText")}</p>
          <FailureOf name="history:clear" />
        </div>
      </Modal>
      {preview ? <Diagnostics preview={preview} onClose={() => setPreview(null)} /> : null}
    </Group>
  );
}

function Diagnostics({ preview, onClose }: { preview: DiagnosticsPreview; onClose: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const toast = useToast();
  const saving = usePending("diagnostics:save");
  const expired = Date.parse(preview.expiresAt) <= clock().now();
  const excluded = preview.excluded.map((x) => (Object.hasOwn(T, `x.${x}`) ? t(`x.${x}` as "x.keys") : x)).join(", ");
  return (
    <Modal
      open
      title={t("diagnostics")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <Button
          variant="primary"
          disabled={expired}
          icon={<Download size={16} aria-hidden="true" />}
          pending={saving ? t("saving") : null}
          onClick={() =>
            void app.actions.run("diagnostics:save", () => app.agent.bridge.saveDiagnostics(preview.previewId)).then((r) => {
              if (!r.ok || !r.value) return;
              toast(t("saved"));
              onClose();
            })
          }
        >
          {t("save")}
        </Button>
      }
    >
      <div className="stack stack--tight">
        <p>{t("diagnosticsText")}</p>
        <Table hideCaption caption={t("diagnostics")} rows={preview.fields} rowKey={(f) => f.name} columns={[{ key: "name", title: t("diagnosticsField"), header: true, cell: (f) => f.name }, { key: "value", title: t("diagnosticsValue"), cell: (f) => f.value }]} />
        <p className="cv-muted">
          {t("excluded", { list: excluded })} {t("size", { n: preview.byteSize })}
        </p>
        {expired ? <Alert tone="wait" title={t("expired")} /> : null}
        <FailureOf name="diagnostics:save" />
      </div>
    </Modal>
  );
}
