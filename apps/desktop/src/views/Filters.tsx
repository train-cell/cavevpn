import { useEffect, useRef, useState, type ReactElement } from "react";
import { Download, RefreshCw, Search, Undo2 } from "lucide-react";
import type { DnsExplanation, FilterCategory } from "@cavevpn/contracts";
import { Alert, Badge, Button, Checkbox, Modal, SelectField, Switch, Table, TextField, errorText, reasonText, useToast } from "@cavevpn/ui";
import { go, useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { clock, endOf, useEnds, useTicker } from "../lib/clock";
import { readDomain } from "../lib/domain";
import { formatDateTime, formatDuration, formatMoment, formatNumber } from "../lib/format";
import { texts } from "../lib/text";
import type { Filters as FilterData } from "../state/agent";
import { FailureOf, Group, Loaded, Problem, ReviewDialog, usePolicyChange } from "./parts";

const T = texts({
  who: ["Ποιος απαντά στα ερωτήματα DNS", "Who answers DNS queries"],
  "by.system": ["Το σύστημα, χωρίς φίλτρα του Cave VPN", "The system, without Cave VPN filters"],
  "by.local": ["Αυτός ο υπολογιστής, με τα φίλτρα παρακάτω", "This computer, with the filters below"],
  "by.gateway": ["Η πύλη του σπιτιού", "The home gateway"],
  "by.tunnel": ["Η έξοδος, μέσα στη σήραγγα", "The exit, inside the tunnel"],
  provider: ["Πάροχος για όσα δεν μπλοκάρονται", "Provider for what is not blocked"],
  "sees.REQUESTED_NAMES": ["τα ονόματα που ζητάς", "the names you ask for"],
  "sees.ADDRESS_THE_REQUEST_COMES_FROM": ["τη διεύθυνση από την οποία βγαίνεις", "the address you come out from"],
  providerHint: ["Λαμβάνει κρυπτογραφημένα ερωτήματα. Βλέπει: {sees}.", "It gets encrypted queries. It sees: {sees}."],
  noProvider: ["Δεν έχει επιλεγεί", "Not chosen"],
  policy: ["Πολιτική απορρήτου: {url}", "Privacy policy: {url}"],
  change: ["Αλλαγή παρόχου", "Change provider"],
  use: ["Χρήση αυτού του παρόχου", "Use this provider"],
  categories: ["Κατηγορίες", "Categories"],
  categoriesText: ["Τα φίλτρα δουλεύουν με ονόματα domain. Δεν βλέπουν το περιεχόμενο των σελίδων και δεν μπλοκάρουν διαφημίσεις που έρχονται από το ίδιο domain με το περιεχόμενο.", "Filters work with domain names. They do not see the content of pages, and they cannot block ads that come from the same domain as the content."],
  ads: ["Διαφημίσεις", "Ads"],
  trackers: ["Ιχνηλάτες", "Trackers"],
  phishing: ["Phishing", "Phishing"],
  malware: ["Κακόβουλα domains", "Malicious domains"],
  personal: ["Δικοί σου κανόνες", "Your own rules"],
  "ads.text": ["Δίκτυα διαφημίσεων.", "Advertising networks."],
  "trackers.text": ["Υπηρεσίες που σε παρακολουθούν από σελίδα σε σελίδα.", "Services that follow you from page to page."],
  "phishing.text": ["Σελίδες που μιμούνται άλλες για να πάρουν κωδικούς.", "Pages that copy others to steal passwords."],
  "malware.text": ["Domains που διανέμουν κακόβουλο λογισμικό.", "Domains that spread malicious software."],
  version: ["Έκδοση {v}", "Version {v}"],
  rules: ["{n} {n|κανόνας|κανόνες}", "{n} {n|rule|rules}"],
  rulesUnknown: ["Άγνωστο πλήθος κανόνων", "Unknown number of rules"],
  fetched: ["Ενημερώθηκε {when}", "Updated {when}"],
  neverFetched: ["Χωρίς ενημέρωση", "Never updated"],
  source: ["{source} · {license}", "{source} · {license}"],
  "state.needs-download": ["Χρειάζεται λήψη λίστας", "A list must be downloaded"],
  "state.placeholder": ["Χρειάζεται λήψη λίστας", "A list must be downloaded"],
  "state.downloading": ["Λήψη λίστας…", "Downloading the list…"],
  "state.failed": ["Η λήψη απέτυχε", "The download failed"],
  download: ["Λήψη λίστας", "Download list"],
  update: ["Ενημέρωση", "Update"],
  downloadTitle: ["Λήψη λίστας: {name}", "Download a list: {name}"],
  downloadText: ["Το αρχείο έρχεται από τον εκδότη της λίστας. Ο εκδότης βλέπει την IP σου τη στιγμή της λήψης.", "The file comes from the publisher of the list. The publisher sees your IP at the time of the download."],
  chooseSource: ["Πηγή", "Source"],
  about: ["Περίπου {n} κανόνες", "About {n} rules"],
  noSources: ["Δεν υπάρχει διαθέσιμη πηγή.", "No source is available."],
  on: ["Φίλτρο: {name}", "Filter: {name}"],
  old: ["Παλιά λίστα", "Old list"],
  oldText: ["Η λίστα δεν έχει ανανεωθεί από: {when}. Φιλτράρει κανονικά, αλλά δεν ξέρει ό,τι εμφανίστηκε μετά. Πάτησε «Ενημέρωση» όποτε θέλεις.", "This list was last updated: {when}. It filters as before, but it does not know what has appeared after that. Press “Update” whenever you like."],
  oldShipped: ["Η λίστα που ήρθε με την εφαρμογή έχει παλιώσει. Φιλτράρει κανονικά, αλλά δεν ξέρει ό,τι εμφανίστηκε μετά. Πάτησε «Ενημέρωση» όποτε θέλεις.", "The list that came with the app has become old. It filters as before, but it does not know what has appeared after that. Press “Update” whenever you like."],
  why: ["Γιατί μπλοκάρεται;", "Why is it blocked?"],
  whyText: ["Ρωτά την ίδια μηχανή που αποφασίζει για τα ερωτήματα. Δεν αποθηκεύεται τίποτα από όσα γράφεις.", "Asks the same engine that decides on queries. Nothing you type is stored."],
  domain: ["Domain", "Domain"],
  domainHint: ["Για παράδειγμα example.org", "For example example.org"],
  badDomain: ["Γράψε ένα πλήρες όνομα, όπως example.org.", "Write a full name, such as example.org."],
  ask: ["Έλεγχος", "Check"],
  asking: ["Έλεγχος…", "Checking…"],
  blocked: ["Μπλοκάρεται", "Blocked"],
  allowed: ["Επιτρέπεται", "Allowed"],
  unknown: ["Δεν υπάρχει απάντηση", "No answer"],
  "why.category": ["Κατηγορία", "Category"],
  "why.rule": ["Κανόνας που ταιριάζει", "Matching rule"],
  "why.list": ["Λίστα", "List"],
  "why.exception": ["Ισχύει δική σου εξαίρεση", "One of your exceptions applies"],
  "why.none": ["Κανένας κανόνας δεν το αναφέρει.", "No rule names it."],
  addException: ["Προσωρινή εξαίρεση", "Temporary exception"],
  blockThis: ["Μπλοκάρισμα", "Block it"],
  exceptions: ["Προσωρινές εξαιρέσεις", "Temporary exceptions"],
  exceptionsText: ["Ισχύουν μόνο για διαφημίσεις και ιχνηλάτες και λήγουν μόνες τους.", "They apply only to ads and trackers, and they end on their own."],
  noExceptions: ["Δεν υπάρχει εξαίρεση.", "There is no exception."],
  scopeOne: ["μόνο αυτό το όνομα", "this name only"],
  scopeAll: ["και όλα τα υποονόματα", "and every subdomain"],
  ends: ["Λήγει {when}, σε {left}", "Ends {when}, in {left}"],
  ended: ["Έληξε", "Ended"],
  undo: ["Αναίρεση", "Undo"],
  broken: ["Το Unbound δεν λειτουργεί", "Unbound does not work"],
  brokenText: ["Υπάρχει στον υπολογιστή αλλά δεν απαντά, οπότε τα τοπικά φίλτρα δεν μπορούν να τρέξουν.", "It is on this computer but does not answer, so local filters cannot run."],
  recovery: ["Οδηγίες ανάκτησης", "Recovery steps"],
  exceptionTitle: ["Εξαίρεση για {domain}", "Exception for {domain}"],
  exceptionEffect: ["Όσο ισχύει, διαφημίσεις ή ιχνηλάτες από αυτό το domain θα φορτώνουν σε όλες τις εφαρμογές του υπολογιστή. Το phishing και τα κακόβουλα domains μένουν μπλοκαρισμένα.", "While it lasts, ads or trackers from this domain will load in every app on this computer. Phishing and malicious domains stay blocked."],
  include: ["Και τα υποονόματα", "Subdomains too"],
  includeHint: ["Για παράδειγμα cdn.{domain}", "For example cdn.{domain}"],
  duration: ["Διάρκεια", "Duration"],
  "m.15": ["15 λεπτά", "15 minutes"],
  "m.60": ["1 ώρα", "1 hour"],
  "m.480": ["8 ώρες", "8 hours"],
  "m.1440": ["24 ώρες", "24 hours"],
  until: ["Θα λήξει {when}.", "It will end {when}."],
  create: ["Προσθήκη εξαίρεσης", "Add exception"],
  adding: ["Προσθήκη…", "Adding…"],
  rulesTitle: ["Δικοί σου κανόνες", "Your own rules"],
  rulesText: ["Domains που θέλεις να μπλοκάρονται πάντα.", "Domains that you always want blocked."],
  noRules: ["Δεν έχεις προσθέσει κανόνα.", "You have not added a rule."],
  block: ["Προσθήκη κανόνα", "Add rule"],
  added: ["Ο κανόνας προστέθηκε.", "The rule was added."],
  exceptionAdded: ["Η εξαίρεση προστέθηκε.", "The exception was added."],
  since: ["Από {when}", "Since {when}"],
  scope: ["Εύρος", "Scope"],
  added2: ["Προστέθηκε", "Added"],
  action: ["Ενέργεια", "Action"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
});

const CATEGORIES = ["ads", "trackers", "phishing", "malware"] as const;
const hasList = (category: FilterCategory): boolean => category.listState === "bundled" || category.listState === "downloaded";

/** Without the program that answers, every switch on this page would promise something that cannot happen. */
export function NobodyAnswers(): ReactElement | null {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const service = useAgent((s) => s.service.data?.service ?? null);
  if (!service) return null;
  const program = service.resolverProgram;
  if (program?.state === "broken") {
    return (
      <Alert tone="bad" live="status" title={t("broken")} actions={<Button onClick={() => go(app, "recovery")}>{t("recovery")}</Button>}>
        {t("brokenText")}
      </Alert>
    );
  }
  const code = !program || service.resolver === "missing" ? "DNS_PROGRAM_MISSING" : service.resolver === "port-in-use" ? "DNS_PORT_IN_USE" : null;
  if (!code) return null;
  const { title, next } = reasonText(code, lang);
  return (
    <Alert tone="bad" live="status" title={title}>
      {next}
    </Alert>
  );
}

export default function Filters(): ReactElement {
  return (
    <>
      <NobodyAnswers />
      <Loaded name="filters">
        {(filters) => (
          <>
            <Answers filters={filters} />
            <Categories categories={filters.categories} />
          </>
        )}
      </Loaded>
      <Why />
      <Exceptions />
      <PersonalRules />
    </>
  );
}

/** Who answers the names that no list blocks. Local filters cannot run before the person has chosen. */
export function Answers({ filters }: { filters: FilterData }): ReactElement {
  const t = useText(T);
  const ready = useReady();
  const change = usePolicyChange("resolver");
  const [chosen, setChosen] = useState<string | null>(null);
  const current = chosen ?? filters.resolverId ?? "";
  const provider = filters.providers.find((p) => p.resolverId === current);
  const sees = (provider?.sees ?? []).map((what) => (Object.hasOwn(T, `sees.${what}`) ? t(`sees.${what}` as "sees.REQUESTED_NAMES") : what)).join(", ");
  return (
    <Group title={t("who")} text={t(`by.${filters.answeredBy}`)}>
      <div className="box">
        <SelectField label={t("provider")} value={current} disabled={!ready} hint={provider ? t("providerHint", { sees }) : undefined} onChange={(e) => setChosen(e.target.value || null)}>
          {filters.resolverId === null ? <option value="">{t("noProvider")}</option> : null}
          {filters.providers.map((p) => (
            <option key={p.resolverId} value={p.resolverId}>
              {p.name}
            </option>
          ))}
        </SelectField>
        {provider ? <p className="cv-field__hint">{t("policy", { url: provider.policyUrl })}</p> : null}
        {chosen !== null && chosen !== filters.resolverId ? (
          <div className="row">
            <Button variant="primary" pending={change.checking ? t("asking") : null} onClick={() => void change.check({ kind: "resolver", resolverId: chosen })}>
              {t(filters.resolverId === null ? "use" : "change")}
            </Button>
            <Button onClick={() => setChosen(null)}>{t("cancel")}</Button>
          </div>
        ) : null}
        {change.failure && !change.preview ? <Problem error={change.failure} /> : null}
      </div>
      <ReviewDialog change={change} onApplied={() => setChosen(null)} />
    </Group>
  );
}

function Categories({ categories }: { categories: readonly FilterCategory[] }): ReactElement {
  const t = useText(T);
  const [picking, setPicking] = useState<FilterCategory | null>(null);
  return (
    <Group title={t("categories")} text={t("categoriesText")}>
      <div className="lines">
        {CATEGORIES.map((name) => {
          const category = categories.find((c) => c.category === name);
          return category ? <CategoryLine key={name} category={category} onDownload={() => setPicking(category)} /> : null;
        })}
      </div>
      {picking ? <DownloadDialog category={picking} onClose={() => setPicking(null)} /> : null}
    </Group>
  );
}

function CategoryLine({ category, onDownload }: { category: FilterCategory; onDownload: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const name = category.category as (typeof CATEGORIES)[number];
  const key = `filter:${name}`;
  const pending = usePending(key);
  const valid = hasList(category);
  const now = clock().now();
  // The service decides when. A list that came with the app has no download, so its age counts from the day it was made.
  const old = valid && category.enabled && category.oldSince ? category : null;
  return (
    <div className="category" data-testid={`category-${name}`}>
      <Switch
        label={t(name)}
        hint={t(`${name}.text`)}
        // Without a valid list the category filters nothing, whatever was asked for.
        checked={valid && category.enabled}
        disabled={!ready || !valid}
        pending={pending}
        onChange={(enabled) =>
          void app.actions.call(key, "filters.setCategory", { category: name, enabled }).then((result) => {
            if (result.ok) app.agent.patch("filters", (f) => ({ ...f, categories: f.categories.map((c) => (c.category === name ? result.value : c)) }));
          })
        }
      />
      <div className="row row--between">
        <p>
          {valid ? (
            <>
              <Badge>{t("version", { v: category.version ?? "—" })}</Badge>
              <Badge>{category.ruleCount === null ? t("rulesUnknown") : t("rules", { n: category.ruleCount })}</Badge>
              <Badge>{category.lastGoodFetch ? t("fetched", { when: formatMoment(category.lastGoodFetch, now, lang) }) : t("neverFetched")}</Badge>
              {category.source ? <Badge>{t("source", { source: category.source, license: category.license ?? "—" })}</Badge> : null}
            </>
          ) : (
            <Badge tone={category.listState === "failed" ? "bad" : "wait"}>{t(`state.${category.listState as "failed"}`)}</Badge>
          )}
          {old ? <Badge tone="wait">{t("old")}</Badge> : null}
          {category.listState === "failed" && category.reasonCode ? <span className="cv-muted"> {reasonText(category.reasonCode, lang).title}</span> : null}
        </p>
        {category.availableSources?.length || !valid ? (
          <Button variant="quiet" disabled={!ready || category.listState === "downloading"} icon={valid ? <RefreshCw size={16} aria-hidden="true" /> : <Download size={16} aria-hidden="true" />} onClick={onDownload}>
            {t(valid ? "update" : "download")}
          </Button>
        ) : null}
      </div>
      {old ? <p className="cv-muted">{old.lastGoodFetch ? t("oldText", { when: formatMoment(old.lastGoodFetch, now, lang) }) : t("oldShipped")}</p> : null}
      <FailureOf name={key} />
    </div>
  );
}

function DownloadDialog({ category, onClose }: { category: FilterCategory; onClose: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const sources = category.availableSources ?? [];
  const [sourceId, setSourceId] = useState(sources[0]?.sourceId ?? "");
  const source = sources.find((s) => s.sourceId === sourceId);
  const pending = usePending("filter:download");
  return (
    <Modal
      open
      title={t("downloadTitle", { name: t(category.category as "ads") })}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button
            variant="primary"
            disabled={!source}
            pending={pending ? t("state.downloading") : null}
            onClick={() => void app.actions.call("filter:download", "filters.update", { category: category.category, sourceId }).then((r) => r.ok && (void app.agent.load("filters"), onClose()))}
          >
            {t("download")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        {sources.length === 0 ? <p>{t("noSources")}</p> : null}
        {sources.length ? (
          <SelectField label={t("chooseSource")} value={sourceId} onChange={(e) => setSourceId(e.target.value)}>
            {sources.map((s) => (
              <option key={s.sourceId} value={s.sourceId}>
                {s.name}
              </option>
            ))}
          </SelectField>
        ) : null}
        {source ? (
          <p className="cv-muted">
            {source.license}
            {source.approxRules === null ? "" : ` · ${t("about", { n: source.approxRules })}`}
            <br />
            {source.url}
          </p>
        ) : null}
        <p>{t("downloadText")}</p>
        <FailureOf name="filter:download" />
      </div>
    </Modal>
  );
}

/** The question and the answer live in this component only. They are never stored or logged. */
function Why(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const pending = usePending("dns:explain");
  const [text, setText] = useState("");
  const [bad, setBad] = useState(false);
  const [answer, setAnswer] = useState<DnsExplanation | null>(null);
  const [exception, setException] = useState<string | null>(null);
  const ask = async (): Promise<void> => {
    const name = readDomain(text);
    setBad(name === null);
    if (!name) {
      document.getElementById("why-form")?.querySelector("input")?.focus();
      return;
    }
    const result = await app.actions.call("dns:explain", "dns.explain", { name });
    setAnswer(result.ok ? result.value : null);
  };
  // An exception that ends or a list that changes can turn the answer around. So the
  // answer on the page is asked again, and it is taken away when nobody replies.
  const name = answer?.name ?? null;
  const rules = useAgent((s) => (s.filters.loading || s.exceptions.loading || s.personalRules.loading ? null : [s.filters.data, s.exceptions.data, s.personalRules.data]));
  const basis = useRef(rules);
  useEffect(() => {
    if (rules === null) return undefined;
    const changed = basis.current !== rules;
    basis.current = rules;
    if (!changed || name === null) return undefined;
    let wanted = true;
    const put = (next: DnsExplanation | null): void => {
      if (wanted) setAnswer(next);
    };
    app.agent.bridge.call("dns.explain", { name }).then(put, () => put(null));
    return () => {
      wanted = false;
    };
  }, [app, name, rules]);
  const canExcept = answer?.decision === "blocked" && (answer.category === "ads" || answer.category === "trackers");
  return (
    <Group title={t("why")} text={t("whyText")}>
      <div className="box">
        <form
          id="why-form"
          className="stack stack--tight"
          onSubmit={(event) => {
            event.preventDefault();
            void ask();
          }}
        >
          <TextField label={t("domain")} hint={t("domainHint")} error={bad ? t("badDomain") : null} value={text} onChange={(e) => setText(e.target.value)} />
          <Button type="submit" disabled={!ready || !text.trim()} pending={pending ? t("asking") : null} icon={<Search size={16} aria-hidden="true" />}>
            {t("ask")}
          </Button>
        </form>
        <FailureOf name="dns:explain" />
        <div role="status" data-testid="why-answer">
          {answer ? (
            <Alert
              tone={answer.decision === "blocked" ? "bad" : answer.decision === "allowed" ? "ok" : "neutral"}
              title={`${answer.name}: ${t(answer.decision)}`}
              actions={canExcept ? <Button onClick={() => setException(answer.name)}>{t("addException")}</Button> : null}
            >
              {answer.exceptionId ? <p>{t("why.exception")}</p> : null}
              {answer.matchedRule ? (
                <dl className="pairs">
                  {answer.category ? (
                    <div>
                      <dt>{t("why.category")}</dt>
                      <dd>{t(answer.category)}</dd>
                    </div>
                  ) : null}
                  <div>
                    <dt>{t("why.rule")}</dt>
                    <dd>{answer.matchedRule}</dd>
                  </div>
                  {answer.listSource ? (
                    <div>
                      <dt>{t("why.list")}</dt>
                      <dd>
                        {answer.listSource}
                        {answer.listVersion ? ` (${answer.listVersion})` : ""}
                      </dd>
                    </div>
                  ) : null}
                </dl>
              ) : answer.decision === "allowed" && !answer.exceptionId ? (
                <p>{t("why.none")}</p>
              ) : null}
            </Alert>
          ) : null}
        </div>
      </div>
      {exception ? <ExceptionDialog domain={exception} onClose={() => setException(null)} onAdded={() => void ask()} /> : null}
    </Group>
  );
}

const MINUTES = ["15", "60", "480", "1440"] as const;

function ExceptionDialog({ domain, onClose, onAdded }: { domain: string; onClose: () => void; onAdded: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const toast = useToast();
  const [include, setInclude] = useState(false);
  const [minutes, setMinutes] = useState<(typeof MINUTES)[number]>("60");
  const pending = usePending("exception:add");
  const now = clock().now();
  return (
    <Modal
      open
      title={t("exceptionTitle", { domain })}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button
            variant="primary"
            pending={pending ? t("adding") : null}
            onClick={() =>
              void app.actions.call("exception:add", "exceptions.add", { domain, includeSubdomains: include, categories: ["ads", "trackers"], minutes: Number(minutes) }).then((result) => {
                if (!result.ok) return;
                app.agent.patch("exceptions", (all) => [...all.filter((e) => e.id !== result.value.id), result.value]);
                toast(t("exceptionAdded"));
                onAdded();
                onClose();
              })
            }
          >
            {t("create")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <p>{t("exceptionEffect")}</p>
        <Checkbox label={t("include")} hint={t("includeHint", { domain })} checked={include} onChange={setInclude} />
        <SelectField label={t("duration")} value={minutes} hint={t("until", { when: formatMoment(new Date(now + Number(minutes) * 60_000).toISOString(), now, lang) })} onChange={(e) => setMinutes(e.target.value as (typeof MINUTES)[number])}>
          {MINUTES.map((m) => (
            <option key={m} value={m}>
              {t(`m.${m}`)}
            </option>
          ))}
        </SelectField>
        <FailureOf name="exception:add" />
      </div>
    </Modal>
  );
}

function Exceptions(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const ends = useAgent((s) => s.exceptions.data)?.map((e) => e.expiresAt) ?? [];
  useTicker(ends.length > 0, 10_000);
  useEnds(ends);
  const now = clock().now();
  return (
    <Group title={t("exceptions")} text={t("exceptionsText")}>
      <Loaded name="exceptions" rows={1}>
        {(exceptions) =>
          exceptions.length === 0 ? (
            <p className="cv-muted">{t("noExceptions")}</p>
          ) : (
            <Table
              hideCaption
              caption={t("exceptions")}
              rows={exceptions}
              rowKey={(e) => e.id}
              columns={[
                { key: "domain", title: t("domain"), header: true, cell: (e) => e.domain },
                { key: "scope", title: t("scope"), cell: (e) => `${t(e.includeSubdomains ? "scopeAll" : "scopeOne")} · ${e.categories.map((c) => t(c)).join(", ")}` },
                {
                  key: "ends",
                  title: t("duration"),
                  cell: (e) => {
                    const end = endOf(e.expiresAt, e.createdAt);
                    return end > now ? t("ends", { when: formatMoment(end, now, lang), left: formatDuration(end - now) }) : t("ended");
                  },
                },
                { key: "undo", title: t("action"), cell: (e) => <UndoButton label={`${t("undo")}: ${e.domain}`} disabled={!ready} name={`exception:${e.id}`} run={() => app.actions.call(`exception:${e.id}`, "exceptions.remove", { id: e.id }).then((r) => r.ok && app.agent.patch("exceptions", (all) => all.filter((x) => x.id !== e.id)))} /> },
              ]}
            />
          )
        }
      </Loaded>
    </Group>
  );
}

function UndoButton({ label, name, disabled, run }: { label: string; name: string; disabled: boolean; run: () => Promise<unknown> }): ReactElement {
  const t = useText(T);
  const pending = usePending(name);
  const failure = useFailure(name);
  const lang = useLang();
  return (
    <>
      <Button variant="quiet" aria-label={label} disabled={disabled} pending={pending ? "…" : null} icon={<Undo2 size={16} aria-hidden="true" />} onClick={() => void run()}>
        {t("undo")}
      </Button>
      {failure ? <Badge tone="bad">{errorText(failure, lang).title}</Badge> : null}
    </>
  );
}

function PersonalRules(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const toast = useToast();
  const ready = useReady();
  const [text, setText] = useState("");
  const [include, setInclude] = useState(true);
  const [bad, setBad] = useState(false);
  const pending = usePending("rule:add");
  const add = async (): Promise<void> => {
    const domain = readDomain(text);
    setBad(domain === null);
    if (!domain) {
      document.getElementById("rule-form")?.querySelector("input")?.focus();
      return;
    }
    const result = await app.actions.call("rule:add", "personalRules.add", { domain, includeSubdomains: include });
    if (!result.ok) return;
    app.agent.patch("personalRules", (all) => [...all.filter((r) => r.id !== result.value.id), result.value]);
    setText("");
    toast(t("added"));
  };
  return (
    <Group title={t("rulesTitle")} text={t("rulesText")}>
      <form
        id="rule-form"
        className="box"
        onSubmit={(event) => {
          event.preventDefault();
          void add();
        }}
      >
        <TextField label={t("domain")} hint={t("domainHint")} error={bad ? t("badDomain") : null} value={text} onChange={(e) => setText(e.target.value)} />
        <Checkbox label={t("include")} checked={include} onChange={setInclude} />
        <div className="row">
          <Button type="submit" disabled={!ready || !text.trim()} pending={pending ? t("adding") : null}>
            {t("block")}
          </Button>
        </div>
        <FailureOf name="rule:add" />
      </form>
      <Loaded name="personalRules" rows={1}>
        {(rules) =>
          rules.length === 0 ? (
            <p className="cv-muted">{t("noRules")}</p>
          ) : (
            <Table
              caption={`${t("rulesTitle")}: ${formatNumber(rules.length, lang)}`}
              rows={rules}
              rowKey={(r) => r.id}
              columns={[
                { key: "domain", title: t("domain"), header: true, cell: (r) => r.domain },
                { key: "scope", title: t("scope"), cell: (r) => t(r.includeSubdomains ? "scopeAll" : "scopeOne") },
                { key: "added", title: t("added2"), cell: (r) => formatDateTime(r.createdAt, lang) },
                { key: "undo", title: t("action"), cell: (r) => <UndoButton label={`${t("undo")}: ${r.domain}`} disabled={!ready} name={`rule:${r.id}`} run={() => app.actions.call(`rule:${r.id}`, "personalRules.remove", { id: r.id }).then((x) => x.ok && app.agent.patch("personalRules", (all) => all.filter((o) => o.id !== r.id)))} /> },
              ]}
            />
          )
        }
      </Loaded>
    </Group>
  );
}
