import { Badge, Button, Modal, Segmented, SelectField, Table, TextField } from "@cavevpn/ui";
import { Lock, Plus } from "lucide-react";
import { useState, type FormEvent, type ReactElement } from "react";
import type { Policy, Rule, Status } from "../api/types";
import { Shown, useThing, useTools } from "../shell/context";
import { Section } from "../shell/parts";
import { useNames } from "../text/names";
import { useFormat, useText } from "../text/text";

const text = {
  title: ["Τοπική πρόσβαση", "Local access"],
  about: ["Οι συσκευές που συνδέονται δεν βλέπουν τίποτα στο σπίτι σου. Εδώ ανοίγεις μία υπηρεσία τη φορά.", "Devices that connect see nothing in your home. Here you open one service at a time."],
  rules: ["Τι έχεις ανοίξει", "What you have opened"],
  none: ["Καμία υπηρεσία δεν είναι ανοιχτή.", "No service is open."],
  add: ["Άνοιξε μια υπηρεσία", "Open a service"],
  group: ["Από την ομάδα", "From the group"],
  destination: ["Προς", "To"],
  service: ["Υπηρεσία", "Service"],
  action: ["Ενέργεια", "Action"],
  allowed: ["Επιτρέπεται", "Allowed"],
  duration: ["Διάρκεια", "Duration"],
  reason: ["Αιτιολογία", "Reason"],
  always: ["Μέχρι να την κλείσεις", "Until you close it"],
  until: ["Έως {when}", "Until {when}"],
  ending: ["Τέλος", "End"],
  end: ["Κλείσε", "Close"],
  endOf: ["Κλείσε την πρόσβαση στο {to}", "Close access to {to}"],
  titleAdd: ["Πρόσβαση στο {to}", "Access to {to}"],
  titleEnd: ["Τέλος της πρόσβασης στο {to}", "End access to {to}"],
  address: ["Διεύθυνση στο σπίτι", "Address at home"],
  addressHint: ["Μία συσκευή, για παράδειγμα 192.168.1.20.", "One machine, for example 192.168.1.20."],
  protocol: ["Πρωτόκολλο", "Protocol"],
  port: ["Θύρα", "Port"],
  portHint: ["Για παράδειγμα 445 για αρχεία, 631 για εκτυπωτή, 443 για σελίδα.", "For example 445 for files, 631 for a printer, 443 for a page."],
  why: ["Γιατί τη χρειάζεσαι", "Why you need it"],
  whyHint: ["Μια λέξη αρκεί. Θα τη δεις εδώ σε λίγους μήνες.", "One word is enough. You will read it here in a few months."],
  howLong: ["Για πόσο", "For how long"],
  hour: ["1 ώρα", "1 hour"],
  day: ["1 ημέρα", "1 day"],
  week: ["7 ημέρες", "7 days"],
  see: ["Δες την αλλαγή", "See the change"],
  cancel: ["Άκυρο", "Cancel"],
  close: ["Κλείσιμο", "Close"],
  homeOnly: ["Μόνο ομάδες με διαδρομή μέσω του σπιτιού. Από μια έξοδο δεν υπάρχει δρόμος προς το σπίτι.", "Only groups with a path through the house. An exit has no way back into it."],
  noHome: ["Καμία ομάδα δεν έχει διαδρομή μέσω του σπιτιού, άρα δεν υπάρχει τι να ανοίξεις.", "No group has a path through the house, so there is nothing to open."],
  base: ["Ισχύουν πάντα", "Always in force"],
  baseAbout: ["Αυτές οι εγγυήσεις δεν αλλάζουν από κανέναν πίνακα, ούτε από αυτόν.", "No panel can change these guarantees, this one included."],
  g1: ["Οι συσκευές δεν μιλούν μεταξύ τους", "Devices cannot talk to each other"],
  g1Why: ["Ένα μολυσμένο κινητό δεν φτάνει τον υπολογιστή.", "An infected phone does not reach the computer."],
  g2: ["Κανένας άλλος δρόμος για ονόματα", "No other way for names"],
  g2Why: ["Ερωτήσεις ονομάτων προς άλλους server κόβονται, ώστε τα φίλτρα να ισχύουν.", "Name lookups to other servers are refused, so the filters hold."],
  g3: ["Μια διαδρομή που χάθηκε δεν αντικαθίσταται", "A lost path is not replaced"],
  g3Why: ["Αν πέσει η έξοδος, η ομάδα μένει χωρίς Internet αντί να βγει από το σπίτι.", "When the exit fails, the group is offline instead of going through the house."],
  g4: ["Ο πίνακας δεν ανοίγει από το δίκτυο", "The panel does not open from the network"],
  g4Why: ["Ακούει μόνο μέσα στην πύλη. Από αλλού χρειάζεται SSH ή η εφαρμογή.", "It listens inside the gateway only. From elsewhere it takes SSH or the app."],
  management: ["Διαχείριση του μηχανήματος", "Managing the machine"],
  managementPorts: ["Μένουν ανοιχτές στο τοπικό δίκτυο: {ports}", "They stay open in the local network: {ports}"],
  noPorts: ["Δεν έχει δηλωθεί καμία. Μόνο από την κονσόλα.", "None was declared. Console only."],
  drops: ["Τι κόπηκε", "What was refused"],
  dropsAbout: ["Πακέτα από την εκκίνηση της πύλης. Δεν κρατιέται ποια συσκευή τα έστειλε.", "Packets since the gateway started. Which device sent them is not kept."],
  what: ["Αιτία", "Cause"],
  packets: ["Πακέτα", "Packets"],
  drop_spoofed: ["Ψεύτικη διεύθυνση αποστολέα", "False sender address"],
  drop_neighbour: ["Προς άλλη συσκευή", "To another device"],
  drop_private: ["Προς το τοπικό δίκτυο χωρίς άδεια", "To the local network without permission"],
  drop_dns: ["Ονόματα από άλλον server", "Names from another server"],
  drop_closed: ["Κλειστή διαδρομή", "Closed path"],
  drop_input: ["Προς την ίδια την πύλη", "To the gateway itself"],
  drop_other: ["Άλλο", "Other"],
} as const;

/** The first one that a form offers has an end. Without an end is a choice that somebody makes. */
const DAY = "1440";
const TIMES = [
  ["60", "hour"],
  [DAY, "day"],
  ["10080", "week"],
  ["0", "always"],
] as const;

const target = (r: Rule): string => `${r.destination.includes(":") ? `[${r.destination}]` : r.destination}:${r.service.port}`;

function Rules({ policy }: { policy: Policy }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const f = useFormat();
  if (policy.rules.length === 0) return <p>{say("none")}</p>;
  return (
    <Table
      caption={say("rules")}
      hideCaption
      rows={policy.rules}
      rowKey={(r) => r.id}
      columns={[
        { key: "group", title: say("group"), header: true, cell: (r) => names.group(r.groupId) },
        { key: "to", title: say("destination"), cell: (r) => <span className="cv-num">{r.destination}</span> },
        { key: "service", title: say("service"), cell: (r) => <span className="cv-num">{`${r.service.protocol.toUpperCase()} ${r.service.port}`}</span> },
        { key: "action", title: say("action"), cell: () => <Badge tone="ok">{say("allowed")}</Badge> },
        { key: "until", title: say("duration"), cell: (r) => (r.expiresAt ? say("until", { when: f.moment(r.expiresAt) }) : say("always")) },
        { key: "reason", title: say("reason"), cell: (r) => r.reason },
        {
          key: "end",
          title: say("ending"),
          cell: (r) => (
            <Button aria-label={say("endOf", { to: target(r) })} onClick={() => void changes.propose(say("titleEnd", { to: target(r) }), { kind: "rule.remove", ruleId: r.id })}>
              {say("end")}
            </Button>
          ),
        },
      ]}
    />
  );
}

const homeGroups = (status: Status): Status["groups"] => status.groups.filter((g) => status.profiles.some((p) => p.id === g.profileId && p.mode === "HOME_GATEWAY"));

function RuleForm({ status, onClose }: { status: Status; onClose: () => void }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const groups = homeGroups(status);
  const [groupId, setGroup] = useState(groups[0]?.id ?? "");
  const [destination, setDestination] = useState("");
  const [protocol, setProtocol] = useState<"tcp" | "udp">("tcp");
  const [port, setPort] = useState("");
  const [reason, setReason] = useState("");
  const [minutes, setMinutes] = useState<string>(DAY);
  const submit = (event: FormEvent): void => {
    event.preventDefault();
    const to = destination.trim();
    onClose();
    void changes.propose(say("titleAdd", { to: `${to}:${port}` }), {
      kind: "rule.add",
      groupId,
      destination: to,
      service: { protocol, port: Number(port) },
      reason: reason.trim(),
      ...(minutes === "0" ? { permanent: true as const } : { minutes: Number(minutes) }),
    });
  };
  return (
    <Modal
      open
      title={say("add")}
      closeLabel={say("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{say("cancel")}</Button>
          <Button variant="primary" type="submit" form="rule">
            {say("see")}
          </Button>
        </>
      }
    >
      <form id="rule" className="gw-stack" onSubmit={submit}>
        <SelectField label={say("group")} hint={say("homeOnly")} value={groupId} onChange={(event) => setGroup(event.target.value)}>
          {groups.map((g) => (
            <option key={g.id} value={g.id}>
              {names.group(g.id)}
            </option>
          ))}
        </SelectField>
        <TextField label={say("address")} hint={say("addressHint")} name="address" required value={destination} onChange={(event) => setDestination(event.target.value)} />
        <div className="gw-inline">
          <div className="cv-field">
            <span className="cv-field__label" aria-hidden="true">
              {say("protocol")}
            </span>
            <Segmented
              label={say("protocol")}
              name="protocol"
              value={protocol}
              onChange={setProtocol}
              choices={[
                { value: "tcp", label: "TCP" },
                { value: "udp", label: "UDP" },
              ]}
            />
          </div>
          <TextField label={say("port")} name="port" type="number" inputMode="numeric" min={1} max={65535} required value={port} onChange={(event) => setPort(event.target.value)} />
        </div>
        <p className="cv-field__hint">{say("portHint")}</p>
        <TextField label={say("why")} hint={say("whyHint")} name="reason" required maxLength={64} value={reason} onChange={(event) => setReason(event.target.value)} />
        <SelectField label={say("howLong")} value={minutes} onChange={(event) => setMinutes(event.target.value)}>
          {TIMES.map(([value, key]) => (
            <option key={value} value={value}>
              {say(key)}
            </option>
          ))}
        </SelectField>
      </form>
    </Modal>
  );
}

export default function Access(): ReactElement {
  const say = useText(text);
  const f = useFormat();
  const { data: status } = useThing("status");
  const [adding, setAdding] = useState(false);
  const can = status !== null && homeGroups(status).length > 0;
  return (
    <div className="gw-page">
      <header className="gw-page__head">
        <h1>{say("title")}</h1>
        <p>{say("about")}</p>
        <Button variant="primary" icon={<Plus size={18} aria-hidden="true" />} disabled={!can} onClick={() => setAdding(true)}>
          {say("add")}
        </Button>
        {status && !can ? <p className="cv-muted">{say("noHome")}</p> : null}
      </header>
      <Shown thing="policy" rows={3}>
        {(policy) => (
          <>
            <Section title={say("rules")} wide>
              <Rules policy={policy} />
            </Section>
            <Section title={say("base")} about={say("baseAbout")}>
              <ul className="gw-lines">
                {(["g1", "g2", "g3", "g4"] as const).map((g) => (
                  <li key={g} className="gw-sure">
                    <Lock size={16} aria-hidden="true" />
                    <span className="gw-line__text">
                      <strong>{say(g)}</strong>
                      <span>{say(`${g}Why`)}</span>
                    </span>
                  </li>
                ))}
                <li className="gw-sure">
                  <Lock size={16} aria-hidden="true" />
                  <span className="gw-line__text">
                    <strong>{say("management")}</strong>
                    <span className="cv-num">{policy.management.length > 0 ? say("managementPorts", { ports: policy.management.map((m) => `${m.protocol.toUpperCase()} ${m.port}`).join(", ") }) : say("noPorts")}</span>
                  </span>
                </li>
              </ul>
            </Section>
            {policy.drops ? (
              <Section title={say("drops")} about={say("dropsAbout")}>
                <Table
                  caption={say("drops")}
                  hideCaption
                  rows={Object.entries(policy.drops as Record<string, number>).filter(([k]) => k in text)}
                  rowKey={([k]) => k}
                  columns={[
                    { key: "what", title: say("what"), header: true, cell: ([k]) => say(k as "drop_other") },
                    { key: "n", title: say("packets"), numeric: true, cell: ([, n]) => f.number(n) },
                  ]}
                />
              </Section>
            ) : null}
          </>
        )}
      </Shown>
      {adding && status ? <RuleForm status={status} onClose={() => setAdding(false)} /> : null}
    </div>
  );
}
