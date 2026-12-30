import { useCallback, useEffect, useRef, useState, type Dispatch, type ReactElement, type Ref, type SetStateAction } from "react";
import type { ExitDraft } from "@cavevpn/contracts";
import { Alert, Fingerprint, Segmented, Skeleton, TextField } from "@cavevpn/ui";
import { useApp, useFailure, useText } from "../app";
import { texts } from "../lib/text";
import { CommandLine } from "./parts";
import { NO_VALUES, fieldOf, typedText, unwritable, type TypedField, type TypedKey, type TypedValues } from "./typedExit";

const T = texts({
  server: ["Server και θύρα", "Server and port"],
  serverHint: ["Για παράδειγμα vpn.example.org:51820. Στα αρχεία WireGuard λέγεται Endpoint.", "For example vpn.example.org:51820. WireGuard files call it Endpoint."],
  serverKey: ["Δημόσιο κλειδί του server", "Public key of the server"],
  serverKeyHint: ["Στα αρχεία WireGuard είναι το PublicKey, κάτω από το [Peer].", "WireGuard files call it PublicKey, under [Peer]."],
  whose: ["Ιδιωτικό κλειδί αυτού του υπολογιστή", "Private key of this computer"],
  own: ["Έχω ένα", "I have one"],
  made: ["Να φτιαχτεί εδώ", "Make one here"],
  ownKey: ["Ιδιωτικό κλειδί", "Private key"],
  ownKeyHint: ["Πηγαίνει στην υπηρεσία του Cave VPN και, όταν αποθηκεύσεις, φυλάσσεται κρυπτογραφημένο σε αυτόν τον υπολογιστή. Δεν εμφανίζεται ξανά.", "It goes to the Cave VPN service and, when you save, it is kept encrypted on this computer. It is not shown again."],
  wiped: ["Για ασφάλεια σβήστηκε από εδώ. Γράψε το ξανά για νέο έλεγχο.", "For safety it was cleared here. Enter it again for another check."],
  preparing: ["Δημιουργία κλειδιού", "Making a key"],
  madeText: ["Το ιδιωτικό κλειδί μένει στην υπηρεσία αυτού του υπολογιστή. Δώσε στον server το δημόσιο κλειδί και γράψε εδώ όσα σου δώσει εκείνος.", "The private key stays with the service on this computer. Give the server the public key, and enter here what it gives you."],
  print: ["Αποτύπωμα κλειδιού", "Key fingerprint"],
  addresses: ["Διευθύνσεις μέσα στη σήραγγα", "Addresses inside the tunnel"],
  addressesHint: ["Όσες έδωσε ο server σε αυτόν τον υπολογιστή, για παράδειγμα 10.8.0.2/32. Χώρισέ τις με κόμμα.", "Those that the server gave this computer, for example 10.8.0.2/32. Separate them with commas."],
  dns: ["DNS (προαιρετικά)", "DNS (optional)"],
  dnsHint: ["Η διεύθυνση που απαντά στα ερωτήματα μέσα στη σήραγγα. Χωρίς αυτήν η έξοδος δουλεύει μόνο με τα τοπικά φίλτρα.", "The address that answers queries inside the tunnel. Without it the exit works only with the local filters."],
  more: ["Περισσότερες τιμές", "More values"],
  networks: ["Δίκτυα μέσα από τη σήραγγα", "Networks through the tunnel"],
  networksHint: ["Το 0.0.0.0/0 είναι όλο το IPv4 και το ::/0 όλο το IPv6. Χρειάζεται τουλάχιστον το ένα.", "0.0.0.0/0 is all of IPv4 and ::/0 all of IPv6. At least one of them is needed."],
  presharedKey: ["Επιπλέον κοινό κλειδί (προαιρετικά)", "Extra shared key (optional)"],
  presharedKeyHint: ["Μόνο αν σου το έδωσε ο server. Στα αρχεία WireGuard λέγεται PresharedKey.", "Only if the server gave you one. WireGuard files call it PresharedKey."],
  mtu: ["MTU (προαιρετικά)", "MTU (optional)"],
  mtuHint: ["Από 1280 έως 9000. Άφησέ το κενό αν δεν ξέρεις.", "From 1280 to 9000. Leave it empty if you do not know."],
  keepalive: ["Σήμα παρουσίας ανά δευτερόλεπτα (προαιρετικά)", "Keepalive in seconds (optional)"],
  keepaliveHint: ["Συνήθως 25. Κρατά ανοιχτή τη διαδρομή πίσω από ένα router.", "Usually 25. It keeps the way open behind a router."],
  unusable: ["Οι τιμές δεν μπορούν να χρησιμοποιηθούν", "The values cannot be used"],
});

/** Two fields hold a secret. Nothing else on the page does, and they are empty once it was read or when they go away. */
function useSecret(): { ref: Ref<HTMLInputElement>; value: () => string; clear: () => void } {
  const field = useRef<HTMLInputElement | null>(null);
  const clear = useCallback(() => {
    if (field.current) field.current.value = "";
  }, []);
  const ref = useCallback(
    (input: HTMLInputElement) => {
      field.current = input;
      return () => {
        clear();
        field.current = null;
      };
    },
    [clear],
  );
  return { ref, value: useCallback(() => field.current?.value ?? "", []), clear };
}

type Secret = "ownKey" | "presharedKey";

/** What stays while the dialog is open. Of the secrets it knows only which ones were typed and are gone. */
export interface Typed {
  values: TypedValues;
  whose: "own" | "made";
  wiped: readonly Secret[];
}
export const NOTHING_TYPED: Typed = { values: NO_VALUES, whose: "own", wiped: [] };

interface ByHandProps {
  /** The button that checks the values belongs to the dialog and names this form. */
  id: string;
  typed: Typed;
  onChange: Dispatch<SetStateAction<Typed>>;
  /** The exit whose configuration this replaces. */
  replaces?: string;
  /** What a code of the service means. */
  word: (code: string) => string;
  onDraft: (draft: ExitDraft) => void;
}

/** An exit without a file. What is typed becomes the text of one, and the service judges it as it judges every file. */
export function ExitByHand({ id, typed, onChange, replaces, word, onDraft }: ByHandProps): ReactElement {
  const app = useApp();
  const t = useText(T);
  const { values, whose, wiped } = typed;
  const [made, setMade] = useState<{ publicKey: string; fingerprint: string } | null>(null);
  const [wrong, setWrong] = useState<Partial<Record<TypedField, string>>>({});
  const [others, setOthers] = useState<string[]>([]);
  const [open, setOpen] = useState(wiped.includes("presharedKey"));
  const own = useSecret();
  const shared = useSecret();
  const form = useRef<HTMLFormElement>(null);
  const noKey = useFailure("exit:key") !== null;

  const needsKey = whose === "made" && !made;
  useEffect(() => {
    if (needsKey) void app.actions.call("exit:key", "exits.deviceKey", {}).then((r) => r.ok && setMade(r.value));
  }, [app, needsKey]);

  const tell = (found: Partial<Record<TypedField, string>>): void => {
    setWrong(found);
    if (HIDDEN.some((field) => found[field])) setOpen(true);
    requestAnimationFrame(() => form.current?.querySelector<HTMLElement>("[aria-invalid=true]")?.focus());
  };
  const check = async (): Promise<void> => {
    const secrets: Record<Secret, string> = { ownKey: own.value(), presharedKey: shared.value() };
    const key: TypedKey = whose === "own" ? { privateKey: secrets.ownKey, presharedKey: secrets.presharedKey } : { devicePublicKey: made?.publicKey ?? "" };
    setOthers([]);
    const missing = unwritable(values, key);
    if (Object.keys(missing).length) return tell(missing);
    setWrong({});
    const { format, text } = typedText(values, key);
    const result = await app.actions.run("exit:file", () => {
      own.clear();
      shared.clear();
      onChange((all) => ({ ...all, wiped: (["ownKey", "presharedKey"] as const).filter((field) => secrets[field]) }));
      if (secrets.presharedKey) setOpen(true);
      return app.agent.bridge.inspectExitText(format, text, replaces);
    });
    if (!result.ok) return;
    const { problems } = result.value;
    if (!problems.length) return onDraft(result.value);
    const found: Partial<Record<TypedField, string>> = {};
    const rest: string[] = [];
    for (const { field, code } of problems) {
      const at = fieldOf(field);
      if (at) found[at] ??= code;
      else if (!rest.includes(code)) rest.push(code);
    }
    setOthers(rest);
    tell(found);
  };

  const error = (field: TypedField): string | null => (wrong[field] ? word(wrong[field]) : null);
  const set = (field: keyof TypedValues, value: string): void => {
    onChange((all) => ({ ...all, values: { ...all.values, [field]: value } }));
    setWrong(({ [field]: _gone, ...all }) => all);
  };
  const input = (field: keyof TypedValues, maxLength: number, more: { inputMode?: "numeric" } = {}): ReactElement => (
    <TextField label={t(field)} hint={t(`${field}Hint`)} error={error(field)} value={values[field]} maxLength={maxLength} autoCapitalize="none" onChange={(e) => set(field, e.target.value)} {...more} />
  );
  const secret = (field: Secret, ref: Ref<HTMLInputElement>): ReactElement => (
    <TextField ref={ref} type="password" label={t(field)} hint={t(wiped.includes(field) ? "wiped" : `${field}Hint`)} error={error(field)} maxLength={200} onChange={() => setWrong(({ [field]: _gone, ...all }) => all)} />
  );
  return (
    <form
      ref={form}
      id={id}
      className="box"
      noValidate
      onSubmit={(event) => {
        event.preventDefault();
        void check();
      }}
    >
      {others.length ? (
        <Alert tone="bad" live="alert" title={t("unusable")}>
          <ul>
            {others.map((code) => (
              <li key={code}>{word(code)}</li>
            ))}
          </ul>
        </Alert>
      ) : null}
      {input("server", 400)}
      {input("serverKey", 200)}
      <div className="row row--between">
        <span aria-hidden="true">{t("whose")}</span>
        <Segmented label={t("whose")} name={`${id}-key`} value={whose} onChange={(next) => onChange((all) => ({ ...all, whose: next }))} choices={(["own", "made"] as const).map((value) => ({ value, label: t(value) }))} />
      </div>
      {whose === "own" ? (
        secret("ownKey", own.ref)
      ) : made ? (
        <div className="stack stack--tight">
          <p className="cv-muted">{t("madeText")}</p>
          <CommandLine text={made.publicKey} isKey />
          <Fingerprint value={made.fingerprint} label={t("print")} />
          {error("ownKey") ? <Alert tone="bad" live="alert" title={error("ownKey")!} /> : null}
        </div>
      ) : noKey ? null : (
        <Skeleton rows={2} label={t("preparing")} />
      )}
      {input("addresses", 400)}
      {input("dns", 400)}
      <details className="more" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
        <summary>{t("more")}</summary>
        <div>
          {input("networks", 4000)}
          {whose === "own" ? secret("presharedKey", shared.ref) : null}
          {input("mtu", 5, { inputMode: "numeric" })}
          {input("keepalive", 5, { inputMode: "numeric" })}
        </div>
      </details>
    </form>
  );
}

/** They lie in the part that is closed at first. */
const HIDDEN: readonly TypedField[] = ["networks", "presharedKey", "mtu", "keepalive"];
