import { useCallback, useEffect, useRef, useState, type ReactElement, type ReactNode, type RefObject } from "react";
import { FileUp, ListChecks } from "lucide-react";
import type { ApiError, Exit, ExitDraft, RequestOf } from "@cavevpn/contracts";
import { Alert, Button, ChoiceCards, Fingerprint, Modal, Segmented, Skeleton, TextField, reasonText, useToast } from "@cavevpn/ui";
import { go, openDialog, useAgent, useApp, useFailure, useLang, usePanel, usePending, useText } from "../app";
import { geoIndex } from "../atlas/assets";
import { EXIT_SERVER } from "../lib/commands";
import { texts } from "../lib/text";
import { PlaceField } from "../places/PlaceField";
import { exitKind } from "../places/exitText";
import { routeText } from "../state/facts";
import { isConfirmed } from "../state/agent";
import { carryingExit, isBroken } from "../state/connection";
import type { Dialog } from "../state/ui";
import { AdviceText, useAdvice } from "../shell/Advice";
import { AddressKindField, type AddressKind } from "./AddressKind";
import { CheckService } from "./CheckService";
import { Copyable } from "./Copyable";
import { ExitByHand, NOTHING_TYPED, type Typed } from "./ExitByHand";
import { FailureOf } from "./parts";

const T = texts({
  add: ["Προσθήκη εξόδου", "Add exit"],
  compareTitle: ["Σύγκριση εξόδων", "Compare exits"],
  compareFor: ["Όσες δέχεται το προφίλ «{name}». Το κείμενο δεν επιλέγει έξοδο, αυτό το κάνεις εσύ στη λίστα.", "Those that the profile “{name}” accepts. The text selects no exit, you do that in the list."],
  compareAll: ["Όλες οι έξοδοι. Το κείμενο δεν επιλέγει έξοδο, αυτό το κάνεις εσύ στη λίστα.", "All exits. The text selects no exit, you do that in the list."],
  comparing: ["Σύγκριση…", "Comparing…"],
  compareOld: ["Οι έξοδοι άλλαξαν στο μεταξύ, οπότε το κείμενο δεν ισχύει πια.", "The exits have changed meanwhile, so the text no longer holds."],
  compareAgain: ["Νέα σύγκριση", "Compare again"],
  edit: ["Επεξεργασία εξόδου", "Edit exit"],
  remove: ["Αφαίρεση εξόδου", "Remove exit"],
  close: ["Κλείσιμο", "Close"],
  cancel: ["Ακύρωση", "Cancel"],
  back: ["Πίσω", "Back"],
  next: ["Συνέχεια", "Continue"],
  step1: ["Πηγή", "Source"],
  step2: ["Έλεγχος", "Check"],
  step3: ["Αποθήκευση", "Save"],
  source: ["Τι έχεις;", "What do you have?"],
  wireguard: ["Αρχείο WireGuard", "WireGuard file"],
  wireguardText: ["Ένα αρχείο .conf από server ή υπηρεσία που ήδη έχεις. Το κλειδί του πηγαίνει στην ασφαλή αποθήκη του υπολογιστή.", "A .conf file from a server or a service you already have. Its key goes to the secure storage of this computer."],
  server: ["Δικός μου server", "My own server"],
  serverText: ["Ένα Linux σε άλλο δίκτυο με το cavectl. Το ιδιωτικό κλειδί δεν φεύγει ποτέ από αυτόν τον υπολογιστή.", "A Linux machine on another network with cavectl. The private key never leaves this computer."],
  hand: ["Στοιχεία με το χέρι", "Details by hand"],
  handText: ["Γράφεις εσύ τη διεύθυνση και τα κλειδιά ενός server WireGuard, χωρίς αρχείο.", "You type the address and the keys of a WireGuard server, without a file."],
  gateway: ["Πύλη στο σπίτι μου", "Gateway in my home"],
  gatewayText: ["Κρατά την οικιακή IP. Ρυθμίζεται από τις Συσκευές.", "Keeps the home IP. It is set up in Devices."],
  whichPc: ["Ποιος υπολογιστής είναι αυτός για τον server;", "Which computer is this for the server?"],
  first: ["Ο πρώτος", "The first one"],
  another: ["Ένας ακόμη", "One more"],
  installTitle: ["Εγκατάστησε το πακέτο στον server", "Install the package on the server"],
  // The one place that says where the package comes from.
  installText: ["Δεν υπάρχει ακόμη έτοιμο πακέτο για λήψη. Το φτιάχνεις στον δικό σου υπολογιστή από τον κώδικα του έργου, με την εντολή που έχει ο οδηγός «Δικός μου server εξόδου» στη Βοήθεια. Αντέγραψέ το στον server και τρέξε εκεί την παρακάτω εντολή, στον φάκελο που το περιέχει και με το πραγματικό όνομα του αρχείου. Αν υπάρχει ήδη, προχώρα.", "There is no package to download yet. You build it on your own computer from the source of the project, with the command that the guide “My own exit server” in Help has. Copy it to the server and run the command below there, in the folder that holds it and with the real name of the file. If it is installed already, go on."],
  keyTitle: ["Δώσε στον server το δημόσιο κλειδί σου", "Give the server your public key"],
  keyText: ["Τρέξε την εντολή στον server. Το δημόσιο κλειδί δεν είναι μυστικό.", "Run the command on the server. The public key is not a secret."],
  compare: ["Η εντολή δείχνει ένα αποτύπωμα και ρωτά αν είναι ίδιο με αυτό. Απάντησε ναι μόνο αν συμπίπτουν όλα τα ψηφία.", "The command shows a fingerprint and asks if it is the same as this one. Say yes only if every digit matches."],
  confirmTitle: ["Επιβεβαίωσε από νέα σύνδεση SSH", "Confirm from a new SSH connection"],
  confirmText: ["Άνοιξε δεύτερη σύνδεση SSH και τρέξε αυτή την εντολή. Είναι βήμα ασφαλείας: αποδεικνύει ότι μπαίνεις ακόμη στον server. Αν δεν τρέξει εγκαίρως, ο server επιστρέφει μόνος του στην προηγούμενη κατάσταση και το αρχείο δεν οδηγεί πουθενά. Τότε ξεκίνα ξανά από το προηγούμενο βήμα: με το ίδιο κλειδί ο υπολογιστής κρατά τη θέση του.", "Open a second SSH connection and run this command. It is a safety step: it proves that you can still get into the server. If it does not run in time, the server returns to its earlier state by itself and the file leads nowhere. Then start again from the step before: with the same key this computer keeps its place."],
  print: ["Αποτύπωμα κλειδιού", "Key fingerprint"],
  fileTitle: ["Φέρε εδώ το αρχείο που έφτιαξε ο server", "Bring the file that the server made"],
  fileText: ["Η εντολή γράφει το cavevpn-exit.json στον φάκελο όπου την έτρεξες. Αντέγραψέ το σε αυτόν τον υπολογιστή και άνοιξέ το με την «Επιλογή αρχείου». Περιέχει μόνο δημόσια στοιχεία.", "The command writes cavevpn-exit.json in the folder where you ran it. Copy it to this computer and open it with “Choose file”. It holds public details only."],
  choose: ["Επιλογή αρχείου", "Choose file"],
  reading: ["Έλεγχος αρχείου…", "Checking the file…"],
  check: ["Έλεγχος", "Check"],
  checking: ["Έλεγχος…", "Checking…"],
  preparing: ["Δημιουργία κλειδιού", "Making a key"],
  found: ["Αυτά βρέθηκαν στο αρχείο. Κλειδιά και διευθύνσεις δεν εμφανίζονται.", "This is what the file holds. Keys and addresses are not shown."],
  foundTyped: ["Έτσι διαβάστηκαν όσα έγραψες. Κλειδιά και διευθύνσεις δεν εμφανίζονται.", "This is how your values were read. Keys and addresses are not shown."],
  name: ["Όνομα", "Name"],
  kind: ["Τύπος", "Type"],
  families: ["Οικογένειες IP", "IP families"],
  both: ["IPv4 και IPv6", "IPv4 and IPv6"],
  ipv4: ["IPv4", "IPv4"],
  ipv6: ["IPv6", "IPv6"],
  dns: ["DNS", "DNS"],
  dnsYes: ["Μέσα στη σήραγγα", "Inside the tunnel"],
  dnsNo: ["Δεν δίνει. Χρειάζεται προφίλ όπου απαντούν τα τοπικά φίλτρα", "None. It needs a profile where the local filters answer"],
  modes: ["Ταιριάζει με", "Fits"],
  modesNone: ["Κανέναν τύπο προφίλ", "No type of profile"],
  psk: ["Επιπλέον κοινό κλειδί", "Extra shared key"],
  yes: ["Ναι", "Yes"],
  no: ["Όχι", "No"],
  ip: ["Αναμενόμενη δημόσια IP", "Expected public IP"],
  ipYes: ["Την ορίζει το αρχείο", "Set by the file"],
  ipNo: ["Δεν υπάρχει. Με υπηρεσία ελέγχου μπορείς να την επιβεβαιώσεις μετά την πρώτη σύνδεση.", "Not set. With a check service you can confirm it after the first connection."],
  problems: ["Το αρχείο δεν μπορεί να χρησιμοποιηθεί", "The file cannot be used"],
  line: ["γραμμή {n}", "line {n}"],
  other: ["Άλλο αρχείο", "Another file"],
  duplicate: ["Αυτή η έξοδος υπάρχει ήδη ως «{name}»", "This exit already exists as “{name}”"],
  duplicateText: ["Μπορείς να ενημερώσεις την υπάρχουσα με το νέο αρχείο.", "You can update the existing one with the new file."],
  update: ["Ενημέρωση της υπάρχουσας", "Update the existing one"],
  label: ["Όνομα εξόδου", "Exit name"],
  labelBad: ["Γράψε ένα όνομα.", "Write a name."],
  place: ["Χώρα ή πόλη", "Country or city"],
  placeText: ["Τη δηλώνεις εσύ. Άφησέ την κενή αν δεν ξέρεις. Δεν γίνεται αναζήτηση στο Internet.", "You declare it. Leave it empty if you do not know. Nothing is looked up online."],
  placeKind: ["Πόσο σίγουρη είναι η θέση", "How certain the location is"],
  "pk.physical": ["Ξέρω πού είναι ο server", "I know where the server is"],
  "pk.declared": ["Τη δηλώνει ο πάροχος", "The provider says so"],
  cost: ["Κόστος (προαιρετικά)", "Cost (optional)"],
  costHint: ["Για δική σου χρήση, για παράδειγμα «5 € τον μήνα».", "For your own use, for example “5 € a month”."],
  save: ["Αποθήκευση", "Save"],
  saving: ["Αποθήκευση…", "Saving…"],
  noConnect: ["Η αποθήκευση δεν ξεκινά σύνδεση.", "Saving does not start a connection."],
  saved: ["Η έξοδος αποθηκεύτηκε.", "The exit was saved."],
  savedAs: ["Αποθηκεύτηκε ως «{label}», γιατί υπάρχει ήδη έξοδος με το όνομα «{name}»", "Saved as “{label}”, because an exit named “{name}” exists already"],
  secretStore: ["Η ασφαλής αποθήκη κλειδιών είναι κλειδωμένη", "The secure key storage is locked"],
  secretStoreText: ["Ξεκλείδωσέ την από το λειτουργικό και δοκίμασε ξανά. Δεν αποθηκεύτηκε τίποτα.", "Unlock it in the operating system and try again. Nothing was stored."],
  replace: ["Νέα στοιχεία σύνδεσης", "New connection details"],
  replaceText: ["Αλλάζουν τη σύνδεση και κρατούν όνομα, τοποθεσία και προφίλ.", "They change the connection and keep the name, the location and the profiles."],
  serverFile: ["Αρχείο του server", "File from the server"],
  byHand: ["Με το χέρι", "By hand"],
  retype: ["Διόρθωση στοιχείων", "Correct the details"],
  difference: ["Σε σχέση με ό,τι ισχύει τώρα", "Compared with what is there now"],
  afterwards: ["Μετά την αλλαγή", "After the change"],
  same: ["Χωρίς αλλαγή", "No change"],
  sameKey: ["Το ίδιο κλειδί", "The same key"],
  otherOne: ["Αλλάζει", "Changes"],
  otherKey: ["Άλλο κλειδί", "Another key"],
  allSame: ["Δεν υπάρχει διαφορά από ό,τι ισχύει τώρα, οπότε η σύνδεση δεν αλλάζει.", "There is no difference from what is there now, so the connection does not change."],
  notCompared: ["Δεν γίνεται σύγκριση με ό,τι ισχύει τώρα, γιατί το κλειδί του δεν διαβάζεται. Με την αποθήκευση αντικαθίστανται όλα.", "It cannot be compared with what is there now, because its key cannot be read. Saving replaces everything."],
  twin: ["Τα ίδια στοιχεία έχει ήδη η έξοδος «{name}»", "The exit “{name}” already has the same details"],
  "of.server": ["Διεύθυνση server", "Server address"],
  "of.serverKey": ["Κλειδί server", "Server key"],
  "of.ownKey": ["Κλειδί αυτού του υπολογιστή", "Key of this computer"],
  "of.presharedKey": ["Επιπλέον κοινό κλειδί", "Extra shared key"],
  "of.addresses": ["Διευθύνσεις στη σήραγγα", "Addresses in the tunnel"],
  "of.dns": ["DNS", "DNS"],
  "of.networks": ["Δίκτυα", "Networks"],
  "of.mtu": ["MTU", "MTU"],
  "of.keepalive": ["Σήμα παρουσίας", "Keepalive"],
  "of.expectedIp": ["Αναμενόμενη δημόσια IP", "Expected public IP"],
  inUse: ["Η έξοδος είναι ενεργή", "The exit is in use"],
  inUseText: ["Με την αποθήκευση δοκιμάζεται αμέσως σύνδεση με τα νέα στοιχεία. Μετά έχεις ένα λεπτό να πεις ότι δουλεύει. Αλλιώς επιστρέφουν τα προηγούμενα.", "Saving tries a connection with the new details at once. Then you have one minute to say that it works. Otherwise the earlier ones come back."],
  notNow: ["Η έξοδος χρησιμοποιείται, αλλά η σύνδεση δεν είναι ανοιχτή", "The exit is in use, but the connection is not open"],
  notNowText: ["Τα στοιχεία της αλλάζουν αφού αποσυνδεθείς ή διαλέξεις άλλη έξοδο. Όνομα και τοποθεσία αλλάζουν και τώρα.", "Its details can change after you disconnect or choose another exit. The name and the location can change now."],
  trying: ["Δοκιμάζονται τα νέα στοιχεία. Θα σου ζητηθεί επιβεβαίωση.", "The new details are being tried. You will be asked to confirm them."],
  gone: ["Η έξοδος δεν υπάρχει πια", "The exit no longer exists"],
  goneText: ["Την αφαίρεσε άλλο παράθυρο ή άλλο πρόγραμμα όσο ήταν ανοιχτή εδώ. Από εδώ δεν αποθηκεύτηκε τίποτα και καμία άλλη έξοδος δεν πήρε τη θέση της.", "Another window or another program removed it while it was open here. Nothing was saved from here, and no other exit took its place."],
  removeText: ["Η έξοδος «{name}» και το κλειδί της θα διαγραφούν από αυτόν τον υπολογιστή. Ο server δεν αλλάζει.", "The exit “{name}” and its key will be deleted from this computer. The server does not change."],
  affected: ["Επηρεάζονται αυτά τα προφίλ", "These profiles are affected"],
  affectedText: ["Θα μείνουν χωρίς αυτή την έξοδο. Δεν θα διαλεχτεί άλλη στη θέση της.", "They will be left without this exit. No other one is chosen in its place."],
  notAffected: ["Κανένα προφίλ δεν τη χρησιμοποιεί.", "No profile uses it."],
  active: ["Η έξοδος είναι ενεργή. Αποσυνδέσου πρώτα.", "The exit is in use. Disconnect first."],
  removing: ["Αφαίρεση…", "Removing…"],
  removed: ["Η έξοδος αφαιρέθηκε.", "The exit was removed."],
  // Warnings of the import
  IPV4_BLOCKED: ["Η έξοδος δεν δίνει IPv4. Το IPv4 θα μένει κλειστό όσο είσαι συνδεδεμένος.", "The exit has no IPv4. IPv4 stays off while you are connected."],
  IPV6_BLOCKED: ["Η έξοδος δεν δίνει IPv6. Το IPv6 θα μένει κλειστό όσο είσαι συνδεδεμένος.", "The exit has no IPv6. IPv6 stays off while you are connected."],
  NO_DNS: ["Δεν ορίζεται DNS. Δουλεύει μόνο με προφίλ όπου στα ερωτήματα DNS απαντούν τα τοπικά φίλτρα.", "No DNS is set. It works only with a profile where the local filters answer DNS queries."],
  ENDPOINT_BY_NAME: ["Ο server έχει όνομα και όχι διεύθυνση IP. Για να τον βρει, ο υπολογιστής ρωτά το DNS πριν ανοίξει η σήραγγα.", "The server has a name and not an IP address. To find it, this computer asks DNS before the tunnel opens."],
  SEARCH_DOMAIN_IGNORED: ["Ορίζεται domain αναζήτησης. Δεν χρησιμοποιείται.", "A search domain is set. It is not used."],
  LISTEN_PORT_IGNORED: ["Το αρχείο ορίζει τοπική θύρα. Δεν χρησιμοποιείται.", "The file sets a local port. It is not used."],
  // Problems of the import
  EMPTY: ["Το αρχείο είναι κενό", "The file is empty"],
  TOO_LARGE: ["Το αρχείο είναι πολύ μεγάλο", "The file is too large"],
  NOT_TEXT: ["Δεν είναι αρχείο κειμένου", "It is not a text file"],
  FORBIDDEN_DIRECTIVE: ["Εκτελεί εντολές ή αλλάζει δρομολόγηση μόνο του, και αυτό δεν επιτρέπεται", "It runs commands or changes routing by itself, which is not allowed"],
  UNKNOWN_DIRECTIVE: ["Το πεδίο δεν υποστηρίζεται", "The field is not supported"],
  UNKNOWN_SECTION: ["Το τμήμα δεν υποστηρίζεται", "The section is not supported"],
  MALFORMED_LINE: ["Δεν έχει τη σωστή μορφή", "It does not have the right form"],
  DUPLICATE: ["Υπάρχει δύο φορές", "It is there twice"],
  MISSING: ["Λείπει", "It is missing"],
  INVALID_KEY: ["Δεν είναι έγκυρο κλειδί", "It is not a valid key"],
  INVALID_ADDRESS: ["Δεν είναι έγκυρη διεύθυνση", "It is not a valid address"],
  INVALID_ENDPOINT: ["Δεν είναι έγκυρη διεύθυνση server με θύρα", "It is not a valid server address with a port"],
  INVALID_NUMBER: ["Ο αριθμός είναι εκτός ορίων", "The number is out of range"],
  MULTIPLE_PEERS: ["Περιέχει πάνω από έναν server", "It holds more than one server"],
  NO_DEFAULT_ROUTE: ["Δεν καλύπτει όλη την κίνηση, άρα μέρος της θα έμενε έξω από τη σήραγγα", "It does not cover all traffic, so part of it would stay outside the tunnel"],
  CONTAINS_SECRET: ["Περιέχει μυστικό κλειδί. Ένα αρχείο server δεν πρέπει ποτέ να έχει. Φτιάξε το ξανά με την εντολή του οδηγού", "It holds a secret key. A server file must never have one. Make it again with the command of this guide"],
  OTHER_DEVICE: ["Φτιάχτηκε για άλλον υπολογιστή. Τρέξε στον server την εντολή με το κλειδί αυτού του υπολογιστή", "It was made for another computer. Run the command on the server with the key of this computer"],
  NEWER_VERSION: ["Φτιάχτηκε από νεότερη έκδοση. Ενημέρωσε την εφαρμογή", "It was made by a newer version. Update the app"],
  EXPIRED: ["Έχει λήξει", "It has expired"],
});

type Key = keyof typeof T;
type Source = "wireguard" | "server" | "hand" | "gateway";

export default function ExitDialogs({ dialog }: { dialog: Dialog }): ReactElement {
  const app = useApp();
  const close = useCallback(() => openDialog(app, null), [app]);
  if (dialog.kind === "exit-add") return <AddDialog dialog={dialog} onClose={close} />;
  if (dialog.kind === "exit-compare") return <CompareDialog onClose={close} />;
  if (dialog.kind === "exit-edit") return <EditDialog exitId={dialog.exitId} onClose={close} />;
  return <RemoveDialog exitId={dialog.exitId} onClose={close} />;
}

function Steps({ at }: { at: 1 | 2 | 3 }): ReactElement {
  const t = useText(T);
  return (
    <ol className="steps">
      {([1, 2, 3] as const).map((n) => (
        <li key={n} aria-current={n === at ? "step" : undefined}>
          {t(`step${n}`)}
        </li>
      ))}
    </ol>
  );
}

/** A locked key store has its own sentence, because the person can fix it. */
function SaveFailure({ name }: { name: string }): ReactElement | null {
  const t = useText(T);
  const failure = useFailure(name);
  const store = useAgent((s) => s.service.data?.service.secretStore ?? "ready");
  if (!failure || badLabel(failure)) return null;
  if (store === "locked" && failure.reasonCode !== "AGENT_UNREACHABLE") {
    return (
      <Alert tone="bad" live="alert" title={t("secretStore")}>
        {t("secretStoreText")}
      </Alert>
    );
  }
  return <FailureOf name={name} />;
}

/** What a code of the service means, in the words of these dialogs where they have some. */
function useWord(): (code: string) => string {
  const t = useText(T);
  const lang = useLang();
  return (code) => (Object.hasOwn(T, code) ? t(code as Key) : reasonText(code, lang).title);
}

/** Whether the connection goes through an exit now, or waits for it. Only an open one can try new details and go back. */
const useUse = (exitId: string | null): "open" | "waiting" | null =>
  useAgent((s) => {
    if (exitId === null || !isConfirmed(s)) return null;
    if (carryingExit(s) === exitId && !isBroken(s.snapshot) && s.snapshot.operation?.result !== "pending") return "open";
    return [s.snapshot.activeExitId, s.snapshot.requestedExitId].includes(exitId) ? "waiting" : null;
  });

function InUse({ use }: { use: "open" | "waiting" }): ReactElement {
  const t = useText(T);
  const open = use === "open";
  return (
    <Alert tone="wait" title={t(open ? "inUse" : "notNow")}>
      {t(open ? "inUseText" : "notNowText")}
    </Alert>
  );
}

/** After the messages are there, the keyboard goes to the first field that has one. */
const toFirstError = (part: RefObject<HTMLElement | null>): void => void requestAnimationFrame(() => part.current?.querySelector<HTMLElement>("[aria-invalid=true]")?.focus());

/** The service refuses a name of invisible characters, which looks empty and is not. */
const badLabel = (failure: ApiError | null): boolean => failure?.reasonCode === "INVALID_REQUEST" && failure.safeParams?.["field"] === "label";

function AddDialog({ dialog, onClose }: { dialog: Extract<Dialog, { kind: "exit-add" }>; onClose: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const toast = useToast();
  const exits = useAgent((s) => s.exits.data) ?? [];
  const [step, setStep] = useState<1 | 2 | 3>(1);
  const [source, setSource] = useState<Source>(dialog.source ?? "wireguard");
  const [draft, setDraft] = useState<ExitDraft | null>(null);
  const [replace, setReplace] = useState<string | null>(null);
  const [details, setDetails] = useState<Details>({ label: "", locationId: dialog.locationId ?? null, locationKind: "declared", costNote: "", addressKind: null });
  const [typed, setTyped] = useState<Typed>(NOTHING_TYPED);
  const [tried, setTried] = useState(false);
  const word = useWord();
  const use = useUse(replace);
  const reading = usePending("exit:file");
  const saving = usePending("exit:save");
  const fields = useRef<HTMLDivElement>(null);
  useEffect(() => () => app.actions.forget("exit:file", "exit:save", "exit:key"), [app]);

  const show = (found: ExitDraft): void => {
    setDraft(found);
    setReplace(null);
    setDetails((d) => ({ ...d, label: d.label || found.suggestedLabel }));
    setStep(2);
  };
  const pick = async (): Promise<void> => {
    const result = await app.actions.run("exit:file", () => app.agent.bridge.importExitFile(source === "server" ? "cavevpn-exit" : "wireguard"));
    if (result.ok && result.value) show(result.value);
  };
  const save = async (): Promise<void> => {
    setTried(true);
    if (!draft || !details.label.trim()) return toFirstError(fields);
    const result = await app.actions.call("exit:save", "exits.save", { handle: draft.handle, ...toSave(details), ...(replace ? { replaceExitId: replace } : {}) });
    if (!result.ok) return toFirstError(fields);
    const saved = result.value;
    app.agent.patch("exits", (all) => [...all.filter((e) => e.exitId !== saved.exitId), saved]);
    void app.agent.load("exits");
    app.ui.set((s) => ({ exitId: saved.exitId, placeId: saved.locationId, focus: saved.locationId ? { id: saved.locationId, seq: (s.focus?.seq ?? 0) + 1 } : s.focus }));
    const name = details.label.trim();
    toast(use === "open" ? t("trying") : saved.label === name ? t("saved") : t("savedAs", { name, label: saved.label }));
    onClose();
  };
  const twin = draft?.duplicateOfExitId ? exits.find((e) => e.exitId === draft.duplicateOfExitId) : undefined;
  const blocked = (draft?.problems.length ?? 0) > 0 || (twin !== undefined && replace === null);

  let footer: ReactNode;
  if (step === 1) {
    footer = (
      <>
        <Button onClick={onClose}>{t("cancel")}</Button>
        {source === "gateway" ? (
          <Button
            variant="primary"
            onClick={() => {
              onClose();
              go(app, "devices");
            }}
          >
            {t("next")}
          </Button>
        ) : source === "hand" ? (
          <Button type="submit" form="exit-by-hand" variant="primary" icon={<ListChecks size={16} aria-hidden="true" />} pending={reading ? t("checking") : null}>
            {t("check")}
          </Button>
        ) : (
          <Button variant="primary" icon={<FileUp size={16} aria-hidden="true" />} pending={reading ? t("reading") : null} onClick={() => void pick()}>
            {t("choose")}
          </Button>
        )}
      </>
    );
  } else if (step === 2) {
    footer = (
      <>
        <Button onClick={() => setStep(1)}>{t("back")}</Button>
        {blocked && !twin ? (
          <Button variant="primary" pending={reading ? t("reading") : null} onClick={() => void pick()}>
            {t("other")}
          </Button>
        ) : (
          <Button variant="primary" disabled={blocked} onClick={() => setStep(3)}>
            {t("next")}
          </Button>
        )}
      </>
    );
  } else {
    footer = (
      <>
        <Button onClick={() => setStep(2)}>{t("back")}</Button>
        <Button variant="primary" pending={saving ? t("saving") : null} onClick={() => void save()}>
          {t("save")}
        </Button>
      </>
    );
  }
  return (
    <Modal open title={t("add")} closeLabel={t("close")} onClose={onClose} footer={footer}>
      <Steps at={step} />
      {step === 1 ? (
        <div className="stack stack--tight">
          <ChoiceCards<Source>
            label={t("source")}
            name="source"
            value={source}
            onChange={setSource}
            choices={[
              { value: "wireguard", label: t("wireguard"), detail: t("wireguardText") },
              { value: "server", label: t("server"), detail: t("serverText") },
              { value: "hand", label: t("hand"), detail: t("handText") },
              { value: "gateway", label: t("gateway"), detail: t("gatewayText") },
            ]}
          />
          {source === "server" ? <ServerSteps /> : null}
          {source === "hand" ? <ExitByHand id="exit-by-hand" typed={typed} onChange={setTyped} word={word} onDraft={show} /> : null}
          {source === "hand" ? <SaveFailure name="exit:key" /> : null}
          <SaveFailure name="exit:file" />
        </div>
      ) : null}
      {step === 2 && draft ? (
        <div className="stack stack--tight">
          <DraftFacts draft={draft} found={source === "hand" ? "foundTyped" : "found"} />
          {twin ? (
            <Alert tone="wait" title={t("duplicate", { name: twin.label })} actions={replace ? null : <Button onClick={() => (setReplace(twin.exitId), setDetails(fromExit(twin)))}>{t("update")}</Button>}>
              {t("duplicateText")}
            </Alert>
          ) : null}
        </div>
      ) : null}
      {step === 3 ? (
        <div ref={fields} className="stack stack--tight">
          <DetailFields value={details} onChange={setDetails} tried={tried} />
          {use ? <InUse use={use} /> : <p className="cv-muted">{t("noConnect")}</p>}
          <SaveFailure name="exit:save" />
        </div>
      ) : null}
    </Modal>
  );
}

/** The key is made on this computer, and only its public half is shown. */
function ServerSteps(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const [key, setKey] = useState<{ publicKey: string; fingerprint: string } | null>(null);
  const [pc, setPc] = useState<"first" | "another">("first");
  const failure = useFailure("exit:key");
  const asked = useRef(false);
  useEffect(() => {
    if (asked.current) return;
    asked.current = true;
    void app.actions.call("exit:key", "exits.deviceKey", {}).then((r) => r.ok && setKey(r.value));
  }, [app]);
  if (failure) return <SaveFailure name="exit:key" />;
  if (!key) return <Skeleton rows={2} label={t("preparing")} />;
  return (
    <div className="box">
      <div className="row row--between">
        <span aria-hidden="true">{t("whichPc")}</span>
        <Segmented label={t("whichPc")} name="server-pc" value={pc} onChange={setPc} choices={(["first", "another"] as const).map((value) => ({ value, label: t(value) }))} />
      </div>
      <ol className="guide">
        {pc === "first" ? (
          <li>
            <h3>{t("installTitle")}</h3>
            <p className="cv-muted">{t("installText")}</p>
            <Copyable text={EXIT_SERVER.install} />
          </li>
        ) : null}
        <li>
          <h3>{t("keyTitle")}</h3>
          <p className="cv-muted">{t("keyText")}</p>
          <Copyable text={(pc === "first" ? EXIT_SERVER.init : EXIT_SERVER.add)(key.publicKey)} />
          <p className="cv-muted">{t("compare")}</p>
          <Fingerprint value={key.fingerprint} label={t("print")} />
        </li>
        {pc === "first" ? (
          <li>
            <h3>{t("confirmTitle")}</h3>
            <p className="cv-muted">{t("confirmText")}</p>
            <Copyable text={EXIT_SERVER.confirm} />
          </li>
        ) : null}
        <li>
          <h3>{t("fileTitle")}</h3>
          <p className="cv-muted">{t("fileText")}</p>
        </li>
      </ol>
    </div>
  );
}

/** The rows that are said about an exit that is there already only when they change. */
const QUIET: ReadonlySet<string> = new Set(["presharedKey", "mtu", "keepalive", "expectedIp"]);

type Row = [label: string, value: string];

/** What the service found. With `changes` it is about an exit that is there already, and says what is another one. */
function DraftFacts({ draft, found, changes = false }: { draft: ExitDraft; found?: "found" | "foundTyped"; changes?: boolean }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const word = useWord();
  const box = useRef<HTMLDivElement>(null);
  // What had the keyboard may be gone with the form. Then it goes on from here.
  useEffect(() => {
    if (!document.activeElement || document.activeElement === document.body) box.current?.focus();
  }, [draft]);
  const bad = draft.problems.length > 0;
  const families: Row = [t("families"), t(draft.families.length > 1 ? "both" : (draft.families[0] ?? "ipv4"))];
  const dns: Row = [t("dns"), t(draft.providesDns ? "dnsYes" : "dnsNo")];
  const ip: Row = [t("ip"), t(draft.expectedExitIpDeclared ? "ipYes" : "ipNo")];
  const pairs = (all: Row[]): ReactElement => (
    <dl className="pairs">
      {all.map(([label, value]) => (
        <div key={label}>
          <dt>{label}</dt>
          <dd>{value}</dd>
        </div>
      ))}
    </dl>
  );
  const isKey = (field: string): boolean => field.endsWith("Key");
  let facts: ReactNode = null; // about a file that cannot be used there is nothing to say
  if (!bad && !changes) {
    const modes = draft.supportedModes.map((mode) => routeText(mode, lang)).join(", ") || t("modesNone");
    facts = pairs([...(draft.suggestedLabel ? [[t("name"), draft.suggestedLabel] satisfies Row] : []), [t("kind"), exitKind(draft, lang)], families, dns, [t("modes"), modes], [t("psk"), t(draft.hasPresharedKey ? "yes" : "no")], ip]);
  } else if (!bad && draft.changes?.every((c) => c.same)) {
    facts = <p>{t("allSame")}</p>;
  } else if (!bad) {
    facts = (
      <>
        {draft.changes ? (
          <section className="stack stack--tight">
            <h3>{t("difference")}</h3>
            {pairs(draft.changes.filter((c) => !c.same || !QUIET.has(c.field)).map((c) => [t(`of.${c.field}`), t(isKey(c.field) ? (c.same ? "sameKey" : "otherKey") : c.same ? "same" : "otherOne")]))}
          </section>
        ) : (
          <Alert tone="wait" title={t("notCompared")} />
        )}
        <section className="stack stack--tight">
          <h3>{t("afterwards")}</h3>
          {pairs([families, dns, ip])}
        </section>
      </>
    );
  }
  return (
    <div ref={box} tabIndex={-1} className="stack stack--tight">
      {bad ? (
        <Alert tone="bad" live="alert" title={t("problems")}>
          <ul>
            {draft.problems.map((p, i) => (
              <li key={i}>
                {p.field}: {word(p.code)}
                {p.line === null ? "" : ` (${t("line", { n: p.line })})`}
              </li>
            ))}
          </ul>
        </Alert>
      ) : found ? (
        <p className="cv-muted">{t(found)}</p>
      ) : null}
      {facts}
      {bad ? null : <CheckService />}
      {draft.warnings.map((code) => (
        <Alert key={code} tone="wait" title={word(code)} />
      ))}
    </div>
  );
}

interface Details {
  label: string;
  locationId: string | null;
  locationKind: Exit["locationKind"];
  costNote: string;
  addressKind: AddressKind | null;
}
const fromExit = (exit: Exit): Details => ({ label: exit.label, locationId: exit.locationId, locationKind: exit.locationKind, costNote: exit.costNote ?? "", addressKind: exit.addressKind ?? null });
const toSave = (d: Details): Pick<RequestOf<"exits.save">, "label" | "locationId" | "locationKind" | "costNote" | "addressKind"> => ({
  label: d.label.trim(),
  locationId: d.locationId,
  locationKind: d.locationId === null ? "unknown" : d.locationKind === "unknown" ? "declared" : d.locationKind,
  costNote: d.costNote.trim() || null,
  ...(d.addressKind ? { addressKind: d.addressKind } : {}),
});

function DetailFields({ value, onChange, tried }: { value: Details; onChange: (next: Details) => void; tried: boolean }): ReactElement {
  const t = useText(T);
  const refused = badLabel(useFailure("exit:save"));
  return (
    <div className="form">
      <TextField label={t("label")} value={value.label} maxLength={60} error={(tried && !value.label.trim()) || refused ? t("labelBad") : null} onChange={(e) => onChange({ ...value, label: e.target.value })} />
      <PlaceField label={t("place")} hint={t("placeText")} value={value.locationId} onChange={(locationId) => onChange({ ...value, locationId })} />
      {value.locationId !== null ? (
        <Segmented label={t("placeKind")} name="place-kind" value={value.locationKind === "physical" ? "physical" : "declared"} onChange={(locationKind) => onChange({ ...value, locationKind })} choices={(["declared", "physical"] as const).map((v) => ({ value: v, label: t(`pk.${v}`) }))} />
      ) : null}
      <TextField label={t("cost")} hint={t("costHint")} value={value.costNote} maxLength={80} onChange={(e) => onChange({ ...value, costNote: e.target.value })} />
      <AddressKindField value={value.addressKind} onChange={(addressKind) => onChange({ ...value, addressKind })} />
    </div>
  );
}

/** The exits in words. The service lists only those that the profile accepts, best first. */
function CompareDialog({ onClose }: { onClose: () => void }): ReactElement {
  const t = useText(T);
  const { profile } = usePanel();
  const direct = profile?.routingMode === "DIRECT" ? profile : null;
  const about = useAgent((s) => (s.exits.data ?? []).map((e) => [e.exitId, e.enabled, e.health, e.rttMs, e.exitIpStatus, e.families.join("+"), e.validUntil, e.exitId === s.snapshot?.activeExitId].join(" ")).join("|"));
  const { ask, drop, text, old, asking } = useAdvice("exits", `${direct?.profileId ?? ""}|${direct?.revision ?? ""}|${about}`, direct?.profileId ?? null);
  const first = useRef(true);
  useEffect(() => {
    if (first.current) void ask();
    first.current = false;
  }, [ask]);
  useEffect(() => drop, [drop]);
  return (
    <Modal
      open
      title={t("compareTitle")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          {old ? (
            <Button variant="primary" onClick={() => void ask()}>
              {t("compareAgain")}
            </Button>
          ) : null}
          <Button onClick={onClose}>{t("close")}</Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <p className="cv-muted">{direct ? t("compareFor", { name: direct.displayName }) : t("compareAll")}</p>
        <div role="status" data-testid="advice" className="stack stack--tight">
          {text ? <AdviceText key={text.adviceId} advice={text} /> : old ? <p>{t("compareOld")}</p> : asking ? <Skeleton rows={3} label={t("comparing")} /> : null}
        </div>
        <FailureOf name="advice:exits" />
      </div>
    </Modal>
  );
}

/** The exit went away while its dialog was open. */
function Gone({ name, onClose }: { name: string; onClose: () => void }): ReactElement {
  const t = useText(T);
  return (
    <Modal open title={t("gone")} closeLabel={t("close")} onClose={onClose} footer={<Button onClick={onClose}>{t("close")}</Button>}>
      <div className="stack stack--tight">
        <FailureOf name={name} />
        <p>{t("goneText")}</p>
      </div>
    </Modal>
  );
}

function EditDialog({ exitId, onClose }: { exitId: string; onClose: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const toast = useToast();
  const exit = useAgent((s) => s.exits.data?.find((e) => e.exitId === exitId) ?? null);
  const others = useAgent((s) => s.exits.data) ?? [];
  const use = useUse(exitId);
  const word = useWord();
  const [details, setDetails] = useState<Details | null>(exit ? fromExit(exit) : null);
  const [way, setWay] = useState<"file" | "hand">("file");
  const [typed, setTyped] = useState<Typed>(NOTHING_TYPED);
  const [draft, setDraft] = useState<ExitDraft | null>(null);
  const [tried, setTried] = useState(false);
  const saving = usePending("exit:save");
  const reading = usePending("exit:file");
  const fields = useRef<HTMLDivElement>(null);
  useEffect(() => () => app.actions.forget("exit:file", "exit:save", "exit:key"), [app]);
  if (!exit || !details) return <Gone onClose={onClose} name="exit:save" />;
  const bad = (draft?.problems.length ?? 0) > 0;
  // Without a difference there is no reason to interrupt a connection.
  const replaces = draft && !bad && !draft.changes?.every((c) => c.same) ? draft.handle : null;
  const twin = draft?.duplicateOfExitId && draft.duplicateOfExitId !== exitId ? others.find((e) => e.exitId === draft.duplicateOfExitId) : undefined;
  const save = async (): Promise<void> => {
    setTried(true);
    if (!details.label.trim()) return toFirstError(fields);
    const result = await app.actions.call("exit:save", "exits.save", { ...toSave(details), replaceExitId: exitId, ...(replaces ? { handle: replaces } : {}) });
    if (!result.ok) return toFirstError(fields);
    app.agent.patch("exits", (all) => all.map((e) => (e.exitId === exitId ? result.value : e)));
    const name = details.label.trim();
    toast(replaces && use === "open" ? t("trying") : result.value.label === name ? t("saved") : t("savedAs", { name, label: result.value.label }));
    onClose();
  };
  return (
    <Modal
      open
      title={t("edit")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button variant="primary" disabled={bad} pending={saving ? t("saving") : null} onClick={() => void save()}>
            {t("save")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <div ref={fields}>
          <DetailFields value={details} onChange={setDetails} tried={tried} />
        </div>
        <section className="stack stack--tight">
          <h3>{t("replace")}</h3>
          <p className="cv-muted">{t("replaceText")}</p>
          <div>
            <Segmented
              label={t("replace")}
              name="exit-way"
              value={way}
              onChange={(next) => {
                setWay(next);
                setDraft(null);
                app.actions.forget("exit:file");
              }}
              choices={[
                { value: "file", label: t(exit.kind === "own-server" ? "serverFile" : "wireguard") },
                { value: "hand", label: t("byHand") },
              ]}
            />
          </div>
          {draft ? <DraftFacts draft={draft} changes /> : null}
          {twin ? <Alert tone="wait" title={t("twin", { name: twin.label })} /> : null}
          {way === "hand" && !draft ? <ExitByHand id="exit-by-hand" typed={typed} onChange={setTyped} replaces={exitId} word={word} onDraft={setDraft} /> : null}
          <div className="row">
            {way === "file" ? (
              <Button
                icon={<FileUp size={16} aria-hidden="true" />}
                pending={reading ? t("reading") : null}
                onClick={() => void app.actions.run("exit:file", () => app.agent.bridge.importExitFile(exit.kind === "own-server" ? "cavevpn-exit" : "wireguard", exitId)).then((r) => r.ok && r.value && setDraft(r.value))}
              >
                {t(draft ? "other" : "choose")}
              </Button>
            ) : draft ? (
              <Button onClick={() => setDraft(null)}>{t("retype")}</Button>
            ) : (
              <Button type="submit" form="exit-by-hand" icon={<ListChecks size={16} aria-hidden="true" />} pending={reading ? t("checking") : null}>
                {t("check")}
              </Button>
            )}
          </div>
          <SaveFailure name="exit:key" />
          <SaveFailure name="exit:file" />
          {use === "waiting" || (use && replaces) ? <InUse use={use} /> : null}
        </section>
        <SaveFailure name="exit:save" />
      </div>
    </Modal>
  );
}

function RemoveDialog({ exitId, onClose }: { exitId: string; onClose: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const toast = useToast();
  const exists = useAgent((s) => s.exits.data === null || s.exits.data.some((e) => e.exitId === exitId));
  const [name] = useState(() => app.agent.store.get().exits.data?.find((e) => e.exitId === exitId)?.label ?? "");
  const profiles = useAgent((s) => s.profiles.data) ?? [];
  const active = useAgent((s) => isConfirmed(s) && s.snapshot.activeExitId === exitId);
  const [affected, setAffected] = useState<string[] | null>(null);
  const pending = usePending("exit:remove");
  const failure = useFailure("exit:dry");
  useEffect(() => {
    void app.actions.call("exit:dry", "exits.remove", { exitId, dryRun: true }).then((r) => r.ok && setAffected(r.value.affectedProfileIds));
    return () => app.actions.forget("exit:dry", "exit:remove");
  }, [app, exitId]);
  const remove = async (): Promise<void> => {
    const result = await app.actions.call("exit:remove", "exits.remove", { exitId });
    if (!result.ok || !result.value.removed) return;
    app.agent.patch("exits", (all) => all.filter((e) => e.exitId !== exitId));
    // The choice goes away. No neighbour takes its place.
    app.ui.set((s) => (s.exitId === exitId ? { exitId: null, placeId: geoIndex.countryOf(s.placeId)?.id ?? null } : {}));
    void app.agent.load("profiles", "exits");
    toast(t("removed"));
    onClose();
  };
  if (!exists) return <Gone onClose={onClose} name="exit:remove" />;
  return (
    <Modal
      open
      title={t("remove")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button variant="danger" disabled={affected === null || active} pending={pending ? t("removing") : null} onClick={() => void remove()}>
            {t("remove")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <p>{t("removeText", { name })}</p>
        {active ? <Alert tone="wait" title={t("active")} /> : null}
        {failure ? <FailureOf name="exit:dry" /> : affected === null ? <Skeleton rows={1} label={t("reading")} /> : affected.length === 0 ? <p className="cv-muted">{t("notAffected")}</p> : (
          <Alert tone="wait" title={t("affected")}>
            <ul>
              {affected.map((id) => (
                <li key={id}>{profiles.find((p) => p.profileId === id)?.displayName ?? id}</li>
              ))}
            </ul>
            <p>{t("affectedText")}</p>
          </Alert>
        )}
        <FailureOf name="exit:remove" />
      </div>
    </Modal>
  );
}
