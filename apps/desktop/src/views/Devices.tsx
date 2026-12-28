import { useCallback, useEffect, useRef, useState, type ReactElement } from "react";
import { FileUp, KeyRound, LogOut, Plus, RefreshCw, Unplug } from "lucide-react";
import type { Capabilities, GatewayBinding } from "@cavevpn/contracts";
import { Alert, Badge, Button, Checkbox, Fingerprint, Modal, Skeleton, Table, TextArea, TextField, reasonText, type Tone } from "@cavevpn/ui";
import { reload, useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { clock } from "../lib/clock";
import { formatDateTime, formatMoment } from "../lib/format";
import { createStore, useStore } from "../lib/store";
import { texts } from "../lib/text";
import type { Gateway } from "../state/agent";
import { askGateway, newKey, readAudit, readDevices, readGroups, type AuditEvent, type GatewayDevice, type GatewayGroup } from "../state/gatewayAdmin";
import { FailureOf, Group, Loaded, Problem } from "./parts";

const T = texts({
  this: ["Αυτός ο υπολογιστής", "This computer"],
  thisText: ["Τι μπορεί να κάνει το Cave VPN εδώ και τι έχει επιβεβαιωθεί.", "What Cave VPN can do here and what has been confirmed."],
  platform: ["Σύστημα", "System"],
  service: ["Έκδοση υπηρεσίας", "Service version"],
  capabilities: ["Δυνατότητες", "Abilities"],
  ability: ["Δυνατότητα", "Ability"],
  state: ["Κατάσταση", "State"],
  checked: ["Έλεγχος", "Checked"],
  verified: ["Επιβεβαιώθηκε", "Confirmed"],
  configured: ["Έτοιμη, χωρίς επιβεβαίωση", "Set up, not confirmed"],
  supported: ["Υποστηρίζεται, δεν έχει ρυθμιστεί", "Supported, not set up"],
  unsupported: ["Δεν υποστηρίζεται εδώ", "Not supported here"],
  never: ["Ποτέ", "Never"],
  "c.strict-killswitch": ["Αποκλεισμός διαρροών", "Leak block"],
  "c.ipv6-egress": ["Έξοδος IPv6", "IPv6 exit"],
  "c.local-filter": ["Τοπικά φίλτρα DNS", "Local DNS filters"],
  "c.wireguard": ["WireGuard", "WireGuard"],
  "c.secret-store": ["Ασφαλής φύλαξη κλειδιών", "Secure key storage"],
  "c.untrusted-wifi": ["Αναγνώριση άγνωστου Wi-Fi", "Unknown Wi-Fi detection"],
  "c.tray": ["Εικονίδιο στη γραμμή συστήματος", "Tray icon"],
  gateway: ["Πύλη σπιτιού", "Home gateway"],
  noGateway: ["Δεν έχεις πύλη", "You have no gateway"],
  noGatewayText: ["Η πύλη είναι ένα μικρό Linux στο σπίτι σου. Από έξω, η κίνησή σου περνά από εκεί με τα φίλτρα της και οι ιστοσελίδες βλέπουν την IP του σπιτιού. Είναι προαιρετική.", "A gateway is a small Linux machine in your home. From outside, your traffic goes through it with its filters, and websites see your home IP. It is optional."],
  add: ["Προσθήκη πύλης", "Add gateway"],
  "g.active": ["Συνδεδεμένη πύλη", "Linked gateway"],
  "g.pending": ["Περιμένει έγκριση στην πύλη", "Waiting for approval on the gateway"],
  "g.revoked": ["Η πρόσβαση ανακλήθηκε", "Access was revoked"],
  "g.expired": ["Η πρόσβαση έληξε", "Access has expired"],
  expires: ["Λήξη", "Expires"],
  noExpiry: ["Χωρίς λήξη", "No expiry"],
  group: ["Ομάδα", "Group"],
  gatewayPrint: ["Αποτύπωμα πύλης", "Gateway fingerprint"],
  devicePrint: ["Αποτύπωμα αυτού του υπολογιστή", "Fingerprint of this computer"],
  comparePending: ["Στην πύλη, σύγκρινε το αποτύπωμα αυτού του υπολογιστή και έγκρινέ τον. Μετά επιβεβαίωσε εδώ ότι και το αποτύπωμα της πύλης είναι ίδιο με αυτό που γράφει η κονσόλα της.", "On the gateway, compare the fingerprint of this computer and approve it. Then confirm here that the gateway fingerprint is the same as the one on its console."],
  matches: ["Τα αποτυπώματα είναι ίδια", "The fingerprints match"],
  leave: ["Αποσύνδεση από την πύλη", "Leave the gateway"],
  leaveText: ["Αυτός ο υπολογιστής θα ξεχάσει την πύλη «{name}». Προφίλ που περνούν από αυτήν δεν θα συνδέονται.", "This computer will forget the gateway “{name}”. Profiles that go through it will not connect."],
  again: ["Νέα πρόσκληση", "New invitation"],
  // Enrolment
  enrol: ["Προσθήκη πύλης", "Add a gateway"],
  step1: ["Πρόσκληση", "Invitation"],
  step2: ["Έλεγχος", "Check"],
  inviteText: ["Δημιούργησε μια πρόσκληση στην πύλη και φέρ' την εδώ ως αρχείο ή ως κείμενο. Η πρόσκληση δεν περιέχει κλειδιά.", "Create an invitation on the gateway and bring it here as a file or as text. The invitation holds no keys."],
  file: ["Επιλογή αρχείου", "Choose file"],
  paste: ["Ή επικόλλησε το κείμενο", "Or paste the text"],
  next: ["Συνέχεια", "Continue"],
  reading: ["Έλεγχος…", "Checking…"],
  offer: ["Η πρόσκληση είναι από την πύλη «{name}» και ισχύει έως {when}.", "The invitation is from the gateway “{name}” and is valid until {when}."],
  compare: ["Σύγκρινε το αποτύπωμα με αυτό που δείχνει η κονσόλα της πύλης. Αν διαφέρει έστω και ένα ψηφίο, σταμάτα.", "Compare the fingerprint with the one on the gateway console. If even one digit differs, stop."],
  same: ["Είναι ίδιο", "It is the same"],
  deviceName: ["Όνομα αυτού του υπολογιστή στην πύλη", "Name of this computer on the gateway"],
  register: ["Εγγραφή", "Register"],
  registering: ["Εγγραφή…", "Registering…"],
  noOffer: ["Η πρόσκληση δεν περιέχει στοιχεία πύλης.", "The invitation holds no gateway details."],
  // Administration
  admin: ["Διαχείριση πύλης", "Gateway administration"],
  adminText: ["Μόνο ο διαχειριστής βλέπει τις άλλες συσκευές. Ο κωδικός πηγαίνει στην πύλη και δεν αποθηκεύεται εδώ.", "Only the administrator sees the other devices. The password goes to the gateway and is not stored here."],
  password: ["Κωδικός διαχειριστή", "Administrator password"],
  signIn: ["Είσοδος διαχειριστή", "Administrator sign-in"],
  signingIn: ["Είσοδος…", "Signing in…"],
  wrong: ["Ο κωδικός δεν έγινε δεκτός", "The password was not accepted"],
  wrongText: ["Έλεγξέ τον και δοκίμασε ξανά. Μετά από πολλές προσπάθειες η πύλη περιμένει λίγο.", "Check it and try again. After many tries the gateway waits for a while."],
  ssh: ["Πρόσβαση μέσω SSH (προαιρετικά)", "Access over SSH (optional)"],
  sshHint: ["Για παράδειγμα admin@192.168.1.2, όταν η πύλη δέχεται διαχείριση μόνο τοπικά.", "For example admin@192.168.1.2, when the gateway accepts administration only locally."],
  signOut: ["Έξοδος διαχειριστή", "Sign out"],
  session: ["Η συνεδρία λήγει {when}.", "The session ends {when}."],
  devices: ["Συσκευές", "Devices"],
  noDevices: ["Δεν υπάρχει εγγεγραμμένη συσκευή.", "No device is registered."],
  name: ["Όνομα", "Name"],
  policy: ["Πολιτική", "Policy"],
  "d.pending": ["Περιμένει έγκριση", "Waiting for approval"],
  "d.active": ["Εγκεκριμένη", "Approved"],
  "d.revoked": ["Ανακλήθηκε", "Revoked"],
  "d.expired": ["Έληξε", "Expired"],
  "d.unknown": ["Άγνωστη", "Unknown"],
  you: ["αυτός ο υπολογιστής", "this computer"],
  action: ["Ενέργεια", "Action"],
  approve: ["Έγκριση", "Approve"],
  approveTitle: ["Έγκριση συσκευής", "Approve a device"],
  approveText: ["Σύγκρινε το αποτύπωμα με αυτό που δείχνει η ίδια η συσκευή «{name}».", "Compare the fingerprint with the one that the device “{name}” shows."],
  revoke: ["Ανάκληση", "Revoke"],
  revokeTitle: ["Ανάκληση συσκευής", "Revoke a device"],
  revokeText: ["Η συσκευή «{name}» θα χάσει αμέσως την πρόσβαση και οι ανοιχτές συνδέσεις της θα κλείσουν. Για να επιστρέψει χρειάζεται νέα πρόσκληση.", "The device “{name}” will lose access at once and its open connections will close. It needs a new invitation to come back."],
  revokeSelf: ["Αυτός είναι ο υπολογιστής που χρησιμοποιείς. Μετά την ανάκληση δεν θα μπορείς να διαχειριστείς την πύλη από εδώ.", "This is the computer you are using. After you revoke it you cannot manage the gateway from here."],
  console: ["Έχω ελέγξει ότι μπαίνω στην τοπική κονσόλα της πύλης", "I have checked that I can open the local console of the gateway"],
  working: ["Αποστολή…", "Sending…"],
  events: ["Τελευταία συμβάντα", "Latest events"],
  noEvents: ["Δεν υπάρχουν συμβάντα.", "There are no events."],
  when: ["Ώρα", "Time"],
  event: ["Συμβάν", "Event"],
  result: ["Αποτέλεσμα", "Result"],
  "e.session.login": ["Είσοδος διαχειριστή", "Administrator sign-in"],
  "e.enrollment.create": ["Νέα πρόσκληση", "New invitation"],
  "e.enrollment.confirm": ["Έγκριση συσκευής", "Device approved"],
  "e.device.rotate_key": ["Αλλαγή κλειδιού συσκευής", "Device key changed"],
  "e.device.revoke": ["Ανάκληση συσκευής", "Device revoked"],
  "e.group.update": ["Αλλαγή ομάδας", "Group changed"],
  "e.change.apply": ["Εφαρμογή αλλαγής", "Change applied"],
  "e.change.confirm": ["Επιβεβαίωση αλλαγής", "Change confirmed"],
  "e.change.rollback": ["Επιστροφή αλλαγής", "Change rolled back"],
  ok: ["Έγινε", "Done"],
  denied: ["Απορρίφθηκε", "Denied"],
  refresh: ["Ανανέωση", "Refresh"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
});

type Key = keyof typeof T;
const known = (key: string): key is Key => Object.hasOwn(T, key);

export default function Devices(): ReactElement {
  return (
    <>
      <ThisComputer />
      <Loaded name="gateway">{(gateway) => <GatewayPart gateway={gateway} />}</Loaded>
    </>
  );
}

const PLATFORM: Record<Capabilities["platform"], string> = {
  "windows-x64": "Windows",
  "macos-arm64": "macOS (Apple silicon)",
  "macos-x64": "macOS (Intel)",
  "linux-x64": "Linux (x64)",
  "linux-arm64": "Linux (ARM)",
  lab: "Lab",
};

function ThisComputer(): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const service = useAgent((s) => s.service.data?.service ?? null);
  type Item = Capabilities["items"][number];
  const state = (item: Item): [Tone, Key] => (!item.supported ? ["neutral", "unsupported"] : item.verified ? ["ok", "verified"] : item.configured ? ["wait", "configured"] : ["neutral", "supported"]);
  return (
    <Group title={t("this")} text={t("thisText")}>
      <Loaded name="capabilities">
        {(capabilities) => (
          <>
            <dl className="box pairs">
              <div>
                <dt>{t("platform")}</dt>
                <dd>{PLATFORM[capabilities.platform]}</dd>
              </div>
              {service ? (
                <div>
                  <dt>{t("service")}</dt>
                  <dd>{service.agentVersion}</dd>
                </div>
              ) : null}
            </dl>
            <Table
              hideCaption
              caption={t("capabilities")}
              rows={capabilities.items}
              rowKey={(item) => item.name}
              columns={[
                { key: "name", title: t("ability"), header: true, cell: (item) => (known(`c.${item.name}`) ? t(`c.${item.name}` as Key) : item.name) },
                {
                  key: "state",
                  title: t("state"),
                  cell: (item) => {
                    const [tone, key] = state(item);
                    return (
                      <>
                        <Badge tone={tone}>{t(key)}</Badge>
                        {item.reasonCode ? <p className="cv-muted">{reasonText(item.reasonCode, lang).title}</p> : null}
                      </>
                    );
                  },
                },
                { key: "checked", title: t("checked"), cell: (item) => (item.lastCheckedAt ? formatDateTime(item.lastCheckedAt, lang) : t("never")) },
              ]}
            />
          </>
        )}
      </Loaded>
    </Group>
  );
}

function GatewayPart({ gateway }: { gateway: Gateway }): ReactElement {
  const t = useText(T);
  const ready = useReady();
  const [adding, setAdding] = useState(false);
  const { binding } = gateway;
  return (
    <>
      <Group title={t("gateway")}>
        {binding ? (
          <Binding binding={binding} onInvite={() => setAdding(true)} />
        ) : (
          <div className="box">
            <h3>{t("noGateway")}</h3>
            <p className="cv-muted">{t("noGatewayText")}</p>
            <div className="row">
              <Button disabled={!ready} icon={<Plus size={16} aria-hidden="true" />} onClick={() => setAdding(true)}>
                {t("add")}
              </Button>
            </div>
          </div>
        )}
      </Group>
      {binding?.status === "active" ? <Admin binding={binding} /> : null}
      {adding ? <Enrol onClose={() => setAdding(false)} /> : null}
    </>
  );
}

function Binding({ binding, onInvite }: { binding: GatewayBinding; onInvite: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const [leaving, setLeaving] = useState(false);
  const confirming = usePending("gateway:confirm");
  const left = usePending("gateway:leave");
  const tone: Tone = binding.status === "active" ? "neutral" : binding.status === "pending" ? "wait" : "bad";
  return (
    <div className="box">
      <div className="row row--between">
        <h3>{binding.label}</h3>
        <Badge tone={tone}>{t(`g.${binding.status}`)}</Badge>
      </div>
      <dl className="pairs">
        <div>
          <dt>{t("expires")}</dt>
          <dd>{binding.expiresAt ? formatDateTime(binding.expiresAt, lang) : t("noExpiry")}</dd>
        </div>
        {binding.group ? (
          <div>
            <dt>{t("group")}</dt>
            <dd>{binding.group}</dd>
          </div>
        ) : null}
        <div>
          <dt>{t("gatewayPrint")}</dt>
          <dd>
            <Fingerprint value={binding.gatewayFingerprint} label={t("gatewayPrint")} />
          </dd>
        </div>
        <div>
          <dt>{t("devicePrint")}</dt>
          <dd>
            <Fingerprint value={binding.deviceFingerprint} label={t("devicePrint")} />
          </dd>
        </div>
      </dl>
      {binding.status === "pending" ? <p>{t("comparePending")}</p> : null}
      <FailureOf name="gateway:confirm" />
      <div className="row">
        {binding.status === "pending" ? (
          <Button
            variant="primary"
            disabled={!ready}
            pending={confirming ? t("working") : null}
            onClick={() => void app.actions.call("gateway:confirm", "gateway.confirm", { gatewayId: binding.gatewayId, gatewayFingerprint: binding.gatewayFingerprint }).then((r) => r.ok && reload(app, "gateway", "exits"))}
          >
            {t("matches")}
          </Button>
        ) : null}
        {binding.status === "revoked" || binding.status === "expired" ? (
          <Button variant="primary" disabled={!ready} onClick={onInvite}>
            {t("again")}
          </Button>
        ) : null}
        <Button variant="danger" disabled={!ready} icon={<Unplug size={16} aria-hidden="true" />} onClick={() => setLeaving(true)}>
          {t("leave")}
        </Button>
      </div>
      <Modal
        open={leaving}
        title={t("leave")}
        closeLabel={t("close")}
        onClose={() => setLeaving(false)}
        footer={
          <>
            <Button onClick={() => setLeaving(false)}>{t("cancel")}</Button>
            <Button
              variant="danger"
              pending={left ? t("working") : null}
              onClick={() =>
                void app.actions.call("gateway:leave", "gateway.leave", { gatewayId: binding.gatewayId }).then((r) => {
                  if (!r.ok) return;
                  setLeaving(false);
                  admin.set({ session: null });
                  reload(app, "gateway", "exits", "profiles");
                })
              }
            >
              {t("leave")}
            </Button>
          </>
        }
      >
        <div className="stack stack--tight">
          <p>{t("leaveText", { name: binding.label })}</p>
          <FailureOf name="gateway:leave" />
        </div>
      </Modal>
    </div>
  );
}

function Enrol({ onClose }: { onClose: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const [text, setText] = useState("");
  const [invite, setInvite] = useState<string | null>(null);
  const [offer, setOffer] = useState<Gateway["offer"]>(null);
  const [empty, setEmpty] = useState(false);
  const [same, setSame] = useState(false);
  const [name, setName] = useState("");
  const reading = usePending("gateway:invite");
  const registering = usePending("gateway:enrol");
  const inspect = async (value: string): Promise<void> => {
    const result = await app.actions.call("gateway:invite", "gateway.inspect", { invite: value });
    if (!result.ok) return;
    setEmpty(result.value.offer === null);
    setOffer(result.value.offer);
    setInvite(value);
  };
  const pick = async (): Promise<void> => {
    const file = await app.actions.run("gateway:file", () => app.agent.bridge.importExitFile("gateway-invite"));
    if (file.ok && file.value) await inspect(file.value.handle);
  };
  return (
    <Modal
      open
      title={t("enrol")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        offer && invite ? (
          <>
            <Button onClick={() => (setOffer(null), setSame(false))}>{t("cancel")}</Button>
            <Button
              variant="primary"
              disabled={!same || !name.trim()}
              pending={registering ? t("registering") : null}
              onClick={() =>
                void app.actions.call("gateway:enrol", "gateway.enroll", { invite, label: name.trim() }).then((r) => {
                  if (!r.ok) return;
                  reload(app, "gateway", "exits");
                  onClose();
                })
              }
            >
              {t("register")}
            </Button>
          </>
        ) : (
          <Button variant="primary" disabled={!text.trim()} pending={reading ? t("reading") : null} onClick={() => void inspect(text.trim())}>
            {t("next")}
          </Button>
        )
      }
    >
      <ol className="steps">
        <li aria-current={offer ? undefined : "step"}>{t("step1")}</li>
        <li aria-current={offer ? "step" : undefined}>{t("step2")}</li>
      </ol>
      {offer ? (
        <div className="stack stack--tight">
          <p>{t("offer", { name: offer.label, when: formatMoment(offer.expiresAt, clock().now(), lang) })}</p>
          <Fingerprint value={offer.gatewayFingerprint} label={t("gatewayPrint")} />
          <p className="cv-muted">{t("compare")}</p>
          <Checkbox label={t("same")} checked={same} onChange={setSame} />
          <TextField label={t("deviceName")} value={name} maxLength={60} onChange={(e) => setName(e.target.value)} />
          <FailureOf name="gateway:enrol" />
        </div>
      ) : (
        <div className="stack stack--tight">
          <p>{t("inviteText")}</p>
          <Button icon={<FileUp size={16} aria-hidden="true" />} onClick={() => void pick()}>
            {t("file")}
          </Button>
          <TextArea label={t("paste")} value={text} rows={4} onChange={(e) => setText(e.target.value)} />
          {empty ? <Alert tone="bad" live="alert" title={t("noOffer")} /> : null}
          <FailureOf name="gateway:invite" />
          <FailureOf name="gateway:file" />
        </div>
      )}
    </Modal>
  );
}

/** Lives outside the page, so another page and back keeps the session. The password is never here. */
const admin = createStore<{ session: { id: string; expiresAt: string } | null }>({ session: null });

function Admin({ binding }: { binding: GatewayBinding }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const session = useStore(admin, (s) => s.session);
  const now = clock().now();
  useEffect(() => {
    if (!session) return undefined;
    if (!ready) admin.set({ session: null });
    return clock().after(Math.max(0, Date.parse(session.expiresAt) - clock().now()), () => admin.set({ session: null }));
  }, [session, ready]);
  const signOut = async (): Promise<void> => {
    if (!session) return;
    admin.set({ session: null });
    await app.actions.run("admin:out", async () => {
      await askGateway(app.agent, { sessionId: session.id, method: "DELETE", path: "/v1/session", idempotencyKey: newKey() }).catch(() => undefined);
      await app.agent.bridge.call("gatewayAdmin.close", { sessionId: session.id });
    });
  };
  return (
    <Group
      title={t("admin")}
      text={session ? t("session", { when: formatMoment(session.expiresAt, now, lang) }) : t("adminText")}
      actions={
        session ? (
          <Button icon={<LogOut size={16} aria-hidden="true" />} onClick={() => void signOut()}>
            {t("signOut")}
          </Button>
        ) : null
      }
    >
      {session ? <AdminLists sessionId={session.id} binding={binding} /> : <SignIn binding={binding} />}
    </Group>
  );
}

function SignIn({ binding }: { binding: GatewayBinding }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const field = useRef<HTMLInputElement>(null);
  const [filled, setFilled] = useState(false);
  const [ssh, setSsh] = useState("");
  const pending = usePending("admin:in");
  const failure = useFailure("admin:in");
  const signIn = async (): Promise<void> => {
    const password = field.current?.value ?? "";
    if (!field.current || !password) return;
    // Gone from the page before the first await.
    field.current.value = "";
    setFilled(false);
    const result = await app.actions.run("admin:in", async () => {
      const opened = await app.agent.bridge.call("gatewayAdmin.open", { gatewayId: binding.gatewayId, fingerprint: binding.gatewayFingerprint, sshTarget: ssh.trim() || null });
      try {
        await askGateway(app.agent, { sessionId: opened.sessionId, method: "POST", path: "/v1/session", body: { password }, idempotencyKey: newKey() });
      } catch (cause) {
        await app.agent.bridge.call("gatewayAdmin.close", { sessionId: opened.sessionId }).catch(() => undefined);
        throw cause;
      }
      return opened;
    });
    if (result.ok) admin.set({ session: { id: result.value.sessionId, expiresAt: result.value.expiresAt } });
    else field.current?.focus();
  };
  return (
    <form
      className="box"
      onSubmit={(event) => {
        event.preventDefault();
        void signIn();
      }}
    >
      <TextField ref={field} label={t("password")} type="password" autoComplete="off" onChange={(e) => setFilled(e.target.value !== "")} />
      <TextField label={t("ssh")} hint={t("sshHint")} value={ssh} onChange={(e) => setSsh(e.target.value)} />
      {failure ? failure.reasonCode === "PERMISSION_DENIED" ? <Alert tone="bad" live="alert" title={t("wrong")}>{t("wrongText")}</Alert> : <Problem code={failure.reasonCode} /> : null}
      <div className="row">
        <Button type="submit" variant="primary" disabled={!ready || !filled} pending={pending ? t("signingIn") : null} icon={<KeyRound size={16} aria-hidden="true" />}>
          {t("signIn")}
        </Button>
      </div>
    </form>
  );
}

interface AdminData {
  devices: GatewayDevice[];
  groups: GatewayGroup[];
  audit: AuditEvent[];
  revision: number | null;
}

function AdminLists({ sessionId, binding }: { sessionId: string; binding: GatewayBinding }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const [data, setData] = useState<AdminData | null>(null);
  const [doing, setDoing] = useState<{ kind: "approve" | "revoke"; device: GatewayDevice; wish: string } | null>(null);
  const failure = useFailure("admin:lists");
  const loading = usePending("admin:lists");
  const load = useCallback(async () => {
    const get = (path: string): Promise<Record<string, unknown>> => askGateway(app.agent, { sessionId, method: "GET", path });
    const result = await app.actions.run("admin:lists", () => Promise.all([get("/v1/devices"), get("/v1/groups"), get("/v1/audit"), get("/v1/status")]));
    if (result.ok) {
      const [devices, groups, audit, status] = result.value;
      setData({ devices: readDevices(devices), groups: readGroups(groups), audit: readAudit(audit), revision: typeof status["revision"] === "number" ? status["revision"] : null });
    } else if (result.error?.reasonCode === "PERMISSION_DENIED") admin.set({ session: null });
  }, [app, sessionId]);
  useEffect(() => void load(), [load]);
  if (!data) return failure ? <Problem code={failure.reasonCode} onRetry={() => void load()} /> : <Skeleton label={t("reading")} />;
  const tone: Record<GatewayDevice["status"], Tone> = { active: "neutral", pending: "wait", revoked: "bad", expired: "wait", unknown: "neutral" };
  return (
    <div className="stack">
      {failure ? <Problem code={failure.reasonCode} onRetry={() => void load()} /> : null}
      {data.devices.length === 0 ? (
        <p className="cv-muted">{t("noDevices")}</p>
      ) : (
        <Table
          caption={t("devices")}
          rows={data.devices}
          rowKey={(d) => d.deviceId}
          columns={[
            { key: "name", title: t("name"), header: true, cell: (d) => `${d.name}${d.fingerprint === binding.deviceFingerprint ? ` (${t("you")})` : ""}` },
            { key: "state", title: t("state"), cell: (d) => <Badge tone={tone[d.status]}>{t(`d.${d.status}`)}</Badge> },
            { key: "group", title: t("group"), cell: (d) => data.groups.find((g) => g.id === d.group)?.name ?? d.group ?? "—" },
            { key: "policy", title: t("policy"), cell: (d) => data.groups.find((g) => g.id === d.group)?.policyMode ?? "—" },
            { key: "expires", title: t("expires"), cell: (d) => (d.expiresAt ? formatDateTime(d.expiresAt, lang) : t("noExpiry")) },
            {
              key: "action",
              title: t("action"),
              cell: (d) => (
                <span className="row row--tight">
                  {d.status === "pending" && d.fingerprint ? (
                    <Button variant="quiet" aria-label={`${t("approve")}: ${d.name}`} onClick={() => setDoing({ kind: "approve", device: d, wish: newKey() })}>
                      {t("approve")}
                    </Button>
                  ) : null}
                  {d.status === "active" || d.status === "pending" ? (
                    <Button variant="quiet" aria-label={`${t("revoke")}: ${d.name}`} onClick={() => setDoing({ kind: "revoke", device: d, wish: newKey() })}>
                      {t("revoke")}
                    </Button>
                  ) : null}
                </span>
              ),
            },
          ]}
        />
      )}
      <Button icon={<RefreshCw size={16} aria-hidden="true" />} pending={loading ? t("reading") : null} onClick={() => void load()}>
        {t("refresh")}
      </Button>
      {data.audit.length ? (
        <Table
          caption={t("events")}
          rows={data.audit.slice(-20).reverse()}
          rowKey={(e) => `${e.at}${e.kind}${e.result}`}
          columns={[
            { key: "when", title: t("when"), cell: (e) => formatDateTime(e.at, lang) },
            { key: "event", title: t("event"), header: true, cell: (e) => (known(`e.${e.kind}`) ? t(`e.${e.kind}` as Key) : e.kind) },
            { key: "result", title: t("result"), cell: (e) => (e.result === "ok" || e.result === "denied" ? t(e.result) : e.result || "—") },
          ]}
        />
      ) : (
        <p className="cv-muted">{t("noEvents")}</p>
      )}
      {doing ? <DeviceDialog {...doing} own={doing.device.fingerprint === binding.deviceFingerprint} sessionId={sessionId} revision={data.revision} onClose={() => setDoing(null)} onDone={() => (setDoing(null), void load())} /> : null}
    </div>
  );
}

/** One key belongs to one wish. Pressing again after a lost answer repeats the same wish. */
function DeviceDialog({ kind, device, wish, own, sessionId, revision, onClose, onDone }: { kind: "approve" | "revoke"; device: GatewayDevice; wish: string; own: boolean; sessionId: string; revision: number | null; onClose: () => void; onDone: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const [checked, setChecked] = useState(false);
  const pending = usePending("admin:device");
  const revoke = kind === "revoke";
  const needsCheck = !revoke || own;
  const run = async (): Promise<void> => {
    const id = encodeURIComponent(device.deviceId);
    const result = await app.actions.run("admin:device", () =>
      askGateway(app.agent, {
        sessionId,
        method: "POST",
        path: revoke ? `/v1/devices/${id}/revoke` : `/v1/enrollments/${id}/confirm`,
        body: revoke ? {} : { fingerprint: device.fingerprint },
        idempotencyKey: wish,
        ...(revision === null ? {} : { ifMatch: revision }),
      }),
    );
    if (result.ok) onDone();
  };
  return (
    <Modal
      open
      title={t(revoke ? "revokeTitle" : "approveTitle")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button variant={revoke ? "danger" : "primary"} disabled={needsCheck && !checked} pending={pending ? t("working") : null} onClick={() => void run()}>
            {t(revoke ? "revoke" : "approve")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <p>{t(revoke ? "revokeText" : "approveText", { name: device.name })}</p>
        {!revoke && device.fingerprint ? <Fingerprint value={device.fingerprint} label={t("devicePrint")} /> : null}
        {revoke && own ? <Alert tone="wait" title={t("revokeSelf")} /> : null}
        {needsCheck ? <Checkbox label={t(revoke ? "console" : "same")} checked={checked} onChange={setChecked} /> : null}
        <FailureOf name="admin:device" />
      </div>
    </Modal>
  );
}
