import { Badge, Button, Checkbox, ChoiceCards, Menu, Modal, SelectField, Switch, TextField } from "@cavevpn/ui";
import { EllipsisVertical, House, Plus, Server, Tv, Type } from "lucide-react";
import { useState, type FormEvent, type ReactElement } from "react";
import type { ChangeRequest, Exit, Exits, Filters, Group, Profile, Status } from "../api/types";
import { Shown, useNow, useThing, useTools } from "../shell/context";
import { CopyText, Pairs, Section } from "../shell/parts";
import { useNames } from "../text/names";
import { useFormat, useText } from "../text/text";

const text = {
  title: ["Διαδρομές", "Paths"],
  about: ["Μια διαδρομή ορίζει από πού βγαίνει μια ομάδα και ποια ονόματα κόβονται. Κάθε διαδρομή έχει δικό της δίκτυο και δική της υπηρεσία ονομάτων.", "A path decides where a group goes out and which names are blocked. Every path has its own network and its own name service."],
  groups: ["Ομάδες", "Groups"],
  groupsAbout: ["Διάλεξε διαδρομή για κάθε ομάδα. Πριν εφαρμοστεί βλέπεις τι αλλάζει.", "Choose the path of each group. You see what changes before it applies."],
  paths: ["Όλες οι διαδρομές", "All paths"],
  path: ["Διαδρομή", "Path"],
  pathsAbout: ["Μια διαδρομή που δεν χρησιμοποιεί καμία ομάδα δεν τρέχει.", "A path that no group uses is not running."],
  exits: ["Έξοδοι", "Exits"],
  exitsAbout: ["Δικοί σου server ή άλλος πάροχος WireGuard. Τα κλειδιά τους μένουν στην πύλη, γι' αυτό προστίθενται μόνο από την κονσόλα της.", "Your own servers or another WireGuard provider. Their keys stay on the gateway, so they are added on its console only."],
  newPath: ["Νέα διαδρομή", "New path"],
  newGroup: ["Νέα ομάδα", "New group"],
  pathOf: ["Διαδρομή της ομάδας {name}", "Path of {name}"],
  devices: ["{n} {n|συσκευή|συσκευές}", "{n} {n|device|devices}"],
  see: ["Δες την αλλαγή", "See the change"],
  more: ["Ενέργειες για {name}", "Actions for {name}"],
  edit: ["Επεξεργασία", "Edit"],
  remove: ["Διαγραφή", "Delete"],
  titleGroupPath: ["Η ομάδα «{group}» στη διαδρομή «{path}»", "Put “{group}” on the path “{path}”"],
  titleGroupNew: ["Νέα ομάδα «{name}»", "New group “{name}”"],
  titleGroupGone: ["Διαγραφή της ομάδας «{name}»", "Delete the group “{name}”"],
  titlePathNew: ["Νέα διαδρομή «{name}»", "New path “{name}”"],
  titlePathEdit: ["Αλλαγή της διαδρομής «{name}»", "Change the path “{name}”"],
  titlePathGone: ["Διαγραφή της διαδρομής «{name}»", "Delete the path “{name}”"],
  unused: ["Χωρίς χρήση", "Not in use"],
  open: ["Ανοιχτή", "Open"],
  closed: ["Κλειστή", "Closed"],
  unknown: ["Άγνωστη", "Unknown"],
  names: ["{n} {n|ερώτηση|ερωτήσεις} ονομάτων, {b} {b|κομμένη|κομμένες}", "{n} name {n|lookup|lookups}, {b} blocked"],
  kind: ["Από πού βγαίνει", "Where it goes out"],
  home: ["Από το σπίτι", "Through the house"],
  homeWhy: ["Οι ιστότοποι βλέπουν τη διεύθυνση του σπιτιού σου. Η πύλη δουλεύει μόνο μέσα στο δίκτυο του σπιτιού, όχι όταν λείπεις.", "Websites see the address of your home. The gateway works only inside your home network, not while you are away."],
  exit: ["Από μια έξοδο αλλού", "Through an exit elsewhere"],
  exitWhy: ["Οι ιστότοποι βλέπουν την έξοδο. Αν χαθεί, η ομάδα μένει χωρίς Internet. Δεν γυρίζει ποτέ στο σπίτι.", "Websites see the exit. When it is lost the group is offline. It never falls back to the house."],
  exitNone: ["Πρώτα πρόσθεσε μια έξοδο από την κονσόλα της πύλης.", "First add an exit on the gateway's console."],
  dns: ["Μόνο ονόματα", "Names only"],
  dnsWhy: ["Η συσκευή συνεχίζει στο Internet όπως πριν και παίρνει μόνο φιλτραρισμένα ονόματα από την πύλη. Δεν είναι VPN και δεν κρύβει τη διεύθυνση.", "The device stays online as before and takes only filtered names from the gateway. This is not a VPN and hides no address."],
  tv: ["Για τηλεόραση", "For a TV"],
  tvWhy: ["Μόνο ονόματα, με φίλτρο για κακόβουλα. Οι εφαρμογές ταινιών βλέπουν το σπίτι και η μετάδοση στο τοπικό δίκτυο δεν αγγίζεται.", "Names only, with a filter for malicious ones. Film apps see the house, and casting in the local network is not touched."],
  which: ["Έξοδος", "Exit"],
  filters: ["Φίλτρα", "Filters"],
  noList: ["Λείπει η λίστα. Φέρε τη από την κονσόλα.", "The list is missing. Bring it on the console."],
  combined: ["Πλήρης προστασία", "Full protection"],
  combinedWhy: [
    "Έξοδος, ονόματα μέσα στη σήραγγα και όλα τα φίλτρα, χωρίς εξαιρέσεις. Αν λείψει κάτι, η διαδρομή κλείνει αντί να συνεχίσει με λιγότερα.",
    "An exit, names inside the tunnel and every filter, without exceptions. If anything is missing the path closes instead of going on with less.",
  ],
  combinedLists: ["Χρειάζονται οι λίστες και των τεσσάρων φίλτρων.", "It needs the lists of all four filters."],
  name: ["Όνομα", "Name"],
  tvName: ["Τηλεόραση", "TV"],
  cancel: ["Άκυρο", "Cancel"],
  close: ["Κλείσιμο", "Close"],
  own: ["Δικός σου server", "Your own server"],
  other: ["Άλλος πάροχος", "Another provider"],
  carries: ["Μεταφέρει", "Carries"],
  only4: ["Μόνο IPv4. Το IPv6 των συσκευών κόβεται.", "IPv4 only. IPv6 of the devices is refused."],
  only6: ["Μόνο IPv6. Το IPv4 των συσκευών κόβεται.", "IPv6 only. IPv4 of the devices is refused."],
  both: ["IPv4 και IPv6", "IPv4 and IPv6"],
  seen: ["Βλέπουν οι ιστότοποι", "Websites see"],
  unseen: ["Δεν έχει ελεγχθεί. Όρισε υπηρεσία ελέγχου στις ρυθμίσεις.", "Not checked. Set a check service in the settings."],
  declared: ["Δηλωμένη διεύθυνση", "Declared address"],
  endpoint: ["Server", "Server"],
  code: ["Κωδικός κλειδιού", "Key code"],
  valid: ["Ισχύει έως", "Valid until"],
  used: ["Τη χρησιμοποιούν", "Used by"],
  noExits: ["Δεν υπάρχει έξοδος ακόμη.", "There is no exit yet."],
  addOwn: ["Για δικό σου server, εκτέλεσε στην πύλη και ακολούθησε τα βήματα που δείχνει:", "For your own server, run on the gateway and follow the steps it shows:"],
  addFile: ["Για αρχείο από άλλον πάροχο:", "For a file of another provider:"],
} as const;

const FILTERS = ["malware", "phishing", "trackers", "ads"] as const;
type Filter = (typeof FILTERS)[number];
type Kind = "home" | "exit" | "dns" | "tv";

function More({ name, items }: { name: string; items: Parameters<typeof Menu>[0]["items"] }): ReactElement {
  const say = useText(text);
  return (
    <Menu
      items={items}
      trigger={(props) => (
        <button type="button" className="cv-icon-button" aria-label={say("more", { name })} {...props}>
          <EllipsisVertical size={18} aria-hidden="true" />
        </button>
      )}
    />
  );
}

function GroupLine({ group, status }: { group: Group; status: Status }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const [profileId, setProfile] = useState(group.profileId);
  const name = names.group(group.id);
  return (
    <li className="gw-group-line">
      <div className="gw-line__text">
        <strong>{name}</strong>
        <span>{say("devices", { n: group.devices })}</span>
      </div>
      <SelectField label={<span className="cv-hidden">{say("pathOf", { name })}</span>} value={profileId} onChange={(event) => setProfile(event.target.value)}>
        {status.profiles.map((p) => (
          <option key={p.id} value={p.id}>
            {names.profile(p.id)}
          </option>
        ))}
      </SelectField>
      {profileId !== group.profileId ? (
        <Button variant="primary" onClick={() => void changes.propose(say("titleGroupPath", { group: name, path: names.profile(profileId) }), { kind: "group.profile", groupId: group.id, profileId })}>
          {say("see")}
        </Button>
      ) : (
        <More
          name={name}
          items={[{ id: "remove", label: say("remove"), danger: true, disabled: group.devices > 0 || status.groups.length === 1, onSelect: () => void changes.propose(say("titleGroupGone", { name }), { kind: "group.delete", groupId: group.id }) }]}
        />
      )}
    </li>
  );
}

function PathCard({ profile, onEdit }: { profile: Profile; onEdit: () => void }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const name = names.profile(profile.id);
  const gate = profile.gate;
  return (
    <li className="gw-card">
      <div className="gw-row gw-row--between">
        <h3>{name}</h3>
        <More
          name={name}
          items={[
            { id: "edit", label: say("edit"), onSelect: onEdit },
            { id: "remove", label: say("remove"), danger: true, disabled: profile.inUse, onSelect: () => void changes.propose(say("titlePathGone", { name }), { kind: "profile.delete", profileId: profile.id }) },
          ]}
        />
      </div>
      <p>
        {names.mode(profile.mode)}
        {profile.exitId ? `: ${names.exit(profile.exitId)}` : ""}
      </p>
      <p className="cv-muted">{profile.combined ? say("combined") : names.filters(profile.filters)}</p>
      <div className="gw-row gw-row--between">
        <Badge tone={gate === "open" ? "ok" : gate === "closed" ? "bad" : "neutral"}>{say(gate)}</Badge>
        {profile.queries !== null && profile.inUse ? <span className="cv-muted cv-num">{say("names", { n: profile.queries, b: profile.blocked ?? 0 })}</span> : null}
      </div>
    </li>
  );
}

function PathForm({ profile, exits, filters, onClose }: { profile: Profile | null; exits: readonly Exit[]; filters: Filters | null; onClose: () => void }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const [kind, setKind] = useState<Kind>(profile?.mode === "GATEWAY_EXIT" ? "exit" : profile?.mode === "DNS_ONLY" ? "dns" : "home");
  const [name, setName] = useState(profile ? names.profile(profile.id) : "");
  const [picked, setExit] = useState(profile?.exitId ?? "");
  const [chosen, setChosen] = useState<readonly Filter[]>(profile?.filters ?? ["malware"]);
  const [combined, setCombined] = useState(profile?.combined ?? false);
  const ready = (f: Filter): boolean => filters?.filters.find((x) => x.category === f)?.state === "ready";
  const every = FILTERS.every(ready);
  const full = kind === "exit" && combined;
  // The exits may arrive, or one may go, while the form is open. What the list
  // shows as chosen has to be what is sent.
  const exitId = exits.length === 0 || exits.some((e) => e.id === picked) ? picked : exits[0]!.id;

  const choose = (next: Kind): void => {
    setKind(next);
    if (next !== "tv") return;
    setChosen(["malware"]);
    if (name === "") setName(say("tvName"));
  };
  const submit = (event: FormEvent): void => {
    event.preventDefault();
    const mode = kind === "home" ? "HOME_GATEWAY" : kind === "exit" ? "GATEWAY_EXIT" : "DNS_ONLY";
    const list = full ? [...FILTERS] : FILTERS.filter((f) => chosen.includes(f) && ready(f));
    const label = name.trim();
    const way = mode === "GATEWAY_EXIT" ? { exitId, combined: full } : {};
    let request: ChangeRequest;
    if (!profile) request = { kind: "profile.create", name: label, mode, filters: list, ...way };
    else {
      // Only what is different, so a new name does not touch the network.
      const samePath = profile.mode === mode && (mode !== "GATEWAY_EXIT" || (profile.exitId === exitId && profile.combined === full));
      const sameFilters = list.join() === FILTERS.filter((f) => profile.filters.includes(f)).join();
      request = {
        kind: "profile.update",
        profileId: profile.id,
        ...(label !== names.profile(profile.id) ? { name: label } : {}),
        ...(samePath ? {} : { mode, ...way }),
        ...(sameFilters ? {} : { filters: list }),
      };
    }
    onClose();
    void changes.propose(say(profile ? "titlePathEdit" : "titlePathNew", { name: label }), request);
  };

  return (
    <Modal
      open
      title={profile ? names.profile(profile.id) : say("newPath")}
      closeLabel={say("close")}
      onClose={onClose}
      className="gw-modal--wide"
      footer={
        <>
          <Button onClick={onClose}>{say("cancel")}</Button>
          <Button variant="primary" type="submit" form="path">
            {say("see")}
          </Button>
        </>
      }
    >
      <form id="path" className="gw-stack" onSubmit={submit}>
        <div className="gw-stack gw-stack--tight">
          <h3>{say("kind")}</h3>
          <ChoiceCards<Kind>
            label={say("kind")}
            name="kind"
            value={kind}
            onChange={choose}
            choices={[
              { value: "home", label: say("home"), detail: say("homeWhy"), icon: <House size={20} aria-hidden="true" /> },
              { value: "exit", label: say("exit"), detail: say(exits.length > 0 ? "exitWhy" : "exitNone"), icon: <Server size={20} aria-hidden="true" />, disabled: exits.length === 0 },
              { value: "dns", label: say("dns"), detail: say("dnsWhy"), icon: <Type size={20} aria-hidden="true" /> },
              ...(profile ? [] : [{ value: "tv" as const, label: say("tv"), detail: say("tvWhy"), icon: <Tv size={20} aria-hidden="true" /> }]),
            ]}
          />
        </div>
        {kind === "exit" ? (
          <>
            <SelectField label={say("which")} value={exitId} onChange={(event) => setExit(event.target.value)}>
              {exits.map((e) => (
                <option key={e.id} value={e.id}>
                  {e.label}
                </option>
              ))}
            </SelectField>
            <Switch label={say("combined")} hint={say(every ? "combinedWhy" : "combinedLists")} checked={combined} disabled={!every && !combined} onChange={setCombined} />
          </>
        ) : null}
        {full ? null : (
          <fieldset className="gw-stack gw-stack--tight">
            <legend className="gw-legend">{say("filters")}</legend>
            {FILTERS.map((f) => (
              <Checkbox key={f} label={names.filter(f)} hint={ready(f) ? undefined : say("noList")} disabled={!ready(f)} checked={ready(f) && chosen.includes(f)} onChange={(on) => setChosen(on ? [...chosen, f] : chosen.filter((x) => x !== f))} />
            ))}
          </fieldset>
        )}
        <TextField label={say("name")} name="path-name" required maxLength={64} value={name} onChange={(event) => setName(event.target.value)} />
      </form>
    </Modal>
  );
}

function GroupForm({ status, onClose }: { status: Status; onClose: () => void }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const [name, setName] = useState("");
  const [profileId, setProfile] = useState(status.profiles[0]?.id ?? "");
  return (
    <Modal
      open
      title={say("newGroup")}
      closeLabel={say("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{say("cancel")}</Button>
          <Button variant="primary" type="submit" form="group">
            {say("see")}
          </Button>
        </>
      }
    >
      <form
        id="group"
        className="gw-stack"
        onSubmit={(event) => {
          event.preventDefault();
          onClose();
          void changes.propose(say("titleGroupNew", { name: name.trim() }), { kind: "group.create", name: name.trim(), profileId });
        }}
      >
        <TextField label={say("name")} name="group-name" required maxLength={64} value={name} onChange={(event) => setName(event.target.value)} />
        <SelectField label={say("path")} value={profileId} onChange={(event) => setProfile(event.target.value)}>
          {status.profiles.map((p) => (
            <option key={p.id} value={p.id}>
              {names.profile(p.id)}
            </option>
          ))}
        </SelectField>
      </form>
    </Modal>
  );
}

function ExitCards({ exits }: { exits: Exits }): ReactElement {
  const say = useText(text);
  const names = useNames();
  const f = useFormat();
  const now = useNow(10_000);
  return (
    <>
      {exits.exits.length > 0 ? (
        <ul className="gw-lines">
          {exits.exits.map((e) => {
            const ips = [e.seen?.v4, e.seen?.v6].filter(Boolean).join(", ");
            return (
              <li key={e.id} className="gw-stack gw-stack--tight">
                <div className="gw-row gw-row--between">
                  <h3>{e.label}</h3>
                  <Badge>{say(e.ownServer ? "own" : "other")}</Badge>
                </div>
                <Pairs
                  items={[
                    [say("endpoint"), e.endpoint],
                    [say("carries"), say(e.families.length === 2 ? "both" : e.families[0] === "v6" ? "only6" : "only4")],
                    e.expected.length > 0 && [say("declared"), e.expected.join(", ")],
                    [say("seen"), ips && e.seen ? `${ips}, ${f.away(e.seen.observedAt, now)}` : say("unseen")],
                    [say("code"), <code>{e.code}</code>],
                    e.validUntil !== null && [say("valid"), f.moment(e.validUntil)],
                    e.profiles.length > 0 && [say("used"), e.profiles.map(names.profile).join(", ")],
                  ]}
                />
              </li>
            );
          })}
        </ul>
      ) : (
        <p>{say("noExits")}</p>
      )}
      <div className="gw-stack gw-stack--tight">
        <p>{say("addOwn")}</p>
        <CopyText value="sudo cavectl exits prepare" label="cavectl exits prepare" />
        <p>{say("addFile")}</p>
        <CopyText value="sudo cavectl exits import provider.conf" label="cavectl exits import" />
      </div>
    </>
  );
}

export default function Paths(): ReactElement {
  const say = useText(text);
  const { data: filters } = useThing("filters");
  const { data: exits } = useThing("exits");
  const [form, setForm] = useState<{ profile: Profile | null } | null>(null);
  const [grouping, setGrouping] = useState(false);
  const plus = <Plus size={18} aria-hidden="true" />;
  return (
    <div className="gw-page">
      <header className="gw-page__head">
        <h1>{say("title")}</h1>
        <p>{say("about")}</p>
      </header>
      <Shown thing="status" rows={5}>
        {(status) => (
          <>
            <Section title={say("groups")} about={say("groupsAbout")} actions={<Button icon={plus} onClick={() => setGrouping(true)}>{say("newGroup")}</Button>}>
              <ul className="gw-lines">
                {status.groups.map((g) => (
                  <GroupLine key={`${g.id} ${g.profileId}`} group={g} status={status} />
                ))}
              </ul>
            </Section>
            <Section title={say("paths")} about={say("pathsAbout")} actions={<Button icon={plus} onClick={() => setForm({ profile: null })}>{say("newPath")}</Button>}>
              <ul className="gw-cards">
                {status.profiles.map((p) => (
                  <PathCard key={p.id} profile={p} onEdit={() => setForm({ profile: p })} />
                ))}
              </ul>
            </Section>
            {grouping ? <GroupForm status={status} onClose={() => setGrouping(false)} /> : null}
          </>
        )}
      </Shown>
      <Section title={say("exits")} about={say("exitsAbout")}>
        <Shown thing="exits">{(data) => <ExitCards exits={data} />}</Shown>
      </Section>
      {form ? <PathForm profile={form.profile} exits={exits?.exits ?? []} filters={filters} onClose={() => setForm(null)} /> : null}
    </div>
  );
}
