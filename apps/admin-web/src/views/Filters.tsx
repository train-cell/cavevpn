import { Alert, Badge, Button, Modal, SelectField, TextField } from "@cavevpn/ui";
import { Plus, Search } from "lucide-react";
import { useState, type FormEvent, type ReactElement } from "react";
import type { Refusal } from "../api/client";
import type { Explanation, Policy, Resolvers, Status } from "../api/types";
import { Problem, Shown, useThing, useTools } from "../shell/context";
import { CopyText, Section } from "../shell/parts";
import { CATEGORIES, useNames } from "../text/names";
import { useFormat, useText } from "../text/text";

const text = {
  title: ["Φίλτρα", "Filters"],
  about: ["Τα ονόματα ελέγχονται μέσα στην πύλη. Κανείς έξω από το σπίτι δεν μαθαίνει τι κόπηκε.", "Names are checked inside the gateway. Nobody outside the house learns what was blocked."],
  why: ["Γιατί κόβεται αυτό", "Why is this blocked"],
  whyAbout: ["Γράψε το όνομα που δεν ανοίγει. Ο έλεγχος γίνεται στις λίστες της πύλης και δεν στέλνει τίποτα στο Internet.", "Enter the name that does not open. The check uses the lists on the gateway and sends nothing to the Internet."],
  domain: ["Όνομα", "Name"],
  path: ["Διαδρομή", "Path"],
  check: ["Έλεγξε", "Check"],
  checking: ["Ελέγχεται", "Checking"],
  free: ["Το «{domain}» δεν κόβεται σε αυτή τη διαδρομή", "“{domain}” is not blocked on this path"],
  freeWhy: ["Αν δεν ανοίγει, η αιτία είναι αλλού: ο ίδιος ο ιστότοπος, η έξοδος ή ένα φίλτρο στη συσκευή.", "If it does not open, the cause is elsewhere: the website itself, the exit, or a filter on the device."],
  except: ["Υπάρχει ήδη εξαίρεση γι' αυτό.", "There is an exception for it already."],
  stopped: ["Το «{domain}» κόβεται", "“{domain}” is blocked"],
  by: ["Το σταματά ο κανόνας «{match}» από: {category}.", "The rule “{match}” stops it, from: {category}."],
  own: ["ο δικός σου κατάλογος", "your own list"],
  noExcept: ["Εδώ δεν γίνεται εξαίρεση.", "No exception is possible here."],
  allow: ["Επίτρεψέ το", "Allow it"],
  allowFor: ["Για πόσο", "For how long"],
  hour: ["1 ώρα", "1 hour"],
  day: ["1 ημέρα", "1 day"],
  week: ["7 ημέρες", "7 days"],
  titleAllow: ["Εξαίρεση για το «{domain}»", "Exception for “{domain}”"],
  exceptions: ["Εξαιρέσεις", "Exceptions"],
  exceptionsAbout: ["Κάθε εξαίρεση λήγει μόνη της. Για κακόβουλα ονόματα δεν υπάρχουν.", "Every exception ends by itself. There are none for malicious names."],
  noExceptions: ["Δεν ισχύει καμία εξαίρεση.", "No exception is in force."],
  until: ["{category}, έως {when}", "{category}, until {when}"],
  end: ["Τερμάτισε", "End"],
  endOf: ["Τερμάτισε την εξαίρεση για το {domain}", "End the exception for {domain}"],
  titleEnd: ["Τέλος της εξαίρεσης για το «{domain}»", "End the exception for “{domain}”"],
  blocked: ["Δικοί σου αποκλεισμοί", "Your own blocks"],
  blockedAbout: ["Ισχύουν σε κάθε διαδρομή, μαζί με τα υποονόματα.", "They hold on every path, subdomains included."],
  noBlocked: ["Δεν έχεις αποκλείσει κανένα όνομα.", "You have not blocked any name."],
  block: ["Απόκλεισε ένα όνομα", "Block a name"],
  titleBlock: ["Αποκλεισμός του «{domain}»", "Block “{domain}”"],
  unblock: ["Αφαίρεσε", "Remove"],
  unblockOf: ["Αφαίρεσε τον αποκλεισμό του {domain}", "Remove the block of {domain}"],
  titleUnblock: ["Τέλος του αποκλεισμού του «{domain}»", "Stop blocking “{domain}”"],
  lists: ["Λίστες", "Lists"],
  listsAbout: ["Ποια φίλτρα ισχύουν, το ορίζει κάθε διαδρομή. Εδώ φαίνεται με ποια δεδομένα.", "Each path decides which filters are on. This shows the data behind them."],
  ready: ["Έτοιμη", "Ready"],
  missing: ["Λείπει", "Missing"],
  rules: ["{n} {n|όνομα|ονόματα}", "{n} {n|name|names}"],
  from: ["Από {source}, άδεια {license}", "From {source}, licence {license}"],
  updated: ["Ενημερώθηκε {when}", "Updated {when}"],
  bring: ["Η πύλη δεν κατεβάζει τίποτα μόνη της. Φέρε το αρχείο σε αυτή και εκτέλεσε:", "The gateway downloads nothing by itself. Bring the file to it and run:"],
  resolver: ["Πάροχος ονομάτων", "Name service"],
  resolverAbout: ["Όσα ονόματα δεν ξέρει η πύλη τα ρωτά κρυπτογραφημένα. Αν δεν απαντήσει, δεν χρησιμοποιεί ποτέ άλλον.", "The gateway asks it over an encrypted line for names it does not know. When it does not answer, no other one is used."],
  policy: ["Τι κρατά ο πάροχος: {url}", "What the operator keeps: {url}"],
  change: ["Δες την αλλαγή", "See the change"],
  titleResolver: ["Πάροχος ονομάτων: {name}", "Name service: {name}"],
  cancel: ["Άκυρο", "Cancel"],
  close: ["Κλείσιμο", "Close"],
} as const;

const TIMES = [
  [60, "hour"],
  [1440, "day"],
  [10080, "week"],
] as const;

function Why({ status }: { status: Status }): ReactElement {
  const { live, changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const used = status.profiles.filter((p) => p.inUse);
  const list = used.length > 0 ? used : status.profiles;
  const [domain, setDomain] = useState("");
  const [profileId, setProfile] = useState(list[0]?.id ?? "");
  const [answer, setAnswer] = useState<(Explanation & { domain: string }) | null>(null);
  const [minutes, setMinutes] = useState("60");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Refusal | null>(null);
  const ask = async (event: FormEvent): Promise<void> => {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(null);
    setAnswer(null);
    const name = domain.trim().toLowerCase();
    try {
      setAnswer({ ...(await live.client.write<Explanation>("POST", "/v1/filters/explain", { domain: name, profileId })), domain: name });
    } catch (e) {
      if (!live.over(e)) setError(e as Refusal);
    }
    setBusy(false);
  };
  return (
    <>
      <form className="gw-inline" onSubmit={(event) => void ask(event)}>
        <TextField label={say("domain")} name="domain" inputMode="url" autoCapitalize="none" required placeholder="example.com" value={domain} onChange={(event) => setDomain(event.target.value)} />
        <SelectField label={say("path")} value={profileId} onChange={(event) => setProfile(event.target.value)}>
          {list.map((p) => (
            <option key={p.id} value={p.id}>
              {names.profile(p.id)}
            </option>
          ))}
        </SelectField>
        <Button type="submit" icon={<Search size={16} aria-hidden="true" />} pending={busy && say("checking")}>
          {say("check")}
        </Button>
      </form>
      <Problem error={error} />
      {answer && !answer.blocked ? (
        <Alert tone="ok" live="status" title={say("free", { domain: answer.domain })}>
          <p>{say(answer.exceptionId ? "except" : "freeWhy")}</p>
        </Alert>
      ) : null}
      {answer?.blocked ? (
        <Alert
          tone="wait"
          live="status"
          title={say("stopped", { domain: answer.domain })}
          actions={
            answer.canExcept ? (
              <div className="gw-inline">
                <SelectField label={say("allowFor")} value={minutes} onChange={(event) => setMinutes(event.target.value)}>
                  {TIMES.map(([m, key]) => (
                    <option key={m} value={m}>
                      {say(key)}
                    </option>
                  ))}
                </SelectField>
                <Button onClick={() => void changes.propose(say("titleAllow", { domain: answer.domain }), { kind: "exception.add", domain: answer.domain, category: answer.category as "ads", minutes: Number(minutes) }, () => setAnswer(null))}>{say("allow")}</Button>
              </div>
            ) : undefined
          }
        >
          <p>{say("by", { match: answer.match, category: answer.category in CATEGORIES ? names.filter(answer.category) : say("own") })}</p>
          {answer.canExcept ? null : <p>{say("noExcept")}</p>}
        </Alert>
      ) : null}
    </>
  );
}

function Exceptions({ policy }: { policy: Policy }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const f = useFormat();
  if (policy.exceptions.length === 0) return <p>{say("noExceptions")}</p>;
  return (
    <ul className="gw-lines">
      {policy.exceptions.map((e) => (
        <li key={e.id} className="gw-row gw-row--between">
          <span className="gw-line__text">
            <strong>{e.domain}</strong>
            <span>{say("until", { category: names.filter(e.category), when: f.moment(e.expiresAt) })}</span>
          </span>
          <Button aria-label={say("endOf", { domain: e.domain })} onClick={() => void changes.propose(say("titleEnd", { domain: e.domain }), { kind: "exception.remove", exceptionId: e.id })}>
            {say("end")}
          </Button>
        </li>
      ))}
    </ul>
  );
}

function Blocked({ policy }: { policy: Policy }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  if (policy.blocked.length === 0) return <p>{say("noBlocked")}</p>;
  return (
    <ul className="gw-lines">
      {policy.blocked.map((domain) => (
        <li key={domain} className="gw-row gw-row--between">
          <strong className="gw-line__text">{domain}</strong>
          <Button aria-label={say("unblockOf", { domain })} onClick={() => void changes.propose(say("titleUnblock", { domain }), { kind: "block.remove", domain })}>
            {say("unblock")}
          </Button>
        </li>
      ))}
    </ul>
  );
}

function BlockForm({ onClose }: { onClose: () => void }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const [domain, setDomain] = useState("");
  return (
    <Modal
      open
      title={say("block")}
      closeLabel={say("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{say("cancel")}</Button>
          <Button variant="primary" type="submit" form="block">
            {say("change")}
          </Button>
        </>
      }
    >
      <form
        id="block"
        onSubmit={(event) => {
          event.preventDefault();
          const name = domain.trim().toLowerCase();
          onClose();
          void changes.propose(say("titleBlock", { domain: name }), { kind: "block.add", domain: name });
        }}
      >
        <TextField label={say("domain")} name="domain" inputMode="url" autoCapitalize="none" required placeholder="example.com" value={domain} onChange={(event) => setDomain(event.target.value)} />
      </form>
    </Modal>
  );
}

function Resolver({ policy, list }: { policy: Policy; list: Resolvers["resolvers"] }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const [id, setId] = useState(policy.resolver);
  const chosen = list.find((r) => r.id === id);
  return (
    <div className="gw-stack gw-stack--tight">
      <div className="gw-inline">
        <SelectField label={say("resolver")} value={id} onChange={(event) => setId(event.target.value)}>
          {list.some((r) => r.id === policy.resolver) ? null : <option value={policy.resolver}>{policy.resolver}</option>}
          {list.map((r) => (
            <option key={r.id} value={r.id}>
              {r.name}
            </option>
          ))}
        </SelectField>
        {id !== policy.resolver && chosen ? (
          <Button variant="primary" onClick={() => void changes.propose(say("titleResolver", { name: chosen.name }), { kind: "resolver.set", resolverId: id })}>
            {say("change")}
          </Button>
        ) : null}
      </div>
      {chosen ? <p className="cv-muted gw-wrap">{say("policy", { url: chosen.policy })}</p> : null}
    </div>
  );
}

export default function Filters(): ReactElement {
  const say = useText(text);
  const names = useNames();
  const f = useFormat();
  const { data: resolvers } = useThing("resolvers");
  const { data: policy } = useThing("policy");
  const [blocking, setBlocking] = useState(false);
  return (
    <div className="gw-page">
      <header className="gw-page__head">
        <h1>{say("title")}</h1>
        <p>{say("about")}</p>
      </header>
      <Section title={say("why")} about={say("whyAbout")}>
        <Shown thing="status" rows={1}>{(status) => <Why status={status} />}</Shown>
      </Section>
      <Section title={say("exceptions")} about={say("exceptionsAbout")}>
        <Shown thing="policy" rows={1}>{(p) => <Exceptions policy={p} />}</Shown>
      </Section>
      <Section title={say("blocked")} about={say("blockedAbout")} actions={<Button icon={<Plus size={18} aria-hidden="true" />} onClick={() => setBlocking(true)}>{say("block")}</Button>}>
        {policy ? <Blocked policy={policy} /> : null}
      </Section>
      <Section title={say("lists")} about={say("listsAbout")}>
        <Shown thing="filters" rows={4}>
          {(data) => (
            <ul className="gw-lines">
              {data.filters.map((x) => (
                <li key={x.category} className="gw-row gw-row--between">
                  <span className="gw-line__text">
                    <strong>{names.filter(x.category)}</strong>
                    {x.state === "ready" ? (
                      <>
                        <span className="cv-num">{say("rules", { n: x.rules })}</span>
                        {x.source ? <span className="gw-wrap">{say("from", { source: x.source, license: x.license || "?" })}</span> : null}
                        {x.updatedAt ? <span>{say("updated", { when: f.moment(x.updatedAt) })}</span> : null}
                      </>
                    ) : null}
                  </span>
                  <Badge tone={x.state === "ready" ? "ok" : "wait"}>{say(x.state === "ready" ? "ready" : "missing")}</Badge>
                </li>
              ))}
            </ul>
          )}
        </Shown>
        <div className="gw-stack gw-stack--tight">
          <p>{say("bring")}</p>
          <CopyText value="sudo cavectl filters import ads list.txt" label="cavectl filters import" />
        </div>
      </Section>
      <Section title={say("resolver")} about={say("resolverAbout")}>
        {policy && resolvers ? <Resolver key={policy.resolver} policy={policy} list={resolvers.resolvers} /> : null}
      </Section>
      {blocking ? <BlockForm onClose={() => setBlocking(false)} /> : null}
    </div>
  );
}
