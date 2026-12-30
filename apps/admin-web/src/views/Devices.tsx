import { Alert, Badge, Button, Drawer, EmptyState, Fingerprint, Modal, Segmented, SelectField, TextField, useToast, type Tone } from "@cavevpn/ui";
import { ChevronRight, Plus } from "lucide-react";
import { useEffect, useMemo, useState, type FormEvent, type ReactElement } from "react";
import type { Refusal } from "../api/client";
import { deviceFile, isKey, keyCode, readInvite, type Invitation } from "../api/invite";
import type { Device, Enrollment, Group } from "../api/types";
import { Problem, Shown, useNow, useThing, useTools, type OwnKey } from "../shell/context";
import { CopyText, Pairs, QrCode, Section } from "../shell/parts";
import { Cancelled } from "../state/change";
import { useNames } from "../text/names";
import { useFormat, useText } from "../text/text";

const text = {
  title: ["Συσκευές", "Devices"],
  about: ["Κάθε συσκευή έχει δικό της κλειδί. Τίποτα δεν περνά πριν συγκρίνεις τους κωδικούς και στις δύο οθόνες. Η πύλη εξυπηρετεί συσκευές μόνο μέσα στο δίκτυο του σπιτιού.", "Every device has its own key. Nothing passes before you compared the codes on both screens. The gateway serves devices only inside your home network."],
  invite: ["Κάλεσε συσκευή", "Invite a device"],
  joined: ["Ενεργές", "Active"],
  waiting: ["Περιμένουν επιβεβαίωση", "Waiting for confirmation"],
  over: ["Τελειωμένες", "Ended"],
  none: ["Δεν υπάρχει καμία συσκευή ακόμη", "There is no device yet"],
  noneWhy: ["Κάλεσε το κινητό ή τον υπολογιστή σου. Η πρόσκληση δεν περιέχει μυστικό.", "Invite your phone or computer. The invitation holds no secret."],
  connected: ["Συνδεδεμένη", "Connected"],
  idle: ["Ανενεργή", "Inactive"],
  idleSince: ["Ανενεργή, τελευταία φορά {when}", "Inactive, last seen {when}"],
  never: ["Δεν έχει συνδεθεί ακόμη", "Never connected yet"],
  unknown: ["Άγνωστη κατάσταση", "Unknown state"],
  notInForce: ["Δεν ισχύει ακόμη στο σύστημα", "Not in force on the system yet"],
  invited: ["Περιμένει το κλειδί της", "Waiting for its key"],
  pending: ["Περιμένει να επιβεβαιώσει η ίδια", "Waiting for its own confirmation"],
  revoked: ["Ανακλήθηκε {when}", "Revoked {when}"],
  expired: ["Η πρόσκληση έληξε", "The invitation expired"],
  ends: ["λήγει σε {time}", "ends in {time}"],
  close: ["Κλείσιμο", "Close"],
  cancel: ["Άκυρο", "Cancel"],
  // Invitation
  name: ["Όνομα της συσκευής", "Name of the device"],
  nameHint: ["Για παράδειγμα «Κινητό της Άννας».", "For example “Anna's phone”."],
  group: ["Ομάδα", "Group"],
  groupHint: ["Η ομάδα ορίζει από πού βγαίνει στο Internet.", "The group decides where it goes out to the Internet."],
  stay: ["Πόσο θα μείνει", "How long it stays"],
  stayHint: ["Για επισκέπτη διάλεξε χρόνο. Μετά η πρόσβαση σταματά μόνη της και δεν παρατείνεται.", "Choose a time for a guest. Access then ends by itself and cannot be extended."],
  always: ["Χωρίς λήξη", "No end"],
  day: ["Μία ημέρα", "One day"],
  threeDays: ["Τρεις ημέρες", "Three days"],
  week: ["Μία εβδομάδα", "One week"],
  month: ["Τριάντα ημέρες", "Thirty days"],
  leaves: ["Η πρόσβαση λήγει", "Access ends"],
  guestUntil: ["επισκέπτης έως {when}", "guest until {when}"],
  left: ["Η πρόσβαση έληξε {when}", "Access ended {when}"],
  make: ["Φτιάξε πρόσκληση", "Create the invitation"],
  making: ["Φτιάχνεται", "Creating"],
  how: ["Ποια εφαρμογή έχει η συσκευή", "Which app the device uses"],
  cave: ["Cave VPN", "Cave VPN"],
  other: ["Άλλη εφαρμογή WireGuard", "Another WireGuard app"],
  step1: ["1. Δώσε την πρόσκληση", "1. Hand over the invitation"],
  step1Cave: ["Στην εφαρμογή Cave VPN άνοιξε «Συσκευές», πάτησε «Προσθήκη πύλης» και επικόλλησέ την.", "In the Cave VPN app open “Devices”, press “Add gateway” and paste it."],
  scan: ["Στην εφαρμογή WireGuard πάτησε «+» και σκάναρε τον κωδικό. Ό,τι χρειάζεται από την πύλη μπαίνει μόνο του.", "In the WireGuard app press “+” and scan the code. Everything it needs from the gateway fills in by itself."],
  picture: ["Κωδικός QR με τις δημόσιες ρυθμίσεις της πύλης", "QR code with the public settings of the gateway"],
  ownKeys: ["Άνοιξε τη νέα σήραγγα για επεξεργασία, φτιάξε νέα κλειδιά με το κουμπί της εφαρμογής και αποθήκευσε. Ο κωδικός δεν έχει μέσα κλειδί της συσκευής, γι' αυτό δεν συνδέεται πριν από αυτό το βήμα.", "Open the new tunnel for editing, make new keys with the button of the app, and save. The code holds no key of the device, so it cannot connect before this step."],
  file: ["Κατέβασε το αρχείο", "Download the file"],
  fileWhy: ["Για συσκευή χωρίς κάμερα, όπως μια τηλεόραση. Έχει ό,τι και ο κωδικός.", "For a device without a camera, such as a TV. It holds the same as the code."],
  byHand: ["Συμπλήρωσέ τα με το χέρι", "Fill them in by hand"],
  invitation: ["Πρόσκληση", "Invitation"],
  addresses: ["Διευθύνσεις", "Addresses"],
  dns: ["DNS", "DNS"],
  peerKey: ["Δημόσιο κλειδί της πύλης", "Public key of the gateway"],
  endpoint: ["Endpoint", "Endpoint"],
  allowed: ["Allowed IPs", "Allowed IPs"],
  page: ["Διεύθυνση της σελίδας", "Address of the page"],
  step2: ["2. Φέρε το δημόσιο κλειδί της συσκευής", "2. Bring the device's public key"],
  key: ["Δημόσιο κλειδί της συσκευής", "The device's public key"],
  keyHint: ["44 χαρακτήρες με = στο τέλος. Το ιδιωτικό κλειδί μένει πάντα στη συσκευή.", "44 characters with = at the end. The private key always stays on the device."],
  bringKey: ["Πάτησε στην εφαρμογή πάνω στο δημόσιο κλειδί για να αντιγραφεί και στείλ' το εδώ όπως σε βολεύει, για παράδειγμα με ένα μήνυμα στον εαυτό σου. Δεν είναι μυστικό.", "Tap the public key in the app to copy it, and send it here in any way you like, for example in a message to yourself. It is no secret."],
  notKey: ["Αυτό δεν είναι δημόσιο κλειδί WireGuard.", "This is not a WireGuard public key."],
  sameCode: ["Η συσκευή πρέπει να δείχνει αυτόν τον κωδικό", "The device has to show this code"],
  sameKey: ["Η εφαρμογή WireGuard δεν δείχνει κωδικό. Σύγκρινε ολόκληρο το κλειδί με την οθόνη της συσκευής.", "The WireGuard app shows no code. Compare the whole key with the screen of the device."],
  same: ["Είναι ίδιος, δέξου τη συσκευή", "It matches, accept the device"],
  sameKeyYes: ["Είναι ίδιο, δέξου τη συσκευή", "It matches, accept the device"],
  accepting: ["Γίνεται δεκτή", "Accepting"],
  step3: ["3. Επιβεβαίωσε στη συσκευή", "3. Confirm on the device"],
  step3Cave: ["Η εφαρμογή στη συσκευή δείχνει τον κωδικό της πύλης. Πρέπει να είναι αυτός:", "The app on the device shows the gateway's code. It has to be this one:"],
  step3Other: ["Σύνδεσε τη συσκευή και άνοιξε σε αυτήν τη διεύθυνση. Με την κάμερα δεν χρειάζεται να τη γράψεις. Μετά γράψε εκεί τον κωδικό της πύλης:", "Connect the device and open this address on it. With the camera you do not have to type it. Then type the gateway's code there:"],
  pageAt: ["Κωδικός QR με τη διεύθυνση της σελίδας", "QR code with the address of the page"],
  done: ["Η συσκευή «{name}» μπήκε", "“{name}” has joined"],
  doneWhy: ["Βγαίνει στο Internet με τους κανόνες της ομάδας «{group}».", "It goes online with the rules of the group “{group}”."],
  finished: ["Τέλος", "Done"],
  late: ["Η πρόσκληση έληξε", "The invitation expired"],
  lateWhy: ["Κάθε πρόσκληση ισχύει πέντε λεπτά. Φτιάξε νέα.", "An invitation works for five minutes. Create a new one."],
  takeBack: ["Ακύρωσε την πρόσκληση", "Cancel the invitation"],
  // One device
  state: ["Κατάσταση", "State"],
  code: ["Κωδικός συσκευής", "Code of the device"],
  path: ["Διαδρομή", "Path"],
  added: ["Προστέθηκε", "Added"],
  received: ["Έλαβε η πύλη", "Received by the gateway"],
  sent: ["Έστειλε η πύλη", "Sent by the gateway"],
  rename: ["Αποθήκευσε το όνομα", "Save the name"],
  renamed: ["Το όνομα άλλαξε", "The name was changed"],
  saving: ["Αποθηκεύεται", "Saving"],
  move: ["Μετακίνησε τη συσκευή «{name}»", "Move “{name}”"],
  moveDo: ["Δες τη μετακίνηση", "See the move"],
  newKey: ["Νέο κλειδί", "New key"],
  newKeyFor: ["Νέο κλειδί για «{name}»", "New key for “{name}”"],
  newKeyWhy: ["Η συσκευή παίρνει νέα πρόσκληση και φτιάχνει άλλο κλειδί. Το παλιό δουλεύει μέχρι να επιβεβαιώσει με το νέο, και τότε σταματά για πάντα. Αν κάτι δεν πάει καλά, δεν χάνεται τίποτα.", "The device gets a new invitation and makes another key. The old one works until the device has confirmed with the new one, and then stops for good. If something goes wrong, nothing is lost."],
  newKeyStolen: ["Αν το παλιό κλειδί μπορεί να το έχει κάποιος άλλος, ανακάλεσε καλύτερα την πρόσβαση. Αυτό ισχύει αμέσως.", "If somebody else may have the old key, revoke access instead. That works at once."],
  newKeyDone: ["Η συσκευή «{name}» έχει νέο κλειδί", "“{name}” has a new key"],
  newKeyDoneWhy: ["Το παλιό δεν γίνεται πια δεκτό. Στην ομάδα και στα δικαιώματά της δεν άλλαξε τίποτα.", "The old one is no longer accepted. Its group and what it may do did not change."],
  oldTunnel: ["Στην εφαρμογή WireGuard διάγραψε τώρα την παλιά σήραγγα.", "In the WireGuard app you can now delete the old tunnel."],
  oldKeyStays: ["Το νέο κλειδί δεν χρησιμοποιήθηκε, ισχύει το παλιό", "The new key was not used, the old one is in force"],
  step1Again: ["Στην εφαρμογή Cave VPN της συσκευής άνοιξε «Συσκευές», πάτησε «Νέο κλειδί» και επικόλλησέ την.", "In the Cave VPN app on the device open “Devices”, press “New key” and paste it."],
  changeNow: ["Άλλαξε το κλειδί τώρα", "Change the key now"],
  changing: ["Αλλάζει", "Changing"],
  changeNowWhy: ["Αυτός είναι ο υπολογιστής που χρησιμοποιείς, οπότε η εφαρμογή τα κάνει όλα μόνη της.", "This is the computer you are using, so the app does all of it by itself."],
  disconnectFirst: ["Αυτός ο υπολογιστής είναι συνδεδεμένος μέσω της πύλης. Αποσυνδέσου πρώτα, γιατί η σύνδεση στηρίζεται στο παλιό κλειδί.", "This computer is connected through the gateway. Disconnect first, because the connection stands on the old key."],
  revoke: ["Ανακάλεσε την πρόσβαση", "Revoke access"],
  revokeTitle: ["Ανάκληση της συσκευής «{name}»", "Revoke “{name}”"],
  revokeWhat: ["Οι ανοιχτές συνδέσεις της κλείνουν αμέσως και το κλειδί της δεν γίνεται ποτέ ξανά δεκτό. Για να επιστρέψει χρειάζεται νέα πρόσκληση και νέο κλειδί.", "Its open connections end at once and its key is never accepted again. To come back it needs a new invitation and a new key."],
  revokeSelf: ["Αν διαβάζεις αυτή τη σελίδα από αυτή τη συσκευή, βεβαιώσου πρώτα ότι μπαίνεις στην κονσόλα της πύλης. Εκεί δουλεύει η εντολή sudo cavectl devices.", "If you read this page on that very device, first make sure you can reach the gateway's console. The command sudo cavectl devices works there."],
  revoking: ["Ανακαλείται", "Revoking"],
  revokedNow: ["Η πρόσβαση της συσκευής «{name}» ανακλήθηκε", "Access of “{name}” was revoked"],
  thisOne: ["Αυτός ο υπολογιστής", "This computer"],
  revokeThis: ["Αυτός είναι ο υπολογιστής που χρησιμοποιείς. Χάνει αμέσως τη σύνδεσή του με την πύλη και βγαίνεις από τη διαχείριση.", "This is the computer you are using. It loses its connection to the gateway at once, and you leave the administration."],
  forget: ["Αφαίρεσε από τη λίστα", "Remove from the list"],
} as const;

type Say = ReturnType<typeof useText<typeof text>>;

/** Empty when this computer's clock cannot be right. The gateway decides when it is over. */
function countdown(at: string | null, now: number): string {
  const s = at ? Math.ceil((Date.parse(at) - now) / 1000) : 0;
  return s > 0 && s <= 330 ? `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}` : "";
}

function describe(d: Device, say: Say, f: ReturnType<typeof useFormat>, now: number): { tone: Tone; words: string } {
  switch (d.status) {
    case "invited":
    case "pending": {
      const time = countdown(d.expiresAt, now);
      return { tone: "wait", words: `${say(d.status)}${time ? `, ${say("ends", { time })}` : ""}` };
    }
    case "revoked":
      return { tone: "neutral", words: say(d.accessEndsAt && d.endedAt && d.endedAt >= d.accessEndsAt ? "left" : "revoked", { when: d.endedAt ? f.away(d.endedAt, now) : "" }).trim() };
    case "expired":
      return { tone: "neutral", words: say(d.replaces ? "oldKeyStays" : "expired") };
    default:
      if (d.inForce === false) return { tone: "bad", words: say("notInForce") };
      if (d.connected === null) return { tone: "neutral", words: say("unknown") };
      if (d.connected) return { tone: "ok", words: say("connected") };
      return { tone: "neutral", words: d.lastHandshake ? say("idleSince", { when: f.away(d.lastHandshake, now) }) : say("never") };
  }
}

function List({ devices, onOpen }: { devices: readonly Device[]; onOpen: (id: string) => void }): ReactElement {
  const { self } = useTools();
  const say = useText(text);
  const names = useNames();
  const f = useFormat();
  const now = useNow();
  return (
    <ul className="gw-lines">
      {devices.map((d) => {
        const { tone, words } = describe(d, say, f, now);
        return (
          <li key={d.id}>
            <button type="button" className="gw-line" onClick={() => onOpen(d.id)}>
              <span className="gw-line__text">
                <strong>{d.name}</strong>
                <span>
                  {names.group(d.groupId)}
                  {d.replaces && d.status !== "active" ? `, ${say("newKey")}` : null}
                  {isSelf(d, self) ? `, ${say("thisOne")}` : null}
                  {d.accessEndsAt && d.endedAt === null ? `, ${say("guestUntil", { when: f.moment(d.accessEndsAt) })}` : null}
                </span>
              </span>
              <Badge tone={tone}>{words}</Badge>
              <ChevronRight size={18} aria-hidden="true" />
            </button>
          </li>
        );
      })}
    </ul>
  );
}

/** Only the app knows which device it runs on. */
const isSelf = (d: Device, self: string | undefined): boolean => self !== undefined && d.code !== "" && plainCode(d.code) === plainCode(self);
const plainCode = (code: string): string => code.replace(/[^0-9a-f]/gi, "").toUpperCase();

function useCall(): { busy: string; error: Refusal | null; run: (name: string, call: () => Promise<unknown>) => Promise<boolean>; clear: () => void } {
  const { live } = useTools();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState<Refusal | null>(null);
  return {
    busy,
    error,
    clear: () => setError(null),
    run: async (name, call) => {
      setBusy(name);
      setError(null);
      try {
        await call();
        return true;
      } catch (e) {
        if (!(e instanceof Cancelled) && !live.over(e)) setError(e as Refusal);
        return false;
      } finally {
        setBusy("");
      }
    },
  };
}

/** Takes a key and shows its code. The answer has to come from a person who looks at both screens. */
function KeyAndCode({ plain, busy, onAccept }: { plain?: boolean; busy: boolean; onAccept: (key: string, code: string) => void }): ReactElement {
  const say = useText(text);
  const [key, setKey] = useState("");
  const [code, setCode] = useState("");
  const trimmed = key.trim();
  const good = isKey(trimmed);
  useEffect(() => {
    let current = true;
    setCode("");
    if (good) void keyCode(trimmed).then((c) => current && setCode(c));
    return () => void (current = false);
  }, [trimmed, good]);
  return (
    <div className="gw-stack gw-stack--tight">
      <TextField label={say("key")} hint={say("keyHint")} name="public-key" className="gw-mono" value={key} error={trimmed.length >= 44 && !good ? say("notKey") : null} onChange={(event) => setKey(event.target.value)} />
      <div className="gw-stack gw-stack--tight" role="status">
        {code ? (
          <div className="gw-compare">
            <p>{say(plain ? "sameKey" : "sameCode")}</p>
            {plain ? <code className="gw-compare__key">{trimmed}</code> : <Fingerprint value={code} label={say("code")} />}
          </div>
        ) : null}
      </div>
      <Button variant="primary" disabled={!code} pending={busy && say("accepting")} onClick={() => onAccept(trimmed, code)}>
        {say(plain ? "sameKeyYes" : "same")}
      </Button>
    </div>
  );
}

type Kind = "cave" | "other";

/** In minutes. The gateway counts from the invitation. */
const STAYS = [
  ["0", "always"],
  ["1440", "day"],
  ["4320", "threeDays"],
  ["10080", "week"],
  ["43200", "month"],
] as const;

/** Nobody types a key: a picture for a camera, a file for the rest, and the values for whoever wants them. */
function ForOtherApps({ invite }: { invite: Invitation }): ReactElement {
  const { live } = useTools();
  const say = useText(text);
  const content = useMemo(() => deviceFile(invite), [invite]);
  const save = (): void => {
    const url = URL.createObjectURL(new Blob([content], { type: "text/plain" }));
    // The app takes the name of the tunnel from the file, and at most 15 letters.
    Object.assign(document.createElement("a"), { href: url, download: "cavevpn.conf" }).click();
    URL.revokeObjectURL(url);
  };
  return (
    <>
      <p>{say("scan")}</p>
      <QrCode value={content} label={say("picture")} />
      <p>{say("ownKeys")}</p>
      {live.transport.kind === "browser" ? (
        <div className="gw-stack gw-stack--tight">
          <p className="cv-muted">{say("fileWhy")}</p>
          <div>
            <Button onClick={save}>{say("file")}</Button>
          </div>
        </div>
      ) : null}
      <details>
        <summary>{say("byHand")}</summary>
        <Pairs
          items={[
            [say("addresses"), <CopyText value={invite.addresses.join(", ")} label={say("addresses")} />],
            [say("dns"), <CopyText value={invite.dns.join(", ")} label={say("dns")} />],
            [say("peerKey"), <CopyText value={invite.gatewayKey} label={say("peerKey")} />],
            [say("endpoint"), <CopyText value={invite.endpoints[0] ?? ""} label={say("endpoint")} />],
            [say("allowed"), <CopyText value="0.0.0.0/0, ::/0" label={say("allowed")} />],
          ]}
        />
      </details>
    </>
  );
}

function Invite({ groups, started, renew, onClose }: { groups: readonly Group[]; started: Enrollment | null; /** Gets a new key, and is no new device. */ renew?: Device; onClose: () => void }): ReactElement {
  const { live, changes } = useTools();
  const say = useText(text);
  const names = useNames();
  const now = useNow();
  const { data } = useThing("devices");
  const [name, setName] = useState("");
  const [groupId, setGroup] = useState(groups[0]?.id ?? "");
  const [stay, setStay] = useState("0");
  const [made, setMade] = useState<Enrollment | null>(started);
  const [kind, setKind] = useState<Kind>("cave");
  const { busy, error, run } = useCall();
  const invite = useMemo(() => (made ? readInvite(made.invite) : null), [made]);
  const device = made ? (data?.devices.find((d) => d.id === made.device.id) ?? made.device) : null;
  const again = renew !== undefined || device?.replaces !== undefined;
  const status = device?.status;
  const late = status === "expired";
  const left = countdown(device?.expiresAt ?? null, now);

  const make = (event: FormEvent): void => {
    event.preventDefault();
    void run("make", async () => {
      const wish = renew ? { replaces: renew.id } : { name: name.trim(), groupId, ...(stay === "0" ? {} : { stayMinutes: Number(stay) }) };
      setMade(await changes.critical(() => live.client.write<Enrollment>("POST", "/v1/enrollments", wish)));
      await live.refresh("devices", "status");
    });
  };
  const accept = (publicKey: string, fingerprint: string): void =>
    void run("accept", async () => {
      await live.client.write("POST", `/v1/enrollments/${made!.device.id}/confirm`, { publicKey, fingerprint });
      await live.refresh("devices", "status");
    });
  const takeBack = async (): Promise<void> => {
    const ok = await run("back", async () => {
      await live.client.write("DELETE", `/v1/enrollments/${made!.device.id}`);
      // Nobody ever joined with it, so there is nothing to remember.
      await live.client.write("DELETE", `/v1/devices/${made!.device.id}`);
      await live.refresh("devices", "status");
    });
    if (ok) onClose();
  };

  const footer = !made ? (
    <>
      <Button onClick={onClose}>{say("cancel")}</Button>
      <Button variant="primary" type="submit" form="invite" pending={busy === "make" && say("making")}>
        {say("make")}
      </Button>
    </>
  ) : status === "active" ? (
    <Button variant="primary" onClick={onClose}>
      {say("finished")}
    </Button>
  ) : late ? (
    <Button variant="primary" onClick={onClose}>
      {say("close")}
    </Button>
  ) : (
    <Button variant="danger" pending={busy === "back" && say("saving")} onClick={() => void takeBack()}>
      {say("takeBack")}
    </Button>
  );

  return (
    <Modal open title={renew || device?.replaces ? say("newKeyFor", { name: (device ?? renew)!.name }) : device ? device.name : say("invite")} closeLabel={say("close")} onClose={onClose} footer={footer} className="gw-modal--wide">
      <div className="gw-stack">
        <Problem error={error} />
        {!made ? (
          <form id="invite" className="gw-stack" onSubmit={make}>
            {renew ? (
              <>
                <p>{say("newKeyWhy")}</p>
                <p className="cv-muted">{say("newKeyStolen")}</p>
              </>
            ) : (
              <>
                <TextField label={say("name")} hint={say("nameHint")} name="device-name" required maxLength={64} value={name} onChange={(event) => setName(event.target.value)} />
                <SelectField label={say("group")} hint={say("groupHint")} value={groupId} onChange={(event) => setGroup(event.target.value)}>
                  {groups.map((g) => (
                    <option key={g.id} value={g.id}>
                      {names.group(g.id)}: {names.profile(g.profileId)}
                    </option>
                  ))}
                </SelectField>
                <SelectField label={say("stay")} hint={say("stayHint")} value={stay} onChange={(event) => setStay(event.target.value)}>
                  {STAYS.map(([minutes, key]) => (
                    <option key={minutes} value={minutes}>
                      {say(key)}
                    </option>
                  ))}
                </SelectField>
              </>
            )}
          </form>
        ) : status === "active" ? (
          <Alert tone="ok" live="status" title={say(again ? "newKeyDone" : "done", { name: device!.name })}>
            <p>{again ? say("newKeyDoneWhy") : say("doneWhy", { group: names.group(device!.groupId) })}</p>
            {again && kind === "other" ? <p>{say("oldTunnel")}</p> : null}
          </Alert>
        ) : late ? (
          <Alert tone="wait" live="status" title={say("late")}>
            <p>{say("lateWhy")}</p>
            {again ? <p>{say("oldKeyStays")}</p> : null}
          </Alert>
        ) : (
          <>
            <div className="gw-row gw-row--between">
              <Segmented<Kind>
                label={say("how")}
                name="kind"
                value={kind}
                onChange={setKind}
                choices={[
                  { value: "cave", label: say("cave") },
                  { value: "other", label: say("other") },
                ]}
              />
              {left ? <span className="cv-num cv-muted">{say("ends", { time: left })}</span> : null}
            </div>
            {status === "invited" ? (
              <>
                <section className="gw-stack gw-stack--tight">
                  <h3>{say("step1")}</h3>
                  {kind === "cave" || !invite ? (
                    <>
                      <p>{say(again ? "step1Again" : "step1Cave")}</p>
                      <CopyText tall value={made.invite} label={say("invitation")} />
                    </>
                  ) : (
                    <ForOtherApps invite={invite} />
                  )}
                </section>
                <section className="gw-stack gw-stack--tight">
                  <h3>{say("step2")}</h3>
                  {kind === "other" ? <p>{say("bringKey")}</p> : null}
                  <KeyAndCode plain={kind === "other"} busy={busy === "accept"} onAccept={accept} />
                </section>
              </>
            ) : (
              <section className="gw-stack gw-stack--tight">
                <h3>{say("step3")}</h3>
                <p>{say(kind === "cave" ? "step3Cave" : "step3Other")}</p>
                {kind === "other" && invite ? (
                  <>
                    <QrCode small value={`http://${invite.confirm}`} label={say("pageAt")} />
                    <CopyText value={`http://${invite.confirm}`} label={say("page")} />
                  </>
                ) : null}
                <Fingerprint value={made.gatewayCode} label={say("code")} />
              </section>
            )}
          </>
        )}
      </div>
    </Modal>
  );
}

/** The app changes the key of its own computer in one go. */
function OwnNewKey({ device, own, onClose }: { device: Device; own: OwnKey; onClose: () => void }): ReactElement {
  const { live, changes } = useTools();
  const say = useText(text);
  const { busy, error, run } = useCall();
  const [failed, setFailed] = useState<{ title: string; next: string } | null>(null);
  const [done, setDone] = useState(false);
  const change = (): void =>
    void run("change", async () => {
      setFailed(null);
      const made = await changes.critical(() => live.client.write<Enrollment>("POST", "/v1/enrollments", { replaces: device.id }));
      const at = `/v1/enrollments/${made.device.id}`;
      let why: Awaited<ReturnType<OwnKey["change"]>>;
      try {
        why = await own.change(made.invite, async (publicKey, fingerprint) => void (await live.client.write("POST", `${at}/confirm`, { publicKey, fingerprint })));
      } catch (cause) {
        await live.client.write("DELETE", at).catch(() => undefined);
        throw cause;
      }
      // The gateway refuses this when it took the key and only its answer was lost.
      if (why) await live.client.write("DELETE", at).catch(() => undefined);
      setFailed(why);
      setDone(why === null);
      await live.refresh("devices", "status");
    });
  return (
    <Modal
      open
      title={say("newKeyFor", { name: device.name })}
      closeLabel={say("close")}
      onClose={onClose}
      footer={
        done ? (
          <Button variant="primary" onClick={onClose}>
            {say("finished")}
          </Button>
        ) : (
          <>
            <Button onClick={onClose}>{say("cancel")}</Button>
            <Button variant="primary" disabled={own.inUse} pending={busy !== "" && say("changing")} onClick={change}>
              {say("changeNow")}
            </Button>
          </>
        )
      }
    >
      <div className="gw-stack">
        <Problem error={error} />
        {failed ? (
          <Alert tone="bad" live="alert" title={failed.title}>
            <p>{failed.next}</p>
          </Alert>
        ) : null}
        {done ? (
          <Alert tone="ok" live="status" title={say("newKeyDone", { name: device.name })}>
            <p>{say("newKeyDoneWhy")}</p>
          </Alert>
        ) : (
          <>
            <p>
              {say("newKeyWhy")} {say("changeNowWhy")}
            </p>
            <p className="cv-muted">{say("newKeyStolen")}</p>
            {own.inUse ? <Alert tone="wait" title={say("disconnectFirst")} /> : null}
          </>
        )}
      </div>
    </Modal>
  );
}

function Details({ device, groups, onRenew, onClose }: { device: Device; groups: readonly Group[]; onRenew: () => void; onClose: () => void }): ReactElement {
  const { live, changes, self } = useTools();
  const say = useText(text);
  const names = useNames();
  const f = useFormat();
  const now = useNow();
  const toast = useToast();
  const { busy, error, run } = useCall();
  const [name, setName] = useState(device.name);
  const [groupId, setGroup] = useState(device.groupId);
  const [asking, setAsking] = useState(false);
  useEffect(() => setGroup(device.groupId), [device.groupId]);
  const { words, tone } = describe(device, say, f, now);
  const ended = device.status === "revoked" || device.status === "expired";
  const group = groups.find((g) => g.id === device.groupId);
  const after = (): Promise<void> => live.refresh("devices", "status");

  const revoke = async (): Promise<void> => {
    const ok = await run("revoke", async () => {
      await changes.critical(() => live.client.write("POST", `/v1/devices/${device.id}/revoke`));
      await after();
    });
    if (!ok) return;
    setAsking(false);
    toast(say("revokedNow", { name: device.name }));
  };

  return (
    <Drawer open title={device.name} closeLabel={say("close")} onClose={onClose} className="gw-side">
      <div className="gw-stack">
        {asking ? null : <Problem error={error} />}
        <Pairs
          items={[
            [say("state"), <Badge tone={tone}>{words}</Badge>],
            device.code !== "" && [say("code"), <Fingerprint value={device.code} label={say("code")} />],
            [say("group"), names.group(device.groupId)],
            group !== undefined && [say("path"), names.profile(group.profileId)],
            [say("addresses"), device.addresses.join(", ")],
            [say("added"), f.moment(device.createdAt)],
            device.accessEndsAt !== null && !ended && [say("leaves"), f.moment(device.accessEndsAt)],
            device.receivedBytes !== null && !ended && [say("received"), <span className="cv-num">{f.bytes(device.receivedBytes)}</span>],
            device.sentBytes !== null && !ended && [say("sent"), <span className="cv-num">{f.bytes(device.sentBytes)}</span>],
          ]}
        />
        {ended ? (
          <Button
            pending={busy === "forget" && say("saving")}
            onClick={() =>
              void run("forget", async () => {
                await live.client.write("DELETE", `/v1/devices/${device.id}`);
                onClose();
                await after();
              })
            }
          >
            {say("forget")}
          </Button>
        ) : (
          <>
            <form
              className="gw-stack gw-stack--tight"
              onSubmit={(event) => {
                event.preventDefault();
                void run("name", async () => {
                  await live.client.write("PUT", `/v1/devices/${device.id}`, { name: name.trim() });
                  toast(say("renamed"));
                  await after();
                });
              }}
            >
              <TextField label={say("name")} name="device-name" required maxLength={64} value={name} onChange={(event) => setName(event.target.value)} />
              {name.trim() !== device.name ? (
                <Button type="submit" pending={busy === "name" && say("saving")}>
                  {say("rename")}
                </Button>
              ) : null}
            </form>
            {groups.length > 1 ? (
              <div className="gw-stack gw-stack--tight">
                <SelectField label={say("group")} hint={say("groupHint")} value={groupId} onChange={(event) => setGroup(event.target.value)}>
                  {groups.map((g) => (
                    <option key={g.id} value={g.id}>
                      {names.group(g.id)}: {names.profile(g.profileId)}
                    </option>
                  ))}
                </SelectField>
                {groupId !== device.groupId ? <Button onClick={() => void changes.propose(say("move", { name: device.name }), { kind: "device.group", deviceId: device.id, groupId })}>{say("moveDo")}</Button> : null}
              </div>
            ) : null}
            {device.status === "active" ? <Button onClick={onRenew}>{say("newKey")}</Button> : null}
            <Button variant="danger" onClick={() => setAsking(true)}>
              {say("revoke")}
            </Button>
          </>
        )}
      </div>
      <Modal
        open={asking}
        title={say("revokeTitle", { name: device.name })}
        closeLabel={say("close")}
        onClose={() => setAsking(false)}
        footer={
          <>
            <Button onClick={() => setAsking(false)}>{say("cancel")}</Button>
            <Button variant="danger" pending={busy === "revoke" && say("revoking")} onClick={() => void revoke()}>
              {say("revoke")}
            </Button>
          </>
        }
      >
        <div className="gw-stack">
          <Problem error={error} />
          <p>{say("revokeWhat")}</p>
          {self === undefined ? (
            <p className="cv-muted">{say("revokeSelf")}</p>
          ) : isSelf(device, self) ? (
            <Alert tone="wait" title={say("thisOne")}>
              <p>{say("revokeThis")}</p>
            </Alert>
          ) : null}
        </div>
      </Modal>
    </Drawer>
  );
}

export default function Devices(): ReactElement {
  const { live, self, own } = useTools();
  const say = useText(text);
  const { data: status } = useThing("status");
  const [inviting, setInviting] = useState<{ started: Enrollment | null; renew?: Device } | null>(null);
  const [changing, setChanging] = useState<Device | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const { error, run } = useCall();
  /** An invitation can be continued from any window. */
  const goOn = (id: string): void => void run("open", async () => setInviting({ started: await live.client.read<Enrollment>(`/v1/enrollments/${id}`) }));
  const groups = status?.groups ?? [];
  return (
    <div className="gw-page">
      <header className="gw-page__head">
        <h1>{say("title")}</h1>
        <p>{say("about")}</p>
        <Button variant="primary" icon={<Plus size={18} aria-hidden="true" />} disabled={groups.length === 0} onClick={() => setInviting({ started: null })}>
          {say("invite")}
        </Button>
      </header>
      <Problem error={error} />
      <Shown thing="devices" rows={4}>
        {({ devices }) => {
          const joined = devices.filter((d) => d.status === "active");
          const waiting = devices.filter((d) => d.status === "invited" || d.status === "pending");
          const over = devices.filter((d) => d.status === "revoked" || d.status === "expired");
          const chosen = devices.find((d) => d.id === open);
          return (
            <>
              {devices.length === 0 ? (
                <EmptyState scene="empty" title={say("none")}>
                  <p>{say("noneWhy")}</p>
                </EmptyState>
              ) : null}
              {waiting.length > 0 ? (
                <Section title={say("waiting")}>
                  <List devices={waiting} onOpen={goOn} />
                </Section>
              ) : null}
              {joined.length > 0 ? (
                <Section title={say("joined")}>
                  <List devices={joined} onOpen={setOpen} />
                </Section>
              ) : null}
              {over.length > 0 ? (
                <Section title={say("over")}>
                  <List devices={over} onOpen={setOpen} />
                </Section>
              ) : null}
              {chosen ? <Details
                  key={chosen.id}
                  device={chosen}
                  groups={groups}
                  onRenew={() => {
                    setOpen(null);
                    if (own && isSelf(chosen, self)) setChanging(chosen);
                    else setInviting({ started: null, renew: chosen });
                  }}
                  onClose={() => setOpen(null)}
                /> : null}
            </>
          );
        }}
      </Shown>
      {inviting ? <Invite groups={groups} started={inviting.started} {...(inviting.renew ? { renew: inviting.renew } : {})} onClose={() => setInviting(null)} /> : null}
      {changing && own ? <OwnNewKey device={changing} own={own} onClose={() => setChanging(null)} /> : null}
    </div>
  );
}
