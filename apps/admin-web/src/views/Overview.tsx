import { Alert, Badge, Button, EmptyState, Fingerprint } from "@cavevpn/ui";
import { ChevronRight } from "lucide-react";
import { useState, type ReactElement } from "react";
import type { Refusal } from "../api/client";
import type { Exits, Group, Profile, Status, Verdict } from "../api/types";
import { Cancelled } from "../state/change";
import { Problem, Shown, useNow, useThing, useTools } from "../shell/context";
import { CopyText, Pairs, Section } from "../shell/parts";
import { useNames } from "../text/names";
import { useFormat, useText } from "../text/text";

const text = {
  title: ["Επισκόπηση", "Overview"],
  ready: ["Όλα λειτουργούν", "Everything works"],
  nobody: ["Η πύλη είναι έτοιμη", "The gateway is ready"],
  waiting: ["Μια αλλαγή περιμένει εσένα", "A change is waiting for you"],
  attention: ["Κάτι χρειάζεται προσοχή", "Something needs attention"],
  unknown: ["Η κατάσταση δεν είναι γνωστή", "The state is unknown"],
  readAt: ["Διαβάστηκε από το σύστημα {when}", "Read from the system {when}"],
  notRead: ["Η πύλη δεν έχει απάντηση από το σύστημα.", "The gateway has no answer from the system."],
  paths: ["Από πού βγαίνει κάθε ομάδα", "Where each group goes out"],
  pathsAbout: ["Η γραμμή περνά μόνο όσο η πύλη έχει αποδείξεις ότι η διαδρομή κρατά.", "The line passes only while the gateway has proof that the path holds."],
  online: ["{on} από {n} συνδεδεμένες", "{on} of {n} connected"],
  count: ["{n} {n|συσκευή|συσκευές}", "{n} {n|device|devices}"],
  empty: ["Καμία συσκευή", "No device"],
  sees: ["Οι ιστότοποι βλέπουν", "Websites see"],
  seesHome: ["Τη διεύθυνση του σπιτιού", "The address of the house"],
  seesExit: ["Την έξοδο {exit}", "The exit {exit}"],
  seesNothing: ["Η κίνηση δεν περνά από εδώ. Η πύλη απαντά μόνο ονόματα.", "Traffic does not pass here. The gateway answers names only."],
  declared: ["{ip}, όπως δηλώθηκε", "{ip}, as declared"],
  open: ["Ανοιχτή", "Open"],
  closed: ["Κλειστή", "Closed"],
  held: ["Σε αναμονή", "On hold"],
  unsure: ["Άγνωστο", "Unknown"],
  missing: ["Λείπει: {what}", "Missing: {what}"],
  silent: ["Ο πάροχος ονομάτων δεν απαντά. Όσα είναι ανοιχτά συνεχίζουν, νέα ονόματα δεν ανοίγουν.", "The name service does not answer. What is open goes on, new names do not open."],
  noUse: ["Δεν ελέγχεται όσο δεν έχει συσκευές.", "Not checked while it has no devices."],
  heldTitle: ["Η ομάδα «{name}» περιμένει εσένα", "The group “{name}” is waiting for you"],
  heldWhy: [
    "Γύρισε από μια διαδρομή που έκρυβε το σπίτι σου. Η πύλη δεν της δίνει Internet μέχρι να το εγκρίνεις, για να μη φανεί η διεύθυνσή σου χωρίς να το ξέρεις.",
    "It came back from a path that hid your home. The gateway gives it no Internet until you agree, so your address does not show without you knowing.",
  ],
  reopen: ["Άνοιξέ την με τη διαδρομή «{path}»", "Open it with the path “{path}”"],
  reopening: ["Ανοίγει", "Opening"],
  rules: ["Άλλο πρόγραμμα αλλάζει τους κανόνες της πύλης", "Another program keeps changing the gateway's rules"],
  rulesWhy: ["Η πύλη τους επανέφερε πολλές φορές και σταμάτησε. Βρες το πρόγραμμα που ρυθμίζει το nftables και εκτέλεσε:", "The gateway restored them several times and stopped. Find the program that sets up nftables and run:"],
  tunnel: ["Η σήραγγα της πύλης δεν λειτουργεί", "The gateway's tunnel is down"],
  tunnelWhy: ["Καμία συσκευή δεν μπορεί να συνδεθεί. Στην κονσόλα της πύλης εκτέλεσε:", "No device can connect. On the gateway's console run:"],
  strangers: ["Η σήραγγα δέχεται {n} {n|άγνωστη συσκευή|άγνωστες συσκευές}", "The tunnel accepts {n} unknown {n|device|devices}"],
  strangersWhy: ["Κάποιος τις πρόσθεσε έξω από την πύλη. Για να ισχύσει μόνο η δική σου λίστα, εκτέλεσε:", "Somebody added them outside the gateway. To enforce only your own list, run:"],
  proof: ["Αποδείξεις ανά διαδρομή", "Proof for each path"],
  proofAbout: ["Κάθε έλεγχος έγινε στην ίδια την πύλη. Ό,τι δεν έχει ελεγχθεί λέγεται άγνωστο.", "Each check ran on the gateway itself. What was not checked is called unknown."],
  gateway: ["Η πύλη", "The gateway"],
  code: ["Κωδικός", "Code"],
  address: ["Διεύθυνση για συσκευές", "Address for devices"],
  resolver: ["Πάροχος ονομάτων", "Name service"],
  devices: ["Συσκευές", "Devices"],
  active: ["{n} {n|ενεργή|ενεργές}", "{n} active"],
  version: ["Έκδοση", "Version"],
  noGroups: ["Δεν υπάρχει καμία συσκευή ακόμη", "There is no device yet"],
  noGroupsWhy: ["Κάλεσε την πρώτη για να περάσει από την πύλη.", "Invite the first one to pass through the gateway."],
  invite: ["Κάλεσε συσκευή", "Invite a device"],
} as const;

const CHECKS = {
  tunnel: ["Σήραγγα προς την έξοδο", "Tunnel to the exit"],
  route: ["Καμία άλλη διέξοδος", "No other way out"],
  resolver: ["Ονόματα μέσα στη σήραγγα", "Names inside the tunnel"],
  filters: ["Φίλτρα", "Filters"],
  upstream: ["Κρυπτογραφημένος πάροχος ονομάτων", "Encrypted name service"],
  ipv4: ["IPv4", "IPv4"],
  ipv6: ["IPv6", "IPv6"],
  address: ["Διεύθυνση που βλέπουν οι ιστότοποι", "Address that websites see"],
} as const;

const RESULTS = {
  pass: ["Εντάξει", "OK"],
  refused: ["Δεν υποστηρίζεται, οπότε κόβεται", "Not carried, so it is refused"],
  fail: ["Απέτυχε", "Failed"],
  unknown: ["Άγνωστο", "Unknown"],
  unsupported: ["Δεν αφορά αυτή τη διαδρομή", "Not for this path"],
  without: ["Δεν επιβεβαιώθηκε για {what}", "Not confirmed for {what}"],
} as const;

type Mouth = "open" | "closed" | "held" | "unknown" | "names";

/** The opening of a cave. Open, blocked by rock, or not known. */
function Opening({ state }: { state: Mouth }): ReactElement {
  return (
    <svg className={`gw-mouth gw-mouth--${state}`} width="44" height="44" viewBox="0 0 44 44" aria-hidden="true">
      <path className="gw-mouth__rock" d="M2 40C2 17 9 4 22 4s20 13 20 36Z" />
      <path className="gw-mouth__hole" d="M11 40c0-14 3-22 11-22s11 8 11 22Z" />
      {state === "closed" || state === "held" ? <path className="gw-mouth__stone" d="M14 40c1-7 3-11 8-11s8 4 9 11Z" /> : null}
    </svg>
  );
}

function PathLine({ group, profile, on, exits }: { group: Group; profile: Profile | undefined; on: number | null; exits: Exits | null }): ReactElement {
  const say = useText(text);
  const check = useText(CHECKS);
  const names = useNames();
  const gate = profile?.gate ?? "unknown";
  const mouth: Mouth = group.held ? "held" : gate === "closed" ? "closed" : gate === "unknown" ? "unknown" : profile?.mode === "DNS_ONLY" ? "names" : gate === "open" && profile?.verdict && !profile.verdict.complete && profile.mode === "GATEWAY_EXIT" && profile.verdict.missing.includes("tunnel") ? "closed" : gate === "unused" ? "unknown" : "open";
  const exit = exits?.exits.find((e) => e.id === profile?.exitId);
  const ip = exit?.seen?.v4 ?? exit?.seen?.v6;
  const missing = profile?.verdict?.missing ?? [];
  const silent = gate === "open" && missing.length === 0 && profile?.verdict?.checks.some((c) => c.name === "upstream" && c.result.status === "fail");
  return (
    <li className={`gw-path gw-path--${mouth}`}>
      <div className="gw-path__group">
        <strong>{names.group(group.id)}</strong>
        <span>{group.devices === 0 ? say("empty") : on === null ? say("count", { n: group.devices }) : say("online", { on, n: group.devices })}</span>
      </div>
      <span className="gw-path__line" aria-hidden="true" />
      <div className="gw-path__gate">
        <Opening state={mouth} />
        <Badge tone={mouth === "open" || mouth === "names" ? "ok" : mouth === "unknown" ? "neutral" : mouth === "held" ? "wait" : "bad"}>{say(mouth === "names" ? "open" : mouth === "unknown" ? "unsure" : mouth)}</Badge>
      </div>
      <span className="gw-path__line gw-path__line--out" aria-hidden="true" />
      <div className="gw-path__end">
        {profile?.mode === "DNS_ONLY" ? (
          <span>{say("seesNothing")}</span>
        ) : (
          <>
            <span>{say("sees")}</span>
            <strong>{profile?.mode === "GATEWAY_EXIT" ? say("seesExit", { exit: names.exit(profile.exitId) }) : say("seesHome")}</strong>
            {profile?.mode === "GATEWAY_EXIT" && (ip || exit?.expected[0]) ? <span className="cv-num">{ip ?? say("declared", { ip: exit?.expected[0] ?? "" })}</span> : null}
          </>
        )}
        <span className="cv-muted">{names.profile(group.profileId)}</span>
        {gate === "unused" ? <span className="cv-muted">{say("noUse")}</span> : missing.length > 0 ? <span className="gw-path__missing">{say("missing", { what: missing.map((m) => check(m as keyof typeof CHECKS)).join(", ") })}</span> : silent ? <span className="gw-path__missing">{say("silent")}</span> : null}
      </div>
    </li>
  );
}

function Proof({ name, verdict }: { name: string; verdict: Verdict }): ReactElement {
  const check = useText(CHECKS);
  const result = useText(RESULTS);
  const f = useFormat();
  const newest = verdict.checks.reduce((at, c) => (c.result.at && c.result.at > at ? c.result.at : at), "");
  return (
    <details className="gw-proof">
      <summary>
        <ChevronRight size={16} aria-hidden="true" />
        <span>{name}</span>
        {newest ? <span className="gw-proof__time cv-muted cv-num">{f.time(newest)}</span> : null}
      </summary>
      <ul>
        {verdict.checks.map(({ name: id, result: r }) => (
          <li key={id}>
            <span>{check(id)}</span>
            <Badge tone={r.status === "pass" ? "ok" : r.status === "fail" ? "bad" : "neutral"}>{r.missing?.length ? result("without", { what: r.missing.map((m) => check(m)).join(", ") }) : result(r.code === "refused" ? "refused" : r.status)}</Badge>
          </li>
        ))}
      </ul>
    </details>
  );
}

function Held({ group }: { group: Group }): ReactElement {
  const { live, changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Refusal | null>(null);
  const reopen = async (): Promise<void> => {
    setBusy(true);
    setError(null);
    try {
      await changes.critical(() => live.client.write("POST", `/v1/groups/${group.id}/reopen`));
      await live.refresh("status");
    } catch (e) {
      if (!(e instanceof Cancelled) && !live.over(e)) setError(e as Refusal);
    }
    setBusy(false);
  };
  return (
    <Alert
      tone="wait"
      title={say("heldTitle", { name: names.group(group.id) })}
      actions={
        <Button pending={busy && say("reopening")} onClick={() => void reopen()}>
          {say("reopen", { path: names.profile(group.profileId) })}
        </Button>
      }
    >
      <p>{say("heldWhy")}</p>
      <Problem error={error} />
    </Alert>
  );
}

function Troubles({ status }: { status: Status }): ReactElement | null {
  const say = useText(text);
  const held = status.groups.filter((g) => g.held);
  const trouble = (key: "rules" | "tunnel" | "strangers", command: string, n = 0): ReactElement => (
    <Alert key={key} tone="bad" title={say(key, { n })}>
      <p>{say(`${key}Why`)}</p>
      <CopyText value={command} label={command} />
    </Alert>
  );
  const list = [
    status.tunnelUp === false ? trouble("tunnel", "sudo cavectl doctor") : null,
    status.rulesIntact === false ? trouble("rules", "sudo cavectl doctor") : null,
    status.unknownDevices ? trouble("strangers", "sudo cavectl repair", status.unknownDevices) : null,
    ...held.map((g) => <Held key={g.id} group={g} />),
  ].filter(Boolean);
  return list.length > 0 ? <div className="gw-stack gw-stack--tight">{list}</div> : null;
}

export default function Overview(): ReactElement {
  const { go } = useTools();
  const say = useText(text);
  const names = useNames();
  const f = useFormat();
  const now = useNow();
  const { data: devices } = useThing("devices");
  const { data: exits } = useThing("exits");
  const { data: resolvers } = useThing("resolvers");
  return (
    <div className="gw-page">
      <Shown thing="status" rows={6}>
        {(status) => {
          const nobody = status.devices.active + status.devices.waiting === 0;
          const on = (id: string): number | null => devices?.devices.filter((d) => d.groupId === id && d.status === "active" && d.connected).length ?? null;
          return (
            <>
              <header className="gw-page__head">
                <h1>{say(nobody && status.state === "ready" ? "nobody" : status.state)}</h1>
                <p className="cv-muted">{status.observedAt ? say("readAt", { when: f.away(Math.min(now, Date.parse(status.observedAt)), now) }) : say("notRead")}</p>
              </header>
              <Troubles status={status} />
              <Section title={say("paths")} about={say("pathsAbout")} wide>
                {nobody ? (
                  <EmptyState scene="open" compact title={say("noGroups")} actions={<Button variant="primary" onClick={() => go("devices")}>{say("invite")}</Button>}>
                    <p>{say("noGroupsWhy")}</p>
                  </EmptyState>
                ) : (
                  <ul className="gw-paths">
                    {status.groups.map((g) => (
                      <PathLine key={g.id} group={g} profile={status.profiles.find((p) => p.id === g.profileId)} on={on(g.id)} exits={exits} />
                    ))}
                  </ul>
                )}
              </Section>
              {status.profiles.some((p) => p.verdict) ? (
                <Section title={say("proof")} about={say("proofAbout")}>
                  <div className="gw-lines">
                    {status.profiles.map((p) => (p.verdict ? <Proof key={p.id} name={names.profile(p.id)} verdict={p.verdict} /> : null))}
                  </div>
                </Section>
              ) : null}
              <Section title={say("gateway")}>
                <Pairs
                  items={[
                    [say("devices"), `${say("active", { n: status.devices.active })}${status.devices.connected === null ? "" : `, ${say("online", { on: status.devices.connected, n: status.devices.active })}`}`],
                    [say("code"), <Fingerprint value={status.code} label={say("code")} />],
                    [say("address"), status.endpoints.join(", ")],
                    [say("resolver"), resolvers?.resolvers.find((r) => r.id === status.resolver)?.name ?? status.resolver],
                    [say("version"), status.version],
                  ]}
                />
              </Section>
            </>
          );
        }}
      </Shown>
    </div>
  );
}
