import { useCallback, useEffect, useRef, useState, type ReactElement } from "react";
import { KeyRound, LogOut, RefreshCw } from "lucide-react";
import { AgentError, type ApiError, type GatewayBinding } from "@cavevpn/contracts";
import { Alert, Badge, Button, Checkbox, Modal, Skeleton, Table, TextField, errorText, hasReason, reasonText, type Lang, type Tone } from "@cavevpn/ui";
import { reload, useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { clock, useTicker } from "../lib/clock";
import { formatDateTime, formatDuration, formatMoment } from "../lib/format";
import { createStore, useStore } from "../lib/store";
import { texts } from "../lib/text";
import { LISTS, approve, askGateway, giveAgain, newKey, readAudit, readDevices, readGroups, readProfiles, refusal, revoke, sameCode, sessionIsOver, signIn, signOut, withdraw, type AuditEvent, type GatewayDevice, type GatewayGroup, type GatewayProfile } from "../state/gatewayAdmin";
import { CommandLine, Group } from "./parts";

const T = texts({
  admin: ["Διαχείριση πύλης", "Gateway administration"],
  adminText: ["Μόνο ο διαχειριστής βλέπει τις άλλες συσκευές. Ο κωδικός πηγαίνει στην πύλη και δεν αποθηκεύεται εδώ.", "Only the administrator sees the other devices. The password goes to the gateway and is not stored here."],
  password: ["Κωδικός διαχειριστή", "Administrator password"],
  signIn: ["Είσοδος διαχειριστή", "Administrator sign-in"],
  signingIn: ["Είσοδος…", "Signing in…"],
  ssh: ["Πρόσβαση μέσω SSH (προαιρετικά)", "Access over SSH (optional)"],
  sshHint: ["Για παράδειγμα admin@192.168.1.2. Χρησιμοποιεί τα δικά σου κλειδιά SSH και τους υπολογιστές που ήδη γνωρίζεις, και δεν ρωτά τίποτα.", "For example admin@192.168.1.2. It uses your own SSH keys and the hosts you already know, and it asks nothing."],
  tunnel: ["Με δική σου σύνδεση SSH", "With your own SSH connection"],
  tunnelText: ["Αν η πύλη δέχεται διαχείριση μόνο τοπικά, τρέξε αυτό σε ένα τερματικό με το δικό σου όνομα χρήστη και τη διεύθυνση της πύλης. Άφησέ το ανοιχτό και μπες από εδώ.", "If the gateway accepts administration only locally, run this in a terminal with your own user name and the address of the gateway. Leave it open and sign in here."],
  tunnelEmpty: ["Το πεδίο SSH μένει κενό.", "The SSH field stays empty."],
  signOut: ["Έξοδος διαχειριστή", "Sign out"],
  session: ["Η συνεδρία λήγει {when}.", "The session ends {when}."],
  over: ["Η συνεδρία έληξε. Μπες ξανά για να συνεχίσεις.", "The session has ended. Sign in again to go on."],
  reading: ["Ανάγνωση…", "Reading…"],
  devices: ["Συσκευές", "Devices"],
  noDevices: ["Δεν υπάρχει εγγεγραμμένη συσκευή.", "No device is registered."],
  name: ["Όνομα", "Name"],
  state: ["Κατάσταση", "State"],
  group: ["Ομάδα", "Group"],
  policy: ["Πολιτική", "Policy"],
  expires: ["Λήξη", "Expires"],
  noExpiry: ["Χωρίς λήξη", "No expiry"],
  action: ["Ενέργεια", "Action"],
  you: ["αυτός ο υπολογιστής", "this computer"],
  "d.invited": ["Ανοιχτή πρόσκληση", "Open invitation"],
  "d.pending": ["Αναμονή συσκευής", "Waiting for the device"],
  "d.active": ["Εγκεκριμένη", "Approved"],
  "d.revoked": ["Ανακλήθηκε", "Revoked"],
  "d.expired": ["Έληξε", "Expired"],
  "d.unknown": ["Άγνωστη", "Unknown"],
  online: ["Συνδεδεμένη τώρα", "Connected now"],
  seen: ["Τελευταία επαφή {when}", "Last contact {when}"],
  unseen: ["Δεν έχει συνδεθεί ακόμη", "Has not connected yet"],
  notInForce: ["Η απόφαση αποθηκεύτηκε, αλλά η πύλη δεν την εφαρμόζει ακόμη.", "The decision is stored, but the gateway does not enforce it yet."],
  held: ["Χωρίς πρόσβαση μέχρι να αποφασίσεις στην πύλη", "No access until you decide on the gateway"],
  left: ["Απομένουν {left}", "{left} left"],
  leftOver: ["Ο χρόνος τελείωσε", "The time is over"],
  inviteWaits: ["Λείπει το κλειδί της.", "Its key is missing."],
  pendingWaits: ["Εγκρίθηκε. Μένει να επιβεβαιώσει η ίδια.", "Approved. It still has to confirm."],
  "m.HOME_GATEWAY": ["Οικιακή IP", "Home IP"],
  "m.GATEWAY_EXIT": ["Πύλη και μετά έξοδος", "Gateway, then exit"],
  "m.DNS_ONLY": ["Μόνο φίλτρα DNS", "DNS filters only"],
  approve: ["Έγκριση", "Approve"],
  approveTitle: ["Έγκριση συσκευής", "Approve a device"],
  approveText: ["Άνοιξε το Cave VPN στη συσκευή «{name}», στη σελίδα Συσκευές. Γράψε εδώ τα δύο στοιχεία που δείχνει η οθόνη της. Η πύλη ελέγχει ότι ταιριάζουν μεταξύ τους.", "Open Cave VPN on the device “{name}”, on the Devices page. Enter here the two things that its screen shows. The gateway checks that they belong together."],
  key: ["Δημόσιο κλειδί της συσκευής", "Public key of the device"],
  code: ["Αποτύπωμα που δείχνει η συσκευή", "Fingerprint that the device shows"],
  codeHint: ["Έξι ομάδες των τεσσάρων χαρακτήρων.", "Six groups of four characters."],
  looked: ["Τα διάβασα από την ίδια τη συσκευή και όχι από μήνυμα", "I read them from the device itself and not from a message"],
  afterwards: ["Μετά την έγκριση η συσκευή έχει πέντε λεπτά για να επιβεβαιώσει.", "After you approve, the device has five minutes to confirm."],
  badKey: ["Ένα δημόσιο κλειδί έχει 44 χαρακτήρες και τελειώνει σε =.", "A public key has 44 characters and ends with =."],
  badCode: ["Γράψε και τους 24 χαρακτήρες του αποτυπώματος.", "Write all 24 characters of the fingerprint."],
  withdraw: ["Απόσυρση", "Withdraw"],
  withdrawTitle: ["Απόσυρση πρόσκλησης", "Withdraw an invitation"],
  withdrawText: ["Η πρόσκληση για «{name}» δεν θα ισχύει πια. Καμία άλλη συσκευή δεν επηρεάζεται.", "The invitation for “{name}” will no longer be valid. No other device is affected."],
  revoke: ["Ανάκληση", "Revoke"],
  revokeTitle: ["Ανάκληση συσκευής", "Revoke a device"],
  revokeText: ["Η συσκευή «{name}» θα χάσει αμέσως την πρόσβαση και οι ανοιχτές συνδέσεις της θα κλείσουν. Για να επιστρέψει χρειάζεται νέα πρόσκληση.", "The device “{name}” will lose access at once and its open connections will close. It needs a new invitation to come back."],
  revokeSelf: ["Αυτός είναι ο υπολογιστής που χρησιμοποιείς. Μετά την ανάκληση δεν θα μπορείς να διαχειριστείς την πύλη από εδώ.", "This is the computer you are using. After you revoke it you cannot manage the gateway from here."],
  console: ["Έχω ελέγξει ότι μπαίνω στην τοπική κονσόλα της πύλης", "I have checked that I can open the local console of the gateway"],
  again: ["Η πύλη ζητά ξανά τον κωδικό", "The gateway asks for the password again"],
  againText: ["Τον ζητά για κάθε κρίσιμη ενέργεια όταν έχουν περάσει πέντε λεπτά από την τελευταία φορά. Δεν έχει αλλάξει τίποτα ακόμη.", "It asks for every critical action when five minutes have passed since the last time. Nothing has changed yet."],
  goOn: ["Συνέχεια", "Continue"],
  working: ["Αποστολή…", "Sending…"],
  events: ["Τελευταία συμβάντα", "Latest events"],
  noEvents: ["Δεν υπάρχουν συμβάντα. Η καταγραφή ανοίγει από τις ρυθμίσεις της πύλης.", "There are no events. The log is turned on in the settings of the gateway."],
  when: ["Ώρα", "Time"],
  event: ["Συμβάν", "Event"],
  result: ["Αποτέλεσμα", "Result"],
  "e.session.started": ["Είσοδος διαχειριστή", "Administrator sign-in"],
  "e.session.refused": ["Αποτυχημένη είσοδος", "Refused sign-in"],
  "e.device.invited": ["Νέα πρόσκληση", "New invitation"],
  "e.device.approved": ["Έγκριση συσκευής", "Device approved"],
  "e.device.joined": ["Μια συσκευή μπήκε", "A device joined"],
  "e.device.key": ["Αλλαγή κλειδιού συσκευής", "Device key changed"],
  "e.device.group": ["Αλλαγή ομάδας συσκευής", "Device moved to another group"],
  "e.device.revoked": ["Ανάκληση συσκευής", "Device revoked"],
  "e.group.create": ["Νέα ομάδα", "New group"],
  "e.group.delete": ["Διαγραφή ομάδας", "Group deleted"],
  "e.group.profile": ["Αλλαγή προφίλ ομάδας", "Group profile changed"],
  "e.group.reopened": ["Η ομάδα άνοιξε ξανά", "Group opened again"],
  "e.profile.create": ["Νέο προφίλ", "New profile"],
  "e.profile.update": ["Αλλαγή προφίλ", "Profile changed"],
  "e.profile.delete": ["Διαγραφή προφίλ", "Profile deleted"],
  "e.rule.add": ["Νέος κανόνας", "New rule"],
  "e.rule.remove": ["Αφαίρεση κανόνα", "Rule removed"],
  "e.exception.add": ["Νέα εξαίρεση", "New exception"],
  "e.exception.remove": ["Αφαίρεση εξαίρεσης", "Exception removed"],
  "e.resolver.set": ["Αλλαγή παρόχου DNS", "DNS provider changed"],
  "e.change.applied": ["Εφαρμογή αλλαγής", "Change applied"],
  "e.change.confirmed": ["Επιβεβαίωση αλλαγής", "Change confirmed"],
  "e.change.undone": ["Επιστροφή αλλαγής", "Change undone"],
  "e.settings.changed": ["Αλλαγή ρυθμίσεων", "Settings changed"],
  "e.backup.made": ["Αντίγραφο ασφαλείας", "Backup made"],
  "e.backup.restored": ["Επαναφορά από αντίγραφο", "Backup restored"],
  "e.admin.code": ["Νέος κωδικός ανάκτησης", "New recovery code"],
  "e.audit.deleted": ["Διαγραφή αρχείου", "Log deleted"],
  "e.history.deleted": ["Διαγραφή ιστορικού", "History deleted"],
  "r.ok": ["Έγινε", "Done"],
  "r.waiting": ["Περιμένει", "Waiting"],
  refresh: ["Ανανέωση", "Refresh"],
  retry: ["Δοκιμή ξανά", "Try again"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
});
type Key = keyof typeof T;
const known = (key: string): key is Key => Object.hasOwn(T, key);

/** What the gateway refuses, by the word that it sends. First what happened, then what to do. */
const REFUSALS: Record<string, readonly [readonly [string, string], readonly [string, string]]> = {
  "sign-in": [["Η συνεδρία έληξε", "Μπες ξανά ως διαχειριστής."], ["The session has ended", "Sign in again as administrator."]],
  password: [["Ο κωδικός δεν έγινε δεκτός", "Έλεγξέ τον και δοκίμασε ξανά. Μετά από πολλές προσπάθειες η πύλη περιμένει λίγο."], ["The password was not accepted", "Check it and try again. After many tries the gateway waits for a while."]],
  "too-many-attempts": [["Έγιναν πολλές προσπάθειες", "Η πύλη δεν δέχεται κωδικό για λίγα λεπτά. Περίμενε και δοκίμασε ξανά."], ["There were too many tries", "The gateway accepts no password for a few minutes. Wait and try again."]],
  "too-many-requests": [["Η πύλη δέχτηκε πολλά αιτήματα μαζί", "Περίμενε λίγο και δοκίμασε ξανά."], ["The gateway got many requests at once", "Wait a moment and try again."]],
  "request-token": [["Η πύλη δεν αναγνώρισε τη συνεδρία", "Κάνε έξοδο διαχειριστή και μπες ξανά."], ["The gateway did not recognise the session", "Sign out and sign in again."]],
  origin: [["Η πύλη δεν δέχεται διαχείριση από αυτή τη διαδρομή", "Συνδέσου από το δίκτυο του σπιτιού ή συμπλήρωσε την πρόσβαση μέσω SSH."], ["The gateway accepts no administration on this path", "Connect from the home network, or fill in the access over SSH."]],
  host: [["Η πύλη δεν δέχεται διαχείριση σε αυτή τη διεύθυνση", "Συνδέσου από το δίκτυο του σπιτιού ή συμπλήρωσε την πρόσβαση μέσω SSH."], ["The gateway accepts no administration at this address", "Connect from the home network, or fill in the access over SSH."]],
  "setup-needed": [["Η πύλη δεν έχει ρυθμιστεί ακόμη", "Ολοκλήρωσε πρώτα τη ρύθμιση στην κονσόλα της."], ["The gateway is not set up yet", "Finish its setup on its console first."]],
  "key-used": [["Αυτό το κλειδί το έχει ήδη άλλη συσκευή", "Στη νέα συσκευή κάνε ξανά την εγγραφή, ώστε να φτιάξει δικό της κλειδί."], ["Another device already has this key", "Register the new device again, so that it makes a key of its own."]],
  "enrollment-over": [["Η πρόσκληση δεν ισχύει πια", "Φτιάξε νέα πρόσκληση στην πύλη."], ["The invitation is no longer valid", "Make a new invitation on the gateway."]],
  enrollment: [["Η πρόσκληση δεν υπάρχει πια", "Φτιάξε νέα πρόσκληση στην πύλη."], ["The invitation is gone", "Make a new invitation on the gateway."]],
  "code-differs": [["Το αποτύπωμα δεν ανήκει σε αυτό το κλειδί", "Διάβασε ξανά και τα δύο από την οθόνη της συσκευής. Αν διαφέρουν πάλι, μην την εγκρίνεις."], ["The fingerprint does not belong to this key", "Read both again from the screen of the device. If they still differ, do not approve it."]],
  "device-key": [["Αυτό δεν είναι δημόσιο κλειδί συσκευής", "Αντέγραψέ το ξανά από την οθόνη της συσκευής."], ["This is not the public key of a device", "Copy it again from the screen of the device."]],
  device: [["Η συσκευή δεν υπάρχει πια στην πύλη", "Ανανέωσε τη λίστα."], ["The device is no longer on the gateway", "Refresh the list."]],
  "device-not-active": [["Η συσκευή δεν είναι ενεργή", "Ανανέωσε τη λίστα για να δεις την κατάστασή της."], ["The device is not active", "Refresh the list to see its state."]],
  "change-waiting": [["Μια άλλη αλλαγή στην πύλη περιμένει επιβεβαίωση", "Επιβεβαίωσέ την στη σελίδα της πύλης ή περίμενε να αναιρεθεί μόνη της."], ["Another change on the gateway waits for a confirmation", "Confirm it on the page of the gateway, or wait until it is undone by itself."]],
  "same-connection": [["Η επιβεβαίωση πρέπει να έρθει από νέα σύνδεση", "Κάνε έξοδο διαχειριστή, μπες ξανά και επιβεβαίωσε. Έτσι η πύλη ξέρει ότι δεν κλειδώθηκες έξω."], ["The confirmation has to come over a new connection", "Sign out, sign in again and confirm. This way the gateway knows that you are not locked out."]],
  "idempotency-key": [["Η πύλη έχει ήδη δεχτεί αυτή την ενέργεια", "Κλείσε το παράθυρο, ανανέωσε τη λίστα και δες τι ισχύει."], ["The gateway has already taken this action", "Close the dialog, refresh the list and see what holds."]],
  TIMEOUT: [["Η πύλη δεν απάντησε έγκαιρα", "Μπορεί να έγινε. Δοκίμασε ξανά: η πύλη αναγνωρίζει την ίδια ενέργεια και δεν την κάνει δεύτερη φορά."], ["The gateway did not answer in time", "It may have been done. Try again: the gateway recognises the same action and does not do it twice."]],
  STORAGE_FULL: [["Ο δίσκος της πύλης είναι γεμάτος", "Ελευθέρωσε χώρο στην πύλη και δοκίμασε ξανά."], ["The disk of the gateway is full", "Free some space on the gateway and try again."]],
  INTERNAL: [["Κάτι πήγε στραβά στην πύλη", "Ανανέωσε τη λίστα για να δεις τι ισχύει."], ["Something went wrong on the gateway", "Refresh the list to see what holds."]],
  helper: [["Η πύλη απάντησε, αλλά δεν μπορεί να αλλάξει το δίκτυό της", "Δεν άλλαξε τίποτα. Έλεγξέ την από την τοπική της κονσόλα."], ["The gateway answered, but it cannot change its network", "Nothing changed. Check it on its local console."]],
  daemon: [["Η υπηρεσία της πύλης δεν απαντά", "Έλεγξέ την από την τοπική της κονσόλα."], ["The service of the gateway does not answer", "Check it on its local console."]],
};
const REFUSED = [["Η πύλη αρνήθηκε την ενέργεια", "Ανανέωσε τη λίστα και δοκίμασε ξανά. Κωδικός: {code}."], ["The gateway refused the action", "Refresh the list and try again. Code: {code}."]] as const;

export function refusalText(error: ApiError, lang: Lang): { title: string; next: string } {
  const word = refusal(error);
  if (word === null) return errorText(error, lang);
  const at = lang === "el" ? 0 : 1;
  const [title, next] = ([word, error.reasonCode].flatMap((key) => (Object.hasOwn(REFUSALS, key) ? [REFUSALS[key]!] : []))[0] ?? REFUSED)[at];
  return { title, next: next.replace("{code}", word || error.reasonCode) };
}

function Refusal({ error, onRetry }: { error: ApiError; onRetry?: () => void }): ReactElement {
  const t = useText(T);
  const { title, next } = refusalText(error, useLang());
  return (
    <Alert tone="bad" live="alert" title={title} actions={onRetry ? <Button onClick={onRetry}>{t("retry")}</Button> : undefined}>
      {next}
    </Alert>
  );
}

/** Lives outside the page, so another page and back keeps the session. The password is never here. */
const admin = createStore<{ session: { id: string; expiresAt: string } | null; over: boolean }>({ session: null, over: false });
export const endAdminSession = (over = false): void => admin.set({ session: null, over });

export function GatewayAdmin({ binding }: { binding: GatewayBinding }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const { session, over } = useStore(admin, (s) => s);
  useEffect(() => {
    if (!session) return undefined;
    if (!ready) endAdminSession();
    return clock().after(Math.max(0, Date.parse(session.expiresAt) - clock().now()), () => endAdminSession(true));
  }, [session, ready]);
  const leave = async (): Promise<void> => {
    if (!session) return;
    endAdminSession();
    await app.actions.run("admin:out", async () => {
      await askGateway(app.agent, session.id, signOut).catch(() => undefined);
      await app.agent.bridge.call("gatewayAdmin.close", { sessionId: session.id });
    });
  };
  return (
    <Group
      title={t("admin")}
      text={session ? t("session", { when: formatMoment(session.expiresAt, clock().now(), lang) }) : t("adminText")}
      actions={
        session ? (
          <Button icon={<LogOut size={16} aria-hidden="true" />} onClick={() => void leave()}>
            {t("signOut")}
          </Button>
        ) : null
      }
    >
      {session ? (
        <Lists sessionId={session.id} binding={binding} />
      ) : (
        <>
          {over ? <Alert tone="wait" live="status" title={t("over")} /> : null}
          <SignIn binding={binding} />
        </>
      )}
    </Group>
  );
}

const TUNNEL = "ssh -L 7443:localhost:7443 <user>@<gateway>";

function SignIn({ binding }: { binding: GatewayBinding }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const field = useRef<HTMLInputElement>(null);
  const [filled, setFilled] = useState(false);
  const [ssh, setSsh] = useState("");
  // The service cannot use SSH on Windows, so there the person opens the way.
  const platform = useAgent((s) => s.capabilities.data?.platform ?? null);
  const canSsh = platform !== null && platform !== "windows-x64";
  const pending = usePending("admin:in");
  const failure = useFailure("admin:in");
  const enter = async (): Promise<void> => {
    const password = field.current?.value ?? "";
    if (!field.current || !password) return;
    // Gone from the page before the first await.
    field.current.value = "";
    setFilled(false);
    const result = await app.actions.run("admin:in", async () => {
      const opened = await app.agent.bridge.call("gatewayAdmin.open", { gatewayId: binding.gatewayId, fingerprint: binding.gatewayFingerprint, sshTarget: (canSsh && ssh.trim()) || null });
      try {
        await askGateway(app.agent, opened.sessionId, signIn(password));
      } catch (cause) {
        await app.agent.bridge.call("gatewayAdmin.close", { sessionId: opened.sessionId }).catch(() => undefined);
        throw cause;
      }
      return opened;
    });
    if (result.ok) admin.set({ session: { id: result.value.sessionId, expiresAt: result.value.expiresAt }, over: false });
    else field.current?.focus();
  };
  return (
    <form
      className="box"
      onSubmit={(event) => {
        event.preventDefault();
        void enter();
      }}
    >
      <TextField ref={field} label={t("password")} type="password" autoComplete="off" onChange={(e) => setFilled(e.target.value !== "")} />
      {canSsh ? <TextField label={t("ssh")} hint={t("sshHint")} autoComplete="off" spellCheck={false} value={ssh} onChange={(e) => setSsh(e.target.value)} /> : null}
      <details className="more">
        <summary>{t("tunnel")}</summary>
        <div className="stack stack--tight">
          <p className="cv-muted">
            {t("tunnelText")} {canSsh ? t("tunnelEmpty") : null}
          </p>
          <CommandLine text={TUNNEL} />
        </div>
      </details>
      {failure ? <Refusal error={failure} /> : null}
      <div className="row">
        <Button type="submit" variant="primary" disabled={!ready || !filled} pending={pending ? t("signingIn") : null} icon={<KeyRound size={16} aria-hidden="true" />}>
          {t("signIn")}
        </Button>
      </div>
    </form>
  );
}

const JOIN_POLL_MS = 5000;

interface AdminData {
  devices: GatewayDevice[];
  groups: GatewayGroup[];
  profiles: GatewayProfile[];
  audit: AuditEvent[];
}
/** `wishKey` lets the gateway recognise a repeated request. */
type Wish = { kind: "approve" | "withdraw" | "revoke"; device: GatewayDevice; wishKey: string };

function Lists({ sessionId, binding }: { sessionId: string; binding: GatewayBinding }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const [data, setData] = useState<AdminData | null>(null);
  const [wish, setWish] = useState<Wish | null>(null);
  const failure = useFailure("admin:lists");
  const loading = usePending("admin:lists");
  const load = useCallback(async () => {
    const get = (path: string): Promise<Record<string, unknown>> => askGateway(app.agent, sessionId, { method: "GET", path });
    const result = await app.actions.run("admin:lists", () => Promise.all([get(LISTS.devices), get(LISTS.groups), get(LISTS.profiles), get(LISTS.audit)]));
    if (result.ok) {
      const [devices, groups, profiles, audit] = result.value;
      setData({ devices: readDevices(devices), groups: readGroups(groups), profiles: readProfiles(profiles), audit: readAudit(audit) });
    } else if (sessionIsOver(result.error)) endAdminSession(true);
  }, [app, sessionId]);
  useEffect(() => void load(), [load]);
  // Somebody may be joining right now at another screen. The gateway is told that nobody pressed anything, so this keeps no session alive.
  const joining = data?.devices.some((d) => (d.status === "invited" || d.status === "pending") && d.expiresAt !== null && Date.parse(d.expiresAt) > clock().now()) ?? false;
  useEffect(() => {
    if (!joining) return undefined;
    let over = false;
    const stop = clock().every(JOIN_POLL_MS, () => {
      if (document.visibilityState === "hidden") return;
      askGateway(app.agent, sessionId, { method: "GET", path: LISTS.devices, body: { background: "1" } }).then(
        (body) => over || setData((now) => now && { ...now, devices: readDevices(body) }),
        (cause: unknown) => !over && cause instanceof AgentError && sessionIsOver(cause.detail) && endAdminSession(true),
      );
    });
    return () => {
      over = true;
      stop();
    };
  }, [joining, app, sessionId]);
  if (!data) return failure ? <Refusal error={failure} onRetry={() => void load()} /> : <Skeleton label={t("reading")} />;
  const start = (kind: Wish["kind"], device: GatewayDevice): void => setWish({ kind, device, wishKey: newKey() });
  const policyOf = (d: GatewayDevice): string => {
    const group = data.groups.find((g) => g.id === d.groupId);
    const profile = data.profiles.find((p) => p.id === group?.profileId);
    return group?.held ? t("held") : profile?.mode ? t(`m.${profile.mode}`) : (profile?.name ?? "…");
  };
  const own = wish !== null && sameCode(wish.device.code, binding.deviceFingerprint);
  const done = (): void => {
    setWish(null);
    reload(app, "gateway");
    if (wish?.kind !== "revoke" || !own) return void load();
    // This computer just ended its own access, and the session goes with it.
    endAdminSession();
    void app.agent.bridge.call("gatewayAdmin.close", { sessionId }).catch(() => undefined);
  };
  const act = (kind: Wish["kind"], d: GatewayDevice): ReactElement => (
    <Button key={kind} variant="quiet" aria-label={`${t(kind)}: ${d.name}`} onClick={() => start(kind, d)}>
      {t(kind)}
    </Button>
  );
  return (
    <div className="stack">
      {failure ? <Refusal error={failure} onRetry={() => void load()} /> : null}
      {data.devices.length === 0 ? (
        <p className="cv-muted">{t("noDevices")}</p>
      ) : (
        <Table
          caption={t("devices")}
          rows={data.devices}
          rowKey={(d) => d.id}
          columns={[
            { key: "name", title: t("name"), header: true, cell: (d) => `${d.name}${sameCode(d.code, binding.deviceFingerprint) ? ` (${t("you")})` : ""}` },
            { key: "state", title: t("state"), cell: (d) => <DeviceState device={d} /> },
            { key: "group", title: t("group"), cell: (d) => data.groups.find((g) => g.id === d.groupId)?.name ?? d.groupId },
            { key: "policy", title: t("policy"), cell: policyOf },
            { key: "expires", title: t("expires"), cell: (d) => (d.status !== "active" && d.status !== "expired" ? "" : d.expiresAt ? formatDateTime(d.expiresAt, lang) : t("noExpiry")) },
            {
              key: "action",
              title: t("action"),
              cell: (d) => <span className="row row--tight">{d.status === "invited" ? [act("approve", d), act("withdraw", d)] : d.status === "pending" ? act("withdraw", d) : d.status === "active" ? act("revoke", d) : null}</span>,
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
          rows={data.audit.slice(0, 20)}
          rowKey={(e) => `${e.at}${e.type}${e.result}`}
          columns={[
            { key: "when", title: t("when"), cell: (e) => formatDateTime(e.at, lang) },
            { key: "event", title: t("event"), header: true, cell: (e) => (known(`e.${e.type}`) ? t(`e.${e.type}` as Key) : e.type) },
            { key: "result", title: t("result"), cell: (e) => (known(`r.${e.result}`) ? t(`r.${e.result}` as Key) : hasReason(e.result) ? reasonText(e.result, lang).title : e.result) },
          ]}
        />
      ) : (
        <p className="cv-muted">{t("noEvents")}</p>
      )}
      {wish ? <WishDialog {...wish} own={own} sessionId={sessionId} onClose={() => (app.actions.forget("admin:device"), setWish(null))} onDone={done} /> : null}
    </div>
  );
}

const TONE: Record<GatewayDevice["status"], Tone> = { invited: "info", pending: "wait", active: "neutral", revoked: "bad", expired: "wait", unknown: "neutral" };

/** Approved, connected and enforced are three facts. One never stands for another. */
function DeviceState({ device }: { device: GatewayDevice }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const waits = device.status === "invited" || device.status === "pending";
  useTicker(waits && device.expiresAt !== null);
  const left = waits && device.expiresAt ? Date.parse(device.expiresAt) - clock().now() : null;
  const contact = device.connected === true ? t("online") : device.lastHandshake ? t("seen", { when: formatMoment(device.lastHandshake, clock().now(), lang) }) : device.connected === false ? t("unseen") : null;
  return (
    <>
      <Badge tone={TONE[device.status]}>{t(`d.${device.status}`)}</Badge>
      {waits ? <p className="cv-muted">{t(device.status === "invited" ? "inviteWaits" : "pendingWaits")}</p> : null}
      {left !== null ? <p className="cv-muted cv-num">{left > 0 ? t("left", { left: formatDuration(left) }) : t("leftOver")}</p> : null}
      {device.status === "active" && contact ? <p className="cv-muted">{contact}</p> : null}
      {device.inForce === false ? <p className="cv-muted">{t("notInForce")}</p> : null}
    </>
  );
}

const isKey = (text: string): boolean => /^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$/.test(text);
const isCode = (text: string): boolean => /^[0-9A-F]{24}$/i.test(text.replace(/[\s-]/g, ""));

/** One key belongs to one wish. Pressing again after a lost answer, or after the password, repeats the same wish. */
function WishDialog({ kind, device, wishKey, own, sessionId, onClose, onDone }: Wish & { own: boolean; sessionId: string; onClose: () => void; onDone: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const [checked, setChecked] = useState(false);
  const [publicKey, setPublicKey] = useState("");
  const [code, setCode] = useState("");
  const [tried, setTried] = useState(false);
  const [asksPassword, setAsksPassword] = useState(false);
  const [filled, setFilled] = useState(false);
  const password = useRef<HTMLInputElement>(null);
  const pending = usePending("admin:device");
  const failure = useFailure("admin:device");
  const needsCheck = kind === "approve" || (kind === "revoke" && own);
  const wrong = { key: kind === "approve" && !isKey(publicKey.trim()), code: kind === "approve" && !isCode(code) };
  const run = async (): Promise<void> => {
    setTried(true);
    if (wrong.key || wrong.code) return;
    const secret = password.current?.value ?? "";
    if (asksPassword && !secret) return;
    if (password.current) password.current.value = "";
    setFilled(false);
    const call = kind === "approve" ? approve(device.id, publicKey.trim(), code.trim().toUpperCase()) : kind === "withdraw" ? withdraw(device.id) : revoke(device.id);
    const result = await app.actions.run("admin:device", async () => {
      if (asksPassword) await askGateway(app.agent, sessionId, giveAgain(secret));
      return askGateway(app.agent, sessionId, call, wishKey);
    });
    if (result.ok) onDone();
    else if (refusal(result.error) === "password-again") {
      app.actions.forget("admin:device");
      setAsksPassword(true);
    } else if (sessionIsOver(result.error)) endAdminSession(true);
    else password.current?.focus();
  };
  useEffect(() => {
    if (asksPassword) password.current?.focus();
  }, [asksPassword]);
  return (
    <Modal
      open
      title={t(`${kind}Title`)}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button variant={kind === "approve" ? "primary" : "danger"} disabled={(needsCheck && !checked) || (asksPassword && !filled)} pending={pending ? t("working") : null} onClick={() => void run()}>
            {t(asksPassword ? "goOn" : kind)}
          </Button>
        </>
      }
    >
      <form
        className="stack"
        onSubmit={(event) => {
          event.preventDefault();
          if (!(needsCheck && !checked)) void run();
        }}
      >
        <p>{t(`${kind}Text`, { name: device.name })}</p>
        {kind === "approve" ? (
          <>
            <TextField label={t("key")} className="cv-mono" autoComplete="off" spellCheck={false} value={publicKey} error={tried && wrong.key ? t("badKey") : null} onChange={(e) => setPublicKey(e.target.value)} />
            <TextField label={t("code")} className="cv-mono" autoComplete="off" spellCheck={false} hint={t("codeHint")} value={code} error={tried && wrong.code ? t("badCode") : null} onChange={(e) => setCode(e.target.value)} />
          </>
        ) : null}
        {kind === "revoke" && own ? <Alert tone="wait" title={t("revokeSelf")} /> : null}
        {needsCheck ? <Checkbox label={t(kind === "revoke" ? "console" : "looked")} checked={checked} onChange={setChecked} /> : null}
        {kind === "approve" ? <p className="cv-muted">{t("afterwards")}</p> : null}
        {asksPassword ? (
          <Alert tone="wait" live="status" title={t("again")}>
            {t("againText")}
          </Alert>
        ) : null}
        {asksPassword ? <TextField ref={password} label={t("password")} type="password" autoComplete="off" onChange={(e) => setFilled(e.target.value !== "")} /> : null}
        {failure ? <Refusal error={failure} /> : null}
        <button type="submit" hidden />
      </form>
    </Modal>
  );
}
