import { Suspense, lazy, useEffect, useRef, useState, type ReactElement, type RefObject } from "react";
import { KeyRound, LogOut, SlidersHorizontal } from "lucide-react";
import type { ApiError, GatewayBinding } from "@cavevpn/contracts";
import { Alert, Button, Fingerprint, TextArea, TextField, errorText, type Lang } from "@cavevpn/ui";
import { reload, useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { clock } from "../lib/clock";
import { formatMoment } from "../lib/format";
import { createStore, useStore } from "../lib/store";
import { texts } from "../lib/text";
import { askGateway, openGateway, refusal, signIn, signOut } from "../state/gatewayAdmin";
import { CommandLine, FailureOf, Group } from "./parts";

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
  session: ["Έχεις μπει ως διαχειριστής. Η συνεδρία λήγει το αργότερο {when}, ή νωρίτερα αν δεν τη χρησιμοποιείς.", "You are signed in as administrator. The session ends {when} at the latest, or sooner when you do not use it."],
  over: ["Η συνεδρία έληξε. Μπες ξανά για να συνεχίσεις.", "The session has ended. Sign in again to go on."],
  open: ["Άνοιγμα διαχείρισης", "Open the administration"],
  what: ["Συσκευές και προσκλήσεις, ομάδες, διαδρομές, φίλτρα, τοπική πρόσβαση, στατιστικά και ρυθμίσεις. Κάθε αλλαγή δείχνει πρώτα τι θα συμβεί.", "Devices and invitations, groups, paths, filters, local access, statistics and settings. Every change first shows what would happen."],
  newKey: ["Νέο κλειδί", "New key"],
  newKeyText: ["Αυτός ο υπολογιστής μπορεί να αλλάξει το κλειδί του χωρίς να φύγει από την πύλη. Το παλιό δουλεύει μέχρι να δεχτεί η πύλη το νέο.", "This computer can change its key without leaving the gateway. The old one works until the gateway has taken the new one."],
  newKeyHave: ["Έχω πρόσκληση για νέο κλειδί", "I have an invitation for a new key"],
  newKeyWaits: ["Το νέο κλειδί περιμένει", "The new key is waiting"],
  invite: ["Πρόσκληση", "Invitation"],
  newKeyMake: ["Φτιάξε νέο κλειδί", "Make a new key"],
  newKeyGive: ["Δώσε αυτό το κλειδί στον διαχειριστή μέσα σε πέντε λεπτά. Συγκρίνετε τα αποτυπώματα στις δύο οθόνες.", "Give this key to the administrator within five minutes. Compare the fingerprints on both screens."],
  newKeyMaybe: ["Η πύλη ρωτήθηκε και η απάντησή της δεν έφτασε. Ίσως έχει ήδη δεχτεί το νέο κλειδί, οπότε δοκίμασε ξανά πριν ζητήσεις άλλη πρόσκληση.", "The gateway was asked and its answer did not arrive. It may have taken the new key already, so try again before you ask for another invitation."],
  newKeyPublic: ["Νέο δημόσιο κλειδί αυτού του υπολογιστή", "New public key of this computer"],
  newKeyPrint: ["Αποτύπωμα του νέου κλειδιού", "Fingerprint of the new key"],
  newKeyUse: ["Όταν το δεχτεί ο διαχειριστής, αποσυνδέσου από το VPN και ολοκλήρωσε.", "When the administrator has accepted it, disconnect the VPN and finish."],
  newKeyDo: ["Χρησιμοποίησε το νέο κλειδί", "Use the new key"],
  notYet: ["Η πύλη δεν έχει δεχτεί ακόμη το νέο κλειδί", "The gateway has not accepted the new key yet"],
  notYetText: ["Το παλιό ισχύει. Μόλις το δεχτεί ο διαχειριστής, δοκίμασε ξανά.", "The old one is in force. Try again once the administrator has accepted it."],
  working: ["Αποστολή…", "Sending…"],
  retry: ["Δοκιμή ξανά", "Try again"],
});

/** Why the gateway lets nobody in, by the word that it sends. First what happened, then what to do. The panel explains the rest itself. */
const REFUSALS: Record<string, readonly [readonly [string, string], readonly [string, string]]> = {
  "sign-in": [["Η συνεδρία έληξε", "Μπες ξανά ως διαχειριστής."], ["The session has ended", "Sign in again as administrator."]],
  password: [["Ο κωδικός δεν έγινε δεκτός", "Έλεγξέ τον και δοκίμασε ξανά. Μετά από πολλές προσπάθειες η πύλη περιμένει λίγο."], ["The password was not accepted", "Check it and try again. After many tries the gateway waits for a while."]],
  "too-many-attempts": [["Έγιναν πολλές προσπάθειες", "Η πύλη δεν δέχεται κωδικό για λίγα λεπτά. Περίμενε και δοκίμασε ξανά."], ["There were too many tries", "The gateway accepts no password for a few minutes. Wait and try again."]],
  "too-many-requests": [["Η πύλη δέχτηκε πολλά αιτήματα μαζί", "Περίμενε λίγο και δοκίμασε ξανά."], ["The gateway got many requests at once", "Wait a moment and try again."]],
  "request-token": [["Η πύλη δεν αναγνώρισε τη συνεδρία", "Κάνε έξοδο διαχειριστή και μπες ξανά."], ["The gateway did not recognise the session", "Sign out and sign in again."]],
  origin: [["Η πύλη δεν δέχεται διαχείριση από αυτή τη διαδρομή", "Συνδέσου από το δίκτυο του σπιτιού ή συμπλήρωσε την πρόσβαση μέσω SSH."], ["The gateway accepts no administration on this path", "Connect from the home network, or fill in the access over SSH."]],
  host: [["Η πύλη δεν δέχεται διαχείριση σε αυτή τη διεύθυνση", "Συνδέσου από το δίκτυο του σπιτιού ή συμπλήρωσε την πρόσβαση μέσω SSH."], ["The gateway accepts no administration at this address", "Connect from the home network, or fill in the access over SSH."]],
  "setup-needed": [["Η πύλη δεν έχει ρυθμιστεί ακόμη", "Ολοκλήρωσε πρώτα τη ρύθμιση στην κονσόλα της."], ["The gateway is not set up yet", "Finish its setup on its console first."]],
  TIMEOUT: [["Η πύλη δεν απάντησε έγκαιρα", "Δοκίμασε ξανά σε λίγο."], ["The gateway did not answer in time", "Try again in a moment."]],
  STORAGE_FULL: [["Ο δίσκος της πύλης είναι γεμάτος", "Ελευθέρωσε χώρο στην πύλη και δοκίμασε ξανά."], ["The disk of the gateway is full", "Free some space on the gateway and try again."]],
  INTERNAL: [["Κάτι πήγε στραβά στην πύλη", "Δοκίμασε ξανά. Αν συνεχιστεί, έλεγξέ την από την τοπική της κονσόλα."], ["Something went wrong on the gateway", "Try again. If it goes on, check it on its local console."]],
  helper: [["Η πύλη απάντησε, αλλά δεν μπορεί να αλλάξει το δίκτυό της", "Δεν άλλαξε τίποτα. Έλεγξέ την από την τοπική της κονσόλα."], ["The gateway answered, but it cannot change its network", "Nothing changed. Check it on its local console."]],
  daemon: [["Η υπηρεσία της πύλης δεν απαντά", "Έλεγξέ την από την τοπική της κονσόλα."], ["The service of the gateway does not answer", "Check it on its local console."]],
};
const REFUSED = [["Η πύλη αρνήθηκε την είσοδο", "Δοκίμασε ξανά. Κωδικός: {code}."], ["The gateway refused the sign-in", "Try again. Code: {code}."]] as const;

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

interface Admin {
  session: { id: string; expiresAt: string } | null;
  /** The window with the panel is on the screen. */
  shown: boolean;
  /** Why the last session ended by itself. */
  why: "over" | ApiError | null;
}
/** Lives outside the page, so another page and back keeps the session. The password is never here. */
const admin = createStore<Admin>({ session: null, shown: false, why: null });
export const endAdminSession = (why: Admin["why"] = null): void => admin.set({ session: null, shown: false, why });

/** The panel and its styles are of no use to anybody who does not sign in. */
const fetchWindow = (): Promise<typeof import("./GatewayWindow")> => import("./GatewayWindow");
const GatewayWindow = lazy(fetchWindow);

export function GatewayAdmin({ binding }: { binding: GatewayBinding }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const { session, shown, why } = useStore(admin, (s) => s);
  // Where the keyboard goes when the window closes: its button, or the password when the session is over.
  const home = useRef<HTMLElement>(null);
  useEffect(() => {
    if (!session) return undefined;
    if (!ready) endAdminSession();
    return clock().after(Math.max(0, Date.parse(session.expiresAt) - clock().now()), () => endAdminSession("over"));
  }, [session, ready]);
  /** The gateway forgets who signed in, and the service closes the channel. */
  const leave = async (): Promise<void> => {
    if (!session) return;
    endAdminSession();
    await app.actions.run("admin:out", async () => {
      await askGateway(app.agent, session.id, signOut).catch(() => undefined);
      await app.agent.bridge.call("gatewayAdmin.close", { sessionId: session.id });
    });
  };
  return (
    <>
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
          <>
            <p>{t("what")}</p>
            <Button ref={home as RefObject<HTMLButtonElement>} variant="primary" icon={<SlidersHorizontal size={16} aria-hidden="true" />} onClick={() => admin.set({ shown: true })}>
              {t("open")}
            </Button>
            {shown ? (
              <Suspense fallback={null}>
                <GatewayWindow sessionId={session.id} binding={binding} home={home} onClose={() => admin.set({ shown: false })} onEnd={endAdminSession} />
              </Suspense>
            ) : null}
          </>
        ) : (
          <>
            {why === "over" ? <Alert tone="wait" live="status" title={t("over")} /> : why ? <Refusal error={why} /> : null}
            <SignIn binding={binding} field={home as RefObject<HTMLInputElement>} />
          </>
        )}
      </Group>
      <NewKey binding={binding} />
    </>
  );
}

/** For a computer whose administrator is somebody else, or sits at another screen. */
function NewKey({ binding }: { binding: GatewayBinding }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const next = useAgent((s) => s.gateway.data?.next ?? null);
  const [invite, setInvite] = useState("");
  const making = usePending("gateway:newkey");
  const asking = usePending("gateway:usekey");
  const silent = useFailure("gateway:usekey")?.safeParams?.["reason"] === "GATEWAY_SILENT";
  const make = async (): Promise<void> => {
    const made = await app.actions.call("gateway:newkey", "gateway.enroll", { invite: invite.trim(), label: binding.label });
    if (!made.ok) return;
    setInvite("");
    reload(app, "gateway");
  };
  const use = async (): Promise<void> => {
    const used = await app.actions.call("gateway:usekey", "gateway.confirm", { gatewayId: binding.gatewayId, gatewayFingerprint: binding.gatewayFingerprint });
    if (used.ok) reload(app, "gateway", "exits");
  };
  return (
    <Group title={t("newKey")} text={t("newKeyText")}>
      <details className="more box" open={next !== null || undefined}>
        <summary>{t(next ? "newKeyWaits" : "newKeyHave")}</summary>
        {next ? (
          <div className="stack stack--tight">
            <p className="cv-muted">{t(next.status === "expired" ? "newKeyMaybe" : "newKeyGive")}</p>
            <p className="cv-field__label">{t("newKeyPublic")}</p>
            <CommandLine text={next.devicePublicKey} />
            <Fingerprint value={next.deviceFingerprint} label={t("newKeyPrint")} />
            <p className="cv-muted">{t("newKeyUse")}</p>
            {silent ? (
              <Alert tone="wait" live="status" title={t("notYet")}>
                {t("notYetText")}
              </Alert>
            ) : (
              <FailureOf name="gateway:usekey" />
            )}
            <div className="row">
              <Button variant="primary" disabled={!ready} pending={asking ? t("working") : null} onClick={() => void use()}>
                {t(silent ? "retry" : "newKeyDo")}
              </Button>
            </div>
          </div>
        ) : (
          <form
            className="stack stack--tight"
            onSubmit={(event) => {
              event.preventDefault();
              void make();
            }}
          >
            <TextArea label={t("invite")} rows={3} value={invite} onChange={(event) => setInvite(event.target.value)} />
            <FailureOf name="gateway:newkey" />
            <div className="row">
              <Button type="submit" disabled={!ready || !invite.trim()} pending={making ? t("working") : null}>
                {t("newKeyMake")}
              </Button>
            </div>
          </form>
        )}
      </details>
    </Group>
  );
}

const TUNNEL = "ssh -L 7443:localhost:7443 <user>@<gateway>";

function SignIn({ binding, field }: { binding: GatewayBinding; field: RefObject<HTMLInputElement | null> }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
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
      const opened = await openGateway(app.agent, { gatewayId: binding.gatewayId, fingerprint: binding.gatewayFingerprint, sshTarget: (canSsh && ssh.trim()) || null });
      try {
        await Promise.all([askGateway(app.agent, opened.sessionId, signIn(password)), fetchWindow()]);
      } catch (cause) {
        await app.agent.bridge.call("gatewayAdmin.close", { sessionId: opened.sessionId }).catch(() => undefined);
        throw cause;
      }
      return opened;
    });
    if (result.ok) admin.set({ session: { id: result.value.sessionId, expiresAt: result.value.expiresAt }, shown: true, why: null });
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
