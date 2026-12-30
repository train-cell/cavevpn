import { Alert, Button, CaveBackdrop, Fingerprint, Mark, TextField } from "@cavevpn/ui";
import { useEffect, useRef, useState, type FormEvent, type ReactElement } from "react";
import type { Refusal } from "../api/client";
import type { Session } from "../api/types";
import type { LiveState } from "../state/live";
import { useText } from "../text/text";
import { Problem, useTools } from "./context";
import { CopyText } from "./parts";

const text = {
  signIn: ["Σύνδεση στην πύλη", "Sign in to the gateway"],
  setup: ["Ρύθμισε την πύλη σου", "Set up your gateway"],
  recover: ["Νέος κωδικός", "New password"],
  ended: ["Η συνεδρία έληξε. Συνδέσου ξανά.", "The session has ended. Sign in again."],
  left: ["Αποσυνδέθηκες.", "You signed out."],
  password: ["Κωδικός διαχειριστή", "Administrator password"],
  newPassword: ["Νέος κωδικός διαχειριστή", "New administrator password"],
  rule: ["Τουλάχιστον 12 χαρακτήρες. Μια φράση είναι εύκολη να τη θυμάσαι.", "At least 12 characters. A phrase is easy to remember."],
  show: ["Δείξε τον κωδικό", "Show the password"],
  hide: ["Κρύψε τον κωδικό", "Hide the password"],
  enter: ["Σύνδεση", "Sign in"],
  busy: ["Ελέγχεται", "Checking"],
  forgot: ["Ξέχασα τον κωδικό", "I forgot the password"],
  back: ["Πίσω στη σύνδεση", "Back to sign in"],
  code: ["Κωδικός μίας χρήσης", "One-time code"],
  codeSetup: ["Τον δείχνει η πύλη μετά την εγκατάσταση. Για νέο, εκτέλεσε στην πύλη:", "The gateway shows it after installation. For a new one, run on the gateway:"],
  codeRecover: ["Σύνδεσου στην πύλη με SSH ή στην κονσόλα της και εκτέλεσε:", "Log in to the gateway over SSH or on its console and run:"],
  codeAfter: ["Ο κωδικός ισχύει 15 λεπτά. Αν αλλάξει ο κωδικός διαχειριστή, κλείνουν όλες οι ανοιχτές συνεδρίες.", "The code works for 15 minutes. Changing the administrator password ends every open session."],
  name: ["Όνομα της πύλης", "Name of the gateway"],
  nameHint: ["Το βλέπουν οι συσκευές που συνδέονται.", "Devices that join see it."],
  finish: ["Ολοκλήρωσε τη ρύθμιση", "Finish the setup"],
  save: ["Άλλαξε τον κωδικό", "Change the password"],
  fingerprint: ["Κωδικός αυτής της πύλης", "Code of this gateway"],
  same: ["Πρέπει να είναι ίδιος με αυτόν που δείχνει η κονσόλα της.", "It has to match the one on its console."],
  cookie: ["Αυτός ο browser δεν κρατά τη σύνδεση", "This browser does not keep the session"],
  cookieWhy: [
    "Ο κωδικός ήταν σωστός, αλλά ο browser απέρριψε το ασφαλές cookie σε διεύθυνση localhost. Άνοιξε τη σελίδα με Firefox, Chrome ή Edge, ή διαχειρίσου την πύλη από την εφαρμογή Cave VPN.",
    "The password was right, but the browser refused the secure cookie on a localhost address. Open the page in Firefox, Chrome or Edge, or manage the gateway from the Cave VPN app.",
  ],
  unreachable: ["Η πύλη δεν απαντά", "The gateway does not answer"],
  unreachableWhy: ["Οι συσκευές σου συνεχίζουν με τους κανόνες που ισχύουν ήδη. Έλεγξε ότι η πύλη είναι ανοιχτή και ότι η σύνδεση SSH δεν έκλεισε.", "Your devices go on with the rules that are already in force. Check that the gateway is on and that the SSH connection did not close."],
  other: ["Η πύλη έχει άλλη έκδοση", "The gateway has another version"],
  otherWhy: [
    "Αυτός ο πίνακας δεν ξέρει να διαβάζει τις απαντήσεις της, οπότε σταμάτησε. Καμία αλλαγή δεν στέλνεται ξανά από μόνη της. Οι συσκευές σου συνεχίζουν με τους κανόνες που ισχύουν στην πύλη.",
    "This panel cannot read its answers, so it stopped. No change is sent again by itself. Your devices go on with the rules that are in force on the gateway.",
  ],
  otherPage: ["Φόρτωσε ξανά τη σελίδα, για να έρθει ο πίνακας της νέας έκδοσης. Αν έκανες κάποια αλλαγή, δες μετά αν ισχύει.", "Load the page again to get the panel of the new version. If you were changing something, check afterwards whether it holds."],
  otherApp: ["Βάλε στην εφαρμογή και στην πύλη την ίδια έκδοση. Αν έκανες κάποια αλλαγή, δες μετά αν ισχύει.", "Install the same version of the app and of the gateway. If you were changing something, check afterwards whether it holds."],
  reload: ["Φόρτωσε ξανά τη σελίδα", "Load the page again"],
  console: ["Στην κονσόλα της πύλης:", "On the gateway's console:"],
  retry: ["Δοκίμασε ξανά", "Try again"],
} as const;

function PasswordField({ label, hint, fresh, value, onChange, autoFocus }: { label: string; hint?: string; fresh?: boolean; value: string; onChange: (value: string) => void; autoFocus?: boolean }): ReactElement {
  const say = useText(text);
  const [shown, setShown] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (autoFocus) field.current?.focus();
  }, [autoFocus]);
  return (
    <div className="gw-secret">
      <TextField
        ref={field}
        label={label}
        hint={hint}
        type={shown ? "text" : "password"}
        name="password"
        autoComplete={fresh ? "new-password" : "current-password"}
        minLength={fresh ? 12 : undefined}
        maxLength={256}
        required
        value={value}
        onChange={(event) => onChange(event.target.value)}
      />
      <button type="button" className="gw-secret__eye" aria-pressed={shown} onClick={() => setShown(!shown)}>
        {say(shown ? "hide" : "show")}
      </button>
    </div>
  );
}

function SignIn({ farewell, onForgot }: { farewell: LiveState["farewell"]; onForgot: () => void }): ReactElement {
  const say = useText(text);
  const [password, setPassword] = useState("");
  const { error, busy, refused, send } = useEntry();
  return (
    <form className="gw-stack" onSubmit={(event) => send(event, "/v1/session", { password })}>
      <h1>{say("signIn")}</h1>
      {farewell && !error ? <Alert tone="info" live="status" title={say(farewell)} /> : null}
      {refused ? (
        <Alert tone="wait" live="alert" title={say("cookie")}>
          <p>{say("cookieWhy")}</p>
        </Alert>
      ) : null}
      <Problem error={error} />
      <PasswordField autoFocus label={say("password")} value={password} onChange={setPassword} />
      <div className="gw-row">
        <Button type="submit" variant="primary" size="l" pending={busy && say("busy")}>
          {say("enter")}
        </Button>
        <Button variant="quiet" onClick={onForgot}>
          {say("forgot")}
        </Button>
      </div>
    </form>
  );
}

function WithCode({ first, onBack }: { first: boolean; onBack: () => void }): ReactElement {
  const say = useText(text);
  const [code, setCode] = useState("");
  const [password, setPassword] = useState("");
  const [label, setLabel] = useState("");
  const { error, busy, refused, send } = useEntry();
  return (
    <form className="gw-stack" onSubmit={(event) => send(event, first ? "/v1/setup" : "/v1/recovery", { code: code.trim().toUpperCase(), password, ...(first && label.trim() ? { label: label.trim() } : {}) })}>
      <h1>{say(first ? "setup" : "recover")}</h1>
      <div className="gw-stack gw-stack--tight">
        <p>{say(first ? "codeSetup" : "codeRecover")}</p>
        <CopyText value={first ? "sudo cavectl setup" : "sudo cavectl recover"} label={first ? "cavectl setup" : "cavectl recover"} />
        <p className="cv-muted">{say("codeAfter")}</p>
      </div>
      {refused ? (
        <Alert tone="wait" live="alert" title={say("cookie")}>
          <p>{say("cookieWhy")}</p>
        </Alert>
      ) : null}
      <Problem error={error} />
      <TextField label={say("code")} name="code" autoComplete="one-time-code" autoCapitalize="characters" required className="gw-code-field" placeholder="ABCD-EFGH-JKMN-PQRS" value={code} onChange={(event) => setCode(event.target.value)} />
      <PasswordField fresh label={say(first ? "password" : "newPassword")} hint={say("rule")} value={password} onChange={setPassword} />
      {first ? <TextField label={say("name")} hint={say("nameHint")} name="label" maxLength={64} value={label} onChange={(event) => setLabel(event.target.value)} /> : null}
      <div className="gw-row">
        <Button type="submit" variant="primary" size="l" pending={busy && say("busy")}>
          {say(first ? "finish" : "save")}
        </Button>
        {first ? null : (
          <Button variant="quiet" onClick={onBack}>
            {say("back")}
          </Button>
        )}
      </div>
    </form>
  );
}

function useEntry(): { error: Refusal | null; busy: boolean; refused: boolean; send: (event: FormEvent, path: string, body: object) => void } {
  const { live } = useTools();
  const [error, setError] = useState<Refusal | null>(null);
  const [busy, setBusy] = useState(false);
  const [refused, setRefused] = useState(false);
  const run = async (path: string, body: object): Promise<void> => {
    setBusy(true);
    setError(null);
    setRefused(false);
    try {
      await live.client.write<Session>("POST", path, body, { tries: 1 });
    } catch (e) {
      setError(e as Refusal);
      return setBusy(false);
    }
    try {
      // Some browsers drop secure cookies on localhost. Then the next request
      // is a stranger's, and saying "wrong password" would be a lie.
      await live.client.read<Session>("/v1/session");
      live.enter();
    } catch {
      setRefused(true);
      setBusy(false);
    }
  };
  return {
    error,
    busy,
    refused,
    send: (event, path, body) => {
      event.preventDefault();
      if (!busy) void run(path, body);
    },
  };
}

function Unreachable(): ReactElement {
  const { live } = useTools();
  const say = useText(text);
  const [busy, setBusy] = useState(false);
  return (
    <div className="gw-stack">
      <h1>{say("unreachable")}</h1>
      <p>{say("unreachableWhy")}</p>
      <div className="gw-stack gw-stack--tight">
        <p>{say("console")}</p>
        <CopyText value="sudo cavectl doctor" label="cavectl doctor" />
      </div>
      <Button
        variant="primary"
        size="l"
        pending={busy && say("busy")}
        onClick={() => {
          setBusy(true);
          void live.open().finally(() => setBusy(false));
        }}
      >
        {say("retry")}
      </Button>
    </div>
  );
}

/** The gateway was updated while this panel was open, or the app is older or newer. */
function OtherVersion(): ReactElement {
  const { live } = useTools();
  const say = useText(text);
  const page = live.transport.kind === "browser";
  const [busy, setBusy] = useState(false);
  return (
    <div className="gw-stack" role="alert">
      <h1>{say("other")}</h1>
      <p>{say("otherWhy")}</p>
      <p>{say(page ? "otherPage" : "otherApp")}</p>
      <Button
        variant="primary"
        size="l"
        pending={busy && say("busy")}
        onClick={() => {
          if (page) return location.reload();
          setBusy(true);
          void live.open().finally(() => setBusy(false));
        }}
      >
        {say(page ? "reload" : "retry")}
      </Button>
    </div>
  );
}

/** Everything before the panel: first setup, signing in, and the way back in. */
export function Gate({ state }: { state: LiveState }): ReactElement {
  const say = useText(text);
  const [forgot, setForgot] = useState(false);
  const { phase, identity } = state;
  return (
    <main className="gw-gate">
      <div className="gw-gate__side" aria-hidden="true">
        <CaveBackdrop className="gw-gate__rock" />
      </div>
      <div className="gw-gate__form">
        <p className="gw-gate__brand">
          <Mark size={28} />
          Cave VPN{identity && identity.label !== "home" ? ` · ${identity.label}` : ""}
        </p>
        {phase === "other-version" ? <OtherVersion /> : phase === "unreachable" ? <Unreachable /> : phase === "setup" ? <WithCode first onBack={() => undefined} /> : phase === "signed-out" ? forgot ? <WithCode first={false} onBack={() => setForgot(false)} /> : <SignIn farewell={state.farewell} onForgot={() => setForgot(true)} /> : null}
        {identity && phase !== "opening" && phase !== "unreachable" && phase !== "other-version" ? (
          <div className="gw-gate__code">
            <p>{say("fingerprint")}</p>
            <Fingerprint value={identity.code} label={say("fingerprint")} />
            <p className="cv-muted">{say("same")}</p>
          </div>
        ) : null}
      </div>
    </main>
  );
}
