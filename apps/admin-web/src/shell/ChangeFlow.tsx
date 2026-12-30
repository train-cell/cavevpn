import { Alert, Button, Modal, Skeleton, TextField } from "@cavevpn/ui";
import { ArrowRight, Undo2 } from "lucide-react";
import { useEffect, useRef, useState, type FormEvent, type ReactElement } from "react";
import type { Refusal } from "../api/client";
import type { Preview, Session } from "../api/types";
import type { ChangeState } from "../state/change";
import { useStore } from "../state/store";
import { useNames } from "../text/names";
import { useText } from "../text/text";
import { Problem, useThing, useTools } from "./context";

const text = {
  close: ["Κλείσιμο", "Close"],
  cancel: ["Άκυρο", "Cancel"],
  asking: ["Η πύλη υπολογίζει τι θα αλλάξει", "The gateway works out what would change"],
  what: ["Τι αλλάζει", "What changes"],
  thing: ["Στοιχείο", "Item"],
  before: ["Πριν", "Before"],
  after: ["Μετά", "After"],
  nothing: ["Δεν αλλάζει τίποτα.", "Nothing changes."],
  who: ["Ποιες συσκευές επηρεάζονται", "Which devices are affected"],
  devices: ["{n} {n|ενεργή συσκευή|ενεργές συσκευές}.", "{n} active {n|device|devices}."],
  nobody: ["Καμία ενεργή συσκευή.", "No active device."],
  more: ["και {n} ακόμη", "and {n} more"],
  back: ["Πώς γυρίζει πίσω", "How it goes back"],
  backAuto: [
    "Αφού εφαρμοστεί, έχεις ένα λεπτό για να την κρατήσεις. Αλλιώς η πύλη γυρίζει μόνη της στην προηγούμενη ρύθμιση, ακόμη κι αν κλείσει αυτό το παράθυρο ή χαθεί η σύνδεση.",
    "Once it is applied you have one minute to keep it. Otherwise the gateway goes back to the previous settings by itself, even if this window closes or the connection is lost.",
  ],
  backPlain: ["Εφαρμόζεται αμέσως. Την αναιρείς με μια νέα αλλαγή.", "It applies at once. You undo it with another change."],
  apply: ["Εφάρμοσε", "Apply"],
  applying: ["Εφαρμόζεται", "Applying"],
  look: ["Δες την ξανά", "Look again"],
  less: ["Μειώνει την προστασία", "Reduces protection"],
  cuts: ["Διακόπτει συνδέσεις", "Interrupts connections"],
  waiting: ["Η αλλαγή ισχύει δοκιμαστικά", "The change is on trial"],
  left: ["Απομένουν {n} {n|δευτερόλεπτο|δευτερόλεπτα}", "{n} {n|second|seconds} left"],
  soon: ["Η πύλη γυρίζει πίσω", "The gateway is going back"],
  check: ["Έλεγξε ότι οι συσκευές σου έχουν Internet. Αν δεν κάνεις τίποτα, η πύλη γυρίζει πίσω μόνη της.", "Check that your devices are online. If you do nothing, the gateway goes back by itself."],
  keep: ["Κράτησε την αλλαγή", "Keep the change"],
  keeping: ["Επιβεβαιώνεται", "Confirming"],
  undo: ["Γύρνα πίσω", "Go back"],
  undoing: ["Αναιρείται", "Going back"],
  kept: ["Η αλλαγή ισχύει.", "The change is in force."],
  gone: ["Η αλλαγή αναιρέθηκε.", "The change was undone."],
  timeout: ["Ο χρόνος τελείωσε και η πύλη γύρισε στην προηγούμενη ρύθμιση.", "The time ran out and the gateway went back to the previous settings."],
  restart: ["Η πύλη ξεκίνησε ξανά και γύρισε στην προηγούμενη ρύθμιση.", "The gateway started again and went back to the previous settings."],
  failed: ["Η αλλαγή δεν πέτυχε. Ισχύει η προηγούμενη ρύθμιση.", "The change failed. The previous settings are in force."],
  password: ["Επιβεβαίωσε ότι είσαι εσύ", "Confirm that it is you"],
  passwordWhy: ["Αυτή η ενέργεια χρειάζεται τον κωδικό σου. Για πέντε λεπτά δεν θα ζητηθεί ξανά.", "This action needs your password. It will not be asked again for five minutes."],
  passwordLabel: ["Κωδικός διαχειριστή", "Administrator password"],
  go: ["Συνέχεια", "Continue"],
  checking: ["Ελέγχεται", "Checking"],
} as const;

export const WARNINGS = {
  "home-address-becomes-visible": ["Οι ιστότοποι θα βλέπουν τη διεύθυνση του σπιτιού σου.", "Websites will see the address of your home."],
  "no-internet-for-group": ["Οι συσκευές αυτές δεν θα έχουν Internet μέσω της πύλης, μόνο ονόματα.", "These devices will have no Internet through the gateway, only names."],
  "offline-when-exit-is-down": ["Όταν η έξοδος δεν απαντά, οι συσκευές μένουν χωρίς Internet. Δεν περνούν ποτέ από το σπίτι.", "When the exit does not answer, the devices are offline. They never go through the house instead."],
  "open-connections-end": ["Οι ανοιχτές συνδέσεις των συσκευών θα κλείσουν.", "Open connections of the devices will end."],
  "local-device-becomes-reachable": ["Μια συσκευή του σπιτιού γίνεται προσβάσιμη από την ομάδα.", "A machine at home becomes reachable for the group."],
  "rule-stays-until-you-end-it": ["Δεν λήγει. Μένει ανοιχτή μέχρι να την κλείσεις εσύ.", "It has no end. It stays open until you close it."],
  "exception-applies-to-every-profile": ["Η εξαίρεση ισχύει σε κάθε διαδρομή, εκτός από τις διαδρομές πλήρους προστασίας.", "The exception applies to every path, except paths with full protection."],
  "returns-by-itself-without-confirmation": ["", ""],
} as const;

function Lines({ preview }: { preview: Preview }): ReactElement {
  const say = useText(text);
  const names = useNames();
  if (preview.lines.length === 0) return <p>{say("nothing")}</p>;
  return (
    <ul className="gw-diff">
      {preview.lines.map((line) => (
        <li key={line.path}>
          <p className="gw-diff__name">{names.path(line.path)}</p>
          <dl>
            <div>
              <dt>{say("before")}</dt>
              <dd>{names.value(line.path, line.before)}</dd>
            </div>
            <ArrowRight size={16} aria-hidden="true" />
            <div>
              <dt>{say("after")}</dt>
              <dd>{names.value(line.path, line.after)}</dd>
            </div>
          </dl>
          {line.risk === "none" ? null : <p className={`gw-diff__risk gw-diff__risk--${line.risk}`}>{say(line.risk === "reduces-protection" ? "less" : "cuts")}</p>}
        </li>
      ))}
    </ul>
  );
}

/** More names than this say less than the number. */
const NAMED = 8;

function Affected({ preview }: { preview: Preview }): ReactElement {
  const say = useText(text);
  const { data } = useThing("devices");
  const n = preview.affectedDevices;
  if (n === 0) return <p>{say("nobody")}</p>;
  const known = (preview.affected ?? []).flatMap((id) => data?.devices.find((d) => d.id === id)?.name ?? []);
  const shown = known.slice(0, NAMED);
  return (
    <>
      <p>{say("devices", { n })}</p>
      {shown.length > 0 ? (
        <ul className="gw-bullets">
          {shown.map((name, i) => (
            <li key={`${name} ${i}`}>{name}</li>
          ))}
          {n > shown.length ? <li>{say("more", { n: n - shown.length })}</li> : null}
        </ul>
      ) : null}
    </>
  );
}

function Review({ state }: { state: NonNullable<ChangeState["proposal"]> }): ReactElement {
  const { changes } = useTools();
  const say = useText(text);
  const warn = useText(WARNINGS);
  const { preview, step, error, title } = state;
  const warnings = (preview?.warnings ?? []).filter((w): w is keyof typeof WARNINGS => w in WARNINGS && WARNINGS[w as keyof typeof WARNINGS][0] !== "");
  const again = !preview || error?.code === "STALE_REVISION" || error?.detail === "preview-expired" || error?.detail === "change-used";
  return (
    <Modal
      open
      title={title}
      closeLabel={say("close")}
      locked={step === "applying"}
      onClose={() => changes.cancel()}
      footer={
        <>
          <Button onClick={() => changes.cancel()} disabled={step === "applying"}>
            {say("cancel")}
          </Button>
          {error && again ? (
            <Button variant="primary" onClick={() => changes.retry()}>
              {say("look")}
            </Button>
          ) : (
            <Button variant="primary" disabled={!preview || preview.lines.length === 0} pending={step === "applying" && say("applying")} onClick={() => void changes.apply()}>
              {say("apply")}
            </Button>
          )}
        </>
      }
    >
      <div className="gw-stack">
        <Problem error={error} />
        {step === "asking" ? <Skeleton rows={3} label={say("asking")} /> : null}
        {preview ? (
          <>
            <section className="gw-stack gw-stack--tight">
              <h3>{say("what")}</h3>
              <Lines preview={preview} />
            </section>
            <section className="gw-stack gw-stack--tight">
              <h3>{say("who")}</h3>
              <Affected preview={preview} />
              {warnings.length > 0 ? (
                <ul className="gw-bullets">
                  {warnings.map((w) => (
                    <li key={w}>{warn(w)}</li>
                  ))}
                </ul>
              ) : null}
            </section>
            <section className="gw-stack gw-stack--tight">
              <h3>{say("back")}</h3>
              <p>{say(preview.needsConfirmation ? "backAuto" : "backPlain")}</p>
            </section>
          </>
        ) : null}
      </div>
    </Modal>
  );
}

/** The gateway counts. This only shows how much it said was left. */
function useSecondsLeft(endsAt: number): number {
  const [left, set] = useState(() => Math.ceil((endsAt - performance.now()) / 1000));
  useEffect(() => {
    const tick = (): void => set(Math.ceil((endsAt - performance.now()) / 1000));
    tick();
    const timer = setInterval(tick, 250);
    return () => clearInterval(timer);
  }, [endsAt]);
  return Math.max(0, left);
}

function Waiting({ state }: { state: ChangeState & { waiting: NonNullable<ChangeState["waiting"]> } }): ReactElement {
  const { live, changes } = useTools();
  const say = useText(text);
  const left = useSecondsLeft(state.waiting.endsAt);
  // The end is the gateway's word, not this clock's.
  useEffect(() => {
    if (left > 0) return undefined;
    const timer = setInterval(() => void live.load("status"), 1000);
    return () => clearInterval(timer);
  }, [left, live]);
  const spoken = left > 0 && left % 15 !== 0 && left !== 10 && left !== 5 ? null : left;
  const said = useRef("");
  if (spoken !== null) said.current = spoken > 0 ? say("left", { n: spoken }) : say("soon");
  return (
    <section className="gw-trial" aria-label={say("waiting")}>
      <p className="gw-trial__clock" aria-hidden="true">
        <strong className="cv-num">{left}</strong>
      </p>
      <div className="gw-trial__text">
        <p className="gw-trial__title">{say("waiting")}</p>
        <p>{say("check")}</p>
        <p className="cv-hidden" role="status">
          {said.current}
        </p>
        <Problem error={state.error} />
      </div>
      <div className="gw-trial__actions">
        <Button icon={<Undo2 size={16} aria-hidden="true" />} pending={state.settling === "undo" && say("undoing")} disabled={state.settling === "keep"} onClick={() => void changes.settle("undo")}>
          {say("undo")}
        </Button>
        <Button variant="primary" pending={state.settling === "keep" && say("keeping")} disabled={state.settling === "undo" || left === 0} onClick={() => void changes.settle("keep")}>
          {say("keep")}
        </Button>
      </div>
    </section>
  );
}

function Password(): ReactElement {
  const { live, changes } = useTools();
  const say = useText(text);
  const [value, setValue] = useState("");
  const [error, setError] = useState<Refusal | null>(null);
  const [busy, setBusy] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  useEffect(() => field.current?.focus(), []);
  const answer = (given: boolean): void => changes.store.get().password?.resolve(given);
  const submit = async (event: FormEvent): Promise<void> => {
    event.preventDefault();
    if (busy || value === "") return;
    setBusy(true);
    setError(null);
    try {
      await live.client.write<Session>("POST", "/v1/session/password", { password: value }, { tries: 1 });
      answer(true);
    } catch (e) {
      if (live.over(e)) return;
      setError(e as Refusal);
      setBusy(false);
      field.current?.focus();
      field.current?.select();
    }
  };
  return (
    <Modal
      open
      title={say("password")}
      closeLabel={say("close")}
      onClose={() => answer(false)}
      footer={
        <>
          <Button onClick={() => answer(false)}>{say("cancel")}</Button>
          <Button variant="primary" type="submit" form="password-again" pending={busy && say("checking")}>
            {say("go")}
          </Button>
        </>
      }
    >
      <form id="password-again" className="gw-stack" onSubmit={(event) => void submit(event)}>
        <p>{say("passwordWhy")}</p>
        <Problem error={error} />
        <TextField ref={field} label={say("passwordLabel")} type="password" name="password" autoComplete="current-password" required value={value} onChange={(event) => setValue(event.target.value)} />
      </form>
    </Modal>
  );
}

const NEWS: Record<string, keyof typeof text> = { timeout: "timeout", restart: "restart", crash: "restart", admin: "gone" };

/** What is on trial and how the last one ended. It sits above every page. */
export function ChangeBand(): ReactElement | null {
  const { changes } = useTools();
  const state = useStore(changes.store, (s) => s);
  const say = useText(text);
  if (state.waiting) return <Waiting state={{ ...state, waiting: state.waiting }} />;
  if (!state.news) return null;
  const { stage, reason } = state.news;
  const kept = stage === "confirmed";
  return (
    <Alert tone={kept ? "ok" : reason === "admin" ? "info" : "wait"} live="status" title={say(kept ? "kept" : stage === "rolled-back" ? (NEWS[reason] ?? "gone") : "failed")} actions={<Button onClick={() => changes.dismiss()}>{say("close")}</Button>} />
  );
}

export function ChangeDialogs(): ReactElement {
  const { changes } = useTools();
  const state = useStore(changes.store, (s) => s);
  return (
    <>
      {state.proposal ? <Review state={state.proposal} /> : null}
      {state.password ? <Password /> : null}
    </>
  );
}
