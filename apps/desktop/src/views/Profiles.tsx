import { useEffect, useMemo, useState, type ReactElement } from "react";
import { Copy, Lock, Plus, Trash2 } from "lucide-react";
import type { Exit, Profile } from "@cavevpn/contracts";
import { Alert, Badge, Button, Checkbox, ChoiceCards, EmptyState, Modal, Segmented, SelectField, Skeleton, Switch, TextField, lackText, useToast } from "@cavevpn/ui";
import { chosenProfile, go, reload, useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { isRecord, keep, kept } from "../lib/keep";
import { texts } from "../lib/text";
import { routeText } from "../state/facts";
import { isConfirmed } from "../state/agent";
import { usesTunnel } from "../state/connection";
import { strictLacks } from "../state/abilities";
import { FIRST_PROFILES, newProfile, randomProfileId } from "../state/firstProfiles";
import { dnsOf, profileIssues, sameProfile, showsExitIp, withPreset, withRoute, type Issue } from "../state/profileRules";
import { gapOf, takesExit, viaGateway } from "../state/route";
import { FailureOf, Group, Loaded, Problem, ReviewDialog, useLimit, usePolicyChange } from "./parts";

const T = texts({
  list: ["Λίστα προφίλ", "Profile list"],
  none: ["Δεν υπάρχει προφίλ", "There is no profile"],
  noneText: ["Χωρίς προφίλ δεν γίνεται σύνδεση. Φτιάξε ένα.", "Nothing connects without a profile. Make one."],
  noneStored: ["Η υπηρεσία δεν μπορεί να χρησιμοποιήσει την αποθήκευσή της, οπότε ίσως υπάρχουν προφίλ που δεν φαίνονται.", "The service cannot use its storage, so there may be profiles that do not show."],
  active: ["Ενεργό τώρα", "Active now"],
  managed: ["Το όρισε ο διαχειριστής αυτού του υπολογιστή", "Set by the administrator of this computer"],
  managedText: ["Μπορείς να το χρησιμοποιήσεις και να το αντιγράψεις. Δεν αλλάζει και δεν διαγράφεται από εδώ. Όσο υπάρχει, κανένα άλλο προφίλ δεν μπορεί να προστατεύει λιγότερο.", "You can use it and copy it. It cannot be changed or deleted here. While it exists, no other profile may protect less."],
  managedShort: ["Του διαχειριστή", "Of the administrator"],
  lockedField: ["Κλειδωμένο από τον διαχειριστή", "Locked by the administrator"],
  floor: ["Ο διαχειριστής έχει ορίσει το ελάχιστο με το προφίλ «{name}». Προφίλ που προστατεύει λιγότερο δεν αποθηκεύεται και δεν συνδέεται.", "The administrator has set the minimum with the profile “{name}”. A profile that protects less is neither saved nor connected."],
  wanted: ["Ο διαχειριστής ζητά: {value}", "The administrator asks for: {value}"],
  wantedMore: ["Ο διαχειριστής ζητά περισσότερη προστασία εδώ", "The administrator asks for more protection here"],
  basics: ["Βασικά", "Basics"],
  name: ["Όνομα", "Name"],
  preset: ["Τύπος", "Type"],
  "preset.none": ["Κανονικό", "Standard"],
  "preset.movie": ["Ταινία", "Movie"],
  "preset.combined": ["Συνδυασμένη προστασία", "Combined protection"],
  movieText: ["Κρατά την έξοδο που χρησιμοποιείς. Αν έχεις ορίσει υπηρεσία ελέγχου της δημόσιας IP, τη ρωτά κάθε 30 λεπτά αντί για κάθε 5. Οι κανόνες ασφάλειας μένουν όπως είναι. Αν μια υπηρεσία αρνείται συνδέσεις VPN, τίποτα δεν αλλάζει μόνο του: διάλεξε άλλη έξοδό σου ή αποσυνδέσου.", "Keeps the exit that is in use. If you have set a service that checks your public IP, it is asked every 30 minutes instead of every 5. The safety rules stay as they are. If a service refuses VPN connections, nothing changes by itself: choose another exit of yours, or disconnect."],
  combinedText: ["Φίλτρα και εξωτερική έξοδος μαζί. Ο αποκλεισμός διαρροών και ο έλεγχος IP μένουν πάντα ενεργοί και δεν επιτρέπονται εξαιρέσεις τοπικού δικτύου.", "Filters and an external exit together. The leak block and the IP check always stay on, and no exceptions for the local network are allowed."],
  route: ["Διαδρομή", "Route"],
  routeText: ["Από πού βγαίνει η κίνηση στο Internet.", "Where traffic leaves for the Internet."],
  LOCAL_FILTER: ["Η κίνηση βγαίνει κανονικά από το δίκτυό σου. Φιλτράρονται μόνο τα ερωτήματα DNS.", "Traffic leaves your network as usual. Only DNS queries are filtered."],
  DIRECT: ["Όλη η κίνηση πηγαίνει κρυπτογραφημένη στην έξοδό σου. Οι ιστοσελίδες βλέπουν τη δική της IP.", "All traffic goes encrypted to your exit. Websites see its IP."],
  HOME_GATEWAY: ["Η κίνηση πηγαίνει στην πύλη του σπιτιού σου, μόνο όσο είσαι στο δίκτυο του σπιτιού. Οι ιστοσελίδες βλέπουν την IP του σπιτιού.", "Traffic goes to the gateway in your home, only while you are on the home network. Websites see the home IP."],
  GATEWAY_EXIT: ["Πρώτα στην πύλη του σπιτιού, μόνο όσο είσαι στο δίκτυό του, και μετά στην έξοδο που ορίζει εκείνη.", "First to the home gateway, only while you are on the home network, then to the exit that the gateway sets."],
  gatewayDecides: ["Από πού βγαίνει κάθε συσκευή το ορίζει ο διαχειριστής της πύλης. Αν ορίζει άλλον δρόμο από αυτόν, η σύνδεση δεν ανοίγει και το μαθαίνεις.", "The administrator of the gateway sets where each device leaves. If that is another path than this one, the connection does not open and you are told."],
  throughGateway: ["Μέσα από την πύλη «{name}».", "Through the gateway “{name}”."],
  earlierGateway: ["Προηγούμενη πύλη", "Earlier gateway"],
  devices: ["Άνοιγμα συσκευών", "Open Devices"],
  useGateway: ["Χρήση της πύλης «{name}»", "Use the gateway “{name}”"],
  exits: ["Έξοδοι", "Exits"],
  preferred: ["Προτιμώμενη έξοδος", "Preferred exit"],
  preferredHint: ["Αυτή χρησιμοποιείται με ένα πάτημα στη Σύνδεση.", "One press of Connect uses this one."],
  noPreferred: ["Καμία, διαλέγω κάθε φορά", "None, I choose each time"],
  allowed: ["Επιτρεπόμενες έξοδοι", "Allowed exits"],
  allowedAll: ["Καμία επιλογή σημαίνει ότι επιτρέπονται όλες.", "No selection means that all are allowed."],
  noExits: ["Δεν έχεις προσθέσει έξοδο ακόμη.", "You have not added an exit yet."],
  safety: ["DNS και ασφάλεια", "DNS and safety"],
  dns: ["Ποιος απαντά στα ερωτήματα DNS", "Who answers DNS queries"],
  "dns.local-filter": ["Τα τοπικά φίλτρα", "The local filters"],
  "dns.tunnel": ["Η έξοδος, μέσα στη σήραγγα", "The exit, inside the tunnel"],
  "dns.gateway": ["Η πύλη του σπιτιού", "The home gateway"],
  failure: ["Αν χαθεί η προστασία", "If protection is lost"],
  "failure.strict": ["Αποκλεισμός", "Block"],
  "failure.manual": ["Απόφαση δική μου", "I decide"],
  strictText: ["Αυστηρή προστασία: το Internet κόβεται μέχρι να επιστρέψει η προστασία.", "Strict protection: the Internet is cut until protection is back."],
  noCombined: ["Η Συνδυασμένη προστασία είναι πάντα αυστηρή και αυτός ο υπολογιστής δεν μπορεί να την κρατήσει.", "Combined protection is always strict, and this computer cannot keep that."],
  notSaid: ["Η υπηρεσία δεν έχει πει ακόμη αν αυτός ο υπολογιστής μπορεί αυστηρή προστασία.", "The service has not said yet whether this computer can do strict protection."],
  manualText: ["Αν πέσει η σήραγγα, το Internet κόβεται μέχρι να επιστρέψει ή μέχρι να αποσυνδεθείς. Χωρίς VPN βγαίνει η κίνηση στη διάρκεια μιας παύσης, μετά από επανεκκίνηση του υπολογιστή και όταν αποτύχει η πρώτη σύνδεση.", "If the tunnel drops, the Internet is cut until it is back or you disconnect. Traffic leaves without the VPN during a pause, after a restart of the computer and when the first connection fails."],
  vm: ["Στα Windows ο αποκλεισμός δεν κρατά τις εικονικές μηχανές", "On Windows the block does not hold virtual machines"],
  vmText: ["Ό,τι τρέχει στο Hyper-V, και ίσως στο WSL 2 ή στο Windows Sandbox, μπορεί να βγει στο Internet και όταν το Internet έχει κοπεί για τα υπόλοιπα προγράμματα. Κλείσε τα πριν βασιστείς στον αποκλεισμό.", "What runs in Hyper-V, and perhaps in WSL 2 or Windows Sandbox, can reach the Internet even while it is cut for every other program. Close them before you rely on the block."],
  filtersText: ["Αυτό το προφίλ δεν ανοίγει σήραγγα. Η κίνηση βγαίνει χωρίς VPN και επιτρέπεται παύση.", "This profile opens no tunnel. Traffic leaves without the VPN, and a pause is allowed."],
  lan: ["Πρόσβαση στο τοπικό δίκτυο", "Access to the local network"],
  lanHint: ["Για εκτυπωτές και συσκευές στο ίδιο δίκτυο. Ανοίγει και την αντίστροφη κατεύθυνση μόνο με κανόνα στο Firewall.", "For printers and devices on the same network. The other direction needs a rule in Firewall."],
  ip: ["Αποκλεισμός χωρίς επιβεβαιωμένη IP", "Block without a confirmed IP"],
  ipHint: ["Η σύνδεση δεν ανοίγει αν η δημόσια IP δεν είναι αυτή που επιβεβαίωσες.", "The connection does not open unless the public IP is the one you confirmed."],
  locked: ["Κλειδωμένο από τη Συνδυασμένη προστασία.", "Locked by Combined protection."],
  auto: ["Αυτόματη σύνδεση", "Automatic connection"],
  autoText: ["Όλα είναι κλειστά μέχρι να τα ανοίξεις.", "Everything is off until you turn it on."],
  onLogin: ["Όταν συνδέομαι στον υπολογιστή", "When I log in to the computer"],
  onWifi: ["Σε Wi-Fi που δεν εμπιστεύομαι", "On Wi-Fi I do not trust"],
  onWifiHint: ["Ισχύει για κάθε δίκτυο που δεν έχεις σημειώσει παρακάτω.", "It applies to every network you have not marked below."],
  power: ["Μόνο όταν ο υπολογιστής είναι στο ρεύμα", "Only while the computer is on mains power"],
  networks: ["Δίκτυα που εμπιστεύομαι", "Networks I trust"],
  thisNetwork: ["Αυτό το δίκτυο", "This network"],
  otherNetwork: ["Δίκτυο χωρίς διαθέσιμο όνομα", "Network without an available name"],
  now: ["τώρα", "now"],
  noNetworks: ["Η υπηρεσία δεν βλέπει κάποιο δίκτυο.", "The service does not see a network."],
  summary: ["Περίληψη", "Summary"],
  check: ["Έλεγχος", "Check"],
  checking: ["Έλεγχος…", "Checking…"],
  reset: ["Απόρριψη αλλαγών", "Discard changes"],
  draft: ["Έχεις αλλαγές που δεν έχουν εφαρμοστεί.", "You have changes that are not applied."],
  add: ["Νέο προφίλ", "New profile"],
  addText: ["Ξεκινά με VPN μέσα από μια έξοδό σου, χωρίς αυτόματη σύνδεση και με κλειστό το τοπικό δίκτυο. Μετά αλλάζεις ό,τι θέλεις.", "It begins with the VPN through one of your exits, without automatic connection and with the local network closed. Then you change what you want."],
  added: ["Το προφίλ είναι έτοιμο.", "The profile is ready."],
  clone: ["Αντίγραφο", "Copy"],
  cloneTitle: ["Αντίγραφο προφίλ", "Copy the profile"],
  cloneText: ["Αντιγράφονται οι ρυθμίσεις. Κλειδιά και μυστικά δεν αντιγράφονται.", "The settings are copied. Keys and secrets are not."],
  cloneName: ["{name}, αντίγραφο", "{name}, copy"],
  create: ["Δημιουργία", "Create"],
  creating: ["Δημιουργία…", "Creating…"],
  created: ["Το αντίγραφο είναι έτοιμο.", "The copy is ready."],
  remove: ["Διαγραφή προφίλ", "Delete profile"],
  removeText: ["Το προφίλ «{name}» θα διαγραφεί. Οι έξοδοι και τα φίλτρα μένουν. Οι κανόνες αυτόματης σύνδεσής του σταματούν.", "The profile “{name}” will be deleted. Exits and filters stay. Its automatic connection rules stop."],
  removeActive: ["Είναι ενεργό. Αποσυνδέσου πρώτα.", "It is active. Disconnect first."],
  removing: ["Διαγραφή…", "Deleting…"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
  "issue.name": ["Γράψε ένα όνομα.", "Write a name."],
  "issue.gateway": ["Χρειάζεται ενεργή πύλη. Πρόσθεσέ την από τις Συσκευές.", "It needs an active gateway. Add one in Devices."],
  "issue.gateway-pending": ["Η πύλη δεν έχει εγκρίνει ακόμη αυτόν τον υπολογιστή. Ολοκλήρωσέ το στις Συσκευές.", "The gateway has not approved this computer yet. Finish that in Devices."],
  "issue.gateway-ended": ["Η πύλη δεν δέχεται πια αυτόν τον υπολογιστή. Χρειάζεται νέα πρόσκληση, στις Συσκευές.", "The gateway no longer accepts this computer. It needs a new invitation, in Devices."],
  "issue.gateway-other": ["Το προφίλ περνά από άλλη πύλη, όχι από αυτή που έχεις τώρα.", "The profile goes through another gateway, not the one you have now."],
  "issue.movie": ["Ο τύπος Ταινία χρειάζεται VPN. Διάλεξε Κανονικό ή άλλη διαδρομή.", "The type Movie needs a VPN. Choose Standard or another route."],
  "issue.combined": ["Η Συνδυασμένη προστασία χρειάζεται εξωτερική έξοδο.", "Combined protection needs an external exit."],
  "issue.strict": ["Αυτό το προφίλ ζητά αυστηρή προστασία. Διάλεξε εσύ τι θα γίνεται, δεν αλλάζει από μόνο του.", "This profile asks for strict protection. Choose what should happen yourself, it does not change on its own."],
  "issue.strict-tunnel": ["Η αυστηρή προστασία χρειάζεται VPN.", "Strict protection needs a VPN."],
  "issue.dns-gateway": ["Η πύλη απαντά μόνο όταν η διαδρομή περνά από αυτήν.", "The gateway answers only when the route goes through it."],
  "issue.dns-route": ["Σε αυτή τη διαδρομή απαντά μόνο η πύλη.", "On this route only the gateway answers."],
  "issue.dns-combined": ["Η Συνδυασμένη προστασία χρειάζεται τα τοπικά φίλτρα.", "Combined protection needs the local filters."],
  "issue.dns-tunnel": ["Η προτιμώμενη έξοδος δεν δίνει DNS.", "The preferred exit offers no DNS."],
  "issue.dns-tunnel-local": ["Τα τοπικά φίλτρα δεν έχουν σήραγγα.", "Local filters have no tunnel."],
  "issue.exit": ["Αυτή η έξοδος δεν υπάρχει πια. Διάλεξε άλλη.", "This exit no longer exists. Choose another."],
  "issue.exit-allowed": ["Δεν είναι στις επιτρεπόμενες.", "It is not one of the allowed exits."],
});

const DRAFT = "draft.profile";
const isDraft = (v: unknown): v is Profile => isRecord(v) && typeof v["profileId"] === "string" && typeof v["displayName"] === "string" && Array.isArray(v["allowedExitIds"]) && isRecord(v["autoConnect"]);

export default function Profiles(): ReactElement {
  return <Loaded name="profiles">{(profiles) => <Editor profiles={profiles} />}</Loaded>;
}

function Editor({ profiles }: { profiles: Profile[] }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const activeId = useAgent((s) => (isConfirmed(s) ? s.snapshot.activeProfileId : null));
  const [id, setId] = useState<string | null>(() => kept(DRAFT, isDraft)?.profileId ?? app.ui.get().profileId ?? activeId ?? chosenProfile(app)?.profileId ?? null);
  const profile = profiles.find((p) => p.profileId === id) ?? profiles[0];
  const ready = useReady();
  const [making, setMaking] = useState<"new" | "copy" | null>(null);
  const beginning = usePending(FIRST_PROFILES);
  const failed = useFailure(FIRST_PROFILES);
  const stored = useAgent((s) => s.service.data?.service.storage ?? "ok") !== "read-only";
  const dialog = making ? <NewDialog source={making === "copy" ? (profile ?? null) : null} onClose={() => setMaking(null)} onCreated={setId} /> : null;
  if (!profile) {
    if (beginning) return <Skeleton label={t("creating")} />;
    return (
      <>
        {failed ? <Problem error={failed} onRetry={() => app.actions.forget(FIRST_PROFILES)} /> : null}
        <EmptyState
          title={t("none")}
          actions={
            <Button variant="primary" disabled={!ready || !stored} icon={<Plus size={16} aria-hidden="true" />} onClick={() => setMaking("new")}>
              {t("add")}
            </Button>
          }
        >
          {t(stored ? "noneText" : "noneStored")}
        </EmptyState>
        {dialog}
      </>
    );
  }
  return (
    <div className="split">
      <nav className="stack stack--tight" aria-label={t("list")}>
        <ul className="picker">
          {profiles.map((p) => (
            <li key={p.profileId}>
              <button type="button" className="picker__item" aria-current={p.profileId === profile.profileId} onClick={() => setId(p.profileId)}>
                <strong>{p.displayName}</strong>
                <span>{p.profileId === activeId ? t("active") : routeText(p.routingMode, lang)}</span>
                {p.managed ? (
                  <span className="row row--tight">
                    <Lock size={12} aria-hidden="true" /> {t("managedShort")}
                  </span>
                ) : null}
              </button>
            </li>
          ))}
        </ul>
        <Button icon={<Plus size={16} aria-hidden="true" />} disabled={!ready} onClick={() => setMaking("new")}>
          {t("add")}
        </Button>
        <Button icon={<Copy size={16} aria-hidden="true" />} disabled={!ready} onClick={() => setMaking("copy")}>
          {t("clone")}
        </Button>
      </nav>
      <ProfileForm key={profile.profileId} saved={profile} active={profile.profileId === activeId} onRemoved={() => setId(null)} />
      {dialog}
    </div>
  );
}

function ProfileForm({ saved, active, onRemoved }: { saved: Profile; active: boolean; onRemoved: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const exits = useAgent((s) => s.exits.data) ?? [];
  const gateway = useAgent((s) => s.gateway);
  const binding = gateway.data?.binding ?? null;
  // A draft has no secrets, so it may outlive the window.
  const [own, setDraft] = useState<Profile>(() => {
    const old = kept(DRAFT, isDraft);
    return old && old.profileId === saved.profileId && old.revision === saved.revision ? old : saved;
  });
  // The administrator may have taken over a profile with a draft. What is in force is shown then.
  const readOnly = saved.managed === true;
  // The gateway may be joined, or read, only after its route was chosen.
  const draft = readOnly ? saved : viaGateway(own) && !own.gatewayId && binding ? { ...own, gatewayId: binding.gatewayId } : own;
  const dirty = !sameProfile(draft, saved);
  const [removing, setRemoving] = useState(false);
  useEffect(() => reload(app, "gateway", "networks", "capabilities"), [app]);
  useEffect(() => {
    if (dirty) keep(DRAFT, draft);
    else if (kept(DRAFT, isDraft)?.profileId === saved.profileId) keep(DRAFT, null);
  }, [draft, dirty, saved.profileId]);
  // The agent has a newer version. What the person typed stays on top of it.
  useEffect(() => setDraft((d) => (d.revision === saved.revision ? d : { ...d, revision: saved.revision })), [saved.revision]);

  const save = async (): Promise<boolean> => {
    const result = await app.actions.call("profile:save", "profiles.save", { profile: draft });
    if (result.ok) app.agent.patch("profiles", (all) => all.map((p) => (p.profileId === result.value.profileId ? result.value : p)));
    return result.ok;
  };
  // The profile in use changes through the same transaction as a connection.
  const change = usePolicyChange("profile", active ? undefined : save);
  const saveFailure = useFailure("profile:save");
  const limit = useLimit(change.failure ?? saveFailure);
  const set = (patch: Partial<Profile>): void => {
    setDraft((d) => ({ ...d, ...patch }));
    // What the administrator refused was the draft before this change.
    if (limit) {
      change.drop();
      app.actions.forget("profile:save");
    }
  };
  // Strict protection is offered only after the service has said that it exists here.
  const lacks = useAgent((s) => strictLacks(s.capabilities.data));
  const canStrict = lacks?.length === 0;
  const windows = useAgent((s) => s.capabilities.data?.platform === "windows-x64");
  const gap = gapOf(draft, gateway);
  const issues = profileIssues(draft, exits, gap, lacks);
  const otherGateway = viaGateway(draft) && draft.gatewayId !== (saved.gatewayId ?? null) ? [{ path: "gatewayId", before: saved.gatewayId ? t("earlierGateway") : null, after: binding?.label ?? null, risk: "none" as const }] : [];
  const wanted = limit ? (limit.value === null ? t("wantedMore") : t("wanted", { value: limit.value })) : null;
  const issue = (name: keyof typeof issues): string | null => (issues[name] ? t(`issue.${issues[name] as Issue}`) : limit?.field === name ? wanted : null);
  /** For the fields that have no place of their own for a problem. */
  const refused = (name: string): ReactElement | null => (limit?.field === name ? <Alert tone="bad" title={wanted} /> : null);
  const floor = useAgent((s) => s.profiles.data?.find((p) => p.managed)?.displayName ?? null);
  const locked = draft.preset === "combined";
  const tunnel = usesTunnel(draft);
  const ifLost = t(draft.failureMode === "strict" ? "strictText" : tunnel ? "manualText" : "filtersText");
  const lock = readOnly ? <Lock size={18} role="img" aria-label={t("lockedField")} /> : null;
  const auto = draft.autoConnect;
  const setAuto = (patch: Partial<Profile["autoConnect"]>): void => set({ autoConnect: { ...auto, ...patch } });

  return (
    <form
      className="stack"
      onSubmit={(event) => {
        event.preventDefault();
        const form = event.currentTarget;
        if (Object.keys(issues).length) {
          form.querySelector<HTMLElement>("[aria-invalid=true], [data-issue] input:not(:disabled)")?.focus();
          return;
        }
        void change.check({ kind: "profile", profile: draft });
      }}
    >
      {readOnly ? (
        <Alert tone="neutral" icon={<Lock size={18} aria-hidden="true" />} title={t("managed")}>
          {t("managedText")}
        </Alert>
      ) : floor === null ? null : (
        <p className="row row--tight cv-muted">
          <Lock size={16} aria-hidden="true" /> {t("floor", { name: floor })}
        </p>
      )}
      <fieldset disabled={readOnly} className="stack">
        <Group title={t("basics")} actions={lock}>
          <div className="box">
            <TextField label={t("name")} value={draft.displayName} maxLength={60} error={issue("displayName")} onChange={(e) => set({ displayName: e.target.value })} />
            <div className="stack stack--tight">
              <Segmented label={t("preset")} name="preset" value={draft.preset} onChange={(preset) => set(withPreset(draft, preset))} choices={(["none", "movie", "combined"] as const).map((value) => ({ value, label: t(`preset.${value}`), disabled: value === "combined" && !canStrict }))} />
              {canStrict ? null : <p className="cv-muted">{t(lacks ? "noCombined" : "notSaid")}</p>}
              {draft.preset === "none" ? null : <p className="cv-muted">{t(draft.preset === "movie" ? "movieText" : "combinedText")}</p>}
              {refused("preset")}
            </div>
          </div>
        </Group>
        <Group title={t("route")} actions={lock} text={t("routeText")}>
          <ChoiceCards
            label={t("route")}
            name="route"
            value={draft.routingMode}
            onChange={(routingMode) => set(withRoute(draft, routingMode, binding, saved))}
            choices={(["LOCAL_FILTER", "DIRECT", "HOME_GATEWAY", "GATEWAY_EXIT"] as const).map((value) => ({ value, label: routeText(value, lang), detail: t(value) }))}
          />
          {issue("routingMode") ? (
            <Alert
              tone="bad"
              title={issue("routingMode")}
              actions={
                gap === "other" && binding ? <Button onClick={() => set({ gatewayId: binding.gatewayId })}>{t("useGateway", { name: binding.label })}</Button>
                : gap && gap !== "unread" ? <Button onClick={() => go(app, "devices")}>{t("devices")}</Button>
                : undefined
              }
            />
          ) : null}
          {viaGateway(draft) ? (
            <p className="cv-muted">
              {gap === null && binding ? t("throughGateway", { name: binding.label }) : null} {t("gatewayDecides")}
            </p>
          ) : null}
        </Group>
        {takesExit(draft) ? (
          <Group title={t("exits")} actions={lock}>
            <div className="box">
              {exits.length === 0 ? (
                <p className="cv-muted">{t("noExits")}</p>
              ) : (
                <>
                  <SelectField label={t("preferred")} hint={t("preferredHint")} error={issue("preferredExitId")} value={draft.preferredExitId ?? ""} onChange={(e) => set({ preferredExitId: e.target.value || null })}>
                    <option value="">{t("noPreferred")}</option>
                    {draft.preferredExitId && !exits.some((e) => e.exitId === draft.preferredExitId) ? <option value={draft.preferredExitId}>…</option> : null}
                    {exits.map((exit) => (
                      <option key={exit.exitId} value={exit.exitId}>
                        {exit.label}
                      </option>
                    ))}
                  </SelectField>
                  <AllowedExits exits={exits} value={draft.allowedExitIds} onChange={(allowedExitIds) => set({ allowedExitIds })} />
                  {refused("allowedExitIds")}
                </>
              )}
            </div>
          </Group>
        ) : null}
        <Group title={t("safety")} actions={lock}>
          <div className="box">
            <SelectField label={t("dns")} value={draft.dnsPolicy} error={issue("dnsPolicy")} onChange={(e) => set({ dnsPolicy: e.target.value as Profile["dnsPolicy"] })}>
              {(["local-filter", "tunnel", "gateway"] as const).map((value) => (
                <option key={value} value={value} disabled={value !== draft.dnsPolicy && !dnsOf(draft).includes(value)}>
                  {t(`dns.${value}`)}
                </option>
              ))}
            </SelectField>
            <div className="stack stack--tight" data-issue={issues.failureMode}>
              <p className="cv-field__label">{t("failure")}</p>
              <Segmented label={t("failure")} name="failure" value={draft.failureMode} onChange={(failureMode) => set({ failureMode })} choices={(["strict", "manual"] as const).map((value) => ({ value, label: t(`failure.${value}`), disabled: value === "strict" ? !canStrict || !tunnel : locked }))} />
              <p className="cv-muted">
                {ifLost} {locked ? t("locked") : ""}
              </p>
              {windows && tunnel ? (
                <Alert tone="wait" title={t("vm")}>
                  {t("vmText")}
                </Alert>
              ) : null}
              {issue("failureMode") ? (
                <Alert tone="bad" title={issue("failureMode")}>
                  {issues.failureMode === "strict" && lacks ? lackText(lacks, lang) : null}
                </Alert>
              ) : canStrict || !tunnel ? null : (
                <p className="cv-muted">{lacks ? lackText(lacks, lang) : t("notSaid")}</p>
              )}
            </div>
            <Switch label={t("lan")} hint={locked ? t("locked") : t("lanHint")} disabled={locked} checked={draft.lanAccess} onChange={(lanAccess) => set({ lanAccess })} />
            {refused("lanAccess")}
            {showsExitIp(draft) ? <Switch label={t("ip")} hint={locked ? t("locked") : t("ipHint")} disabled={locked} checked={draft.blockWithoutExitIp === true} onChange={(blockWithoutExitIp) => set({ blockWithoutExitIp })} /> : null}
            {refused("blockWithoutExitIp")}
          </div>
        </Group>
        <Group title={t("auto")} actions={lock} text={t("autoText")}>
          <div className="box">
            <Switch label={t("onLogin")} checked={auto.onLogin} onChange={(onLogin) => setAuto({ onLogin })} />
            <Switch label={t("onWifi")} hint={t("onWifiHint")} checked={auto.onUntrustedWifi} onChange={(onUntrustedWifi) => setAuto({ onUntrustedWifi })} />
            <Switch label={t("power")} checked={auto.onlyOnAcPower} onChange={(onlyOnAcPower) => setAuto({ onlyOnAcPower })} />
            {auto.onUntrustedWifi ? <Networks value={auto.trustedNetworkIds} onChange={(trustedNetworkIds) => setAuto({ trustedNetworkIds })} /> : null}
          </div>
        </Group>
      </fieldset>
      <Group title={t("summary")}>
        <p>
          {draft.displayName}: {routeText(draft.routingMode, lang)}. {ifLost}
        </p>
        {change.failure && !change.preview ? <Problem error={change.failure} /> : null}
        {saveFailure ? <Problem error={saveFailure} /> : null}
        {dirty ? <p className="cv-muted">{t("draft")}</p> : null}
        {readOnly ? null : (
          <div className="row">
            <Button type="submit" variant="primary" disabled={!ready || !dirty} pending={change.checking ? t("checking") : null}>
              {t("check")}
            </Button>
            {dirty ? <Button onClick={() => setDraft(saved)}>{t("reset")}</Button> : null}
            <Button variant="danger" icon={<Trash2 size={16} aria-hidden="true" />} disabled={!ready || active} onClick={() => setRemoving(true)}>
              {t("remove")}
            </Button>
            {active ? <Badge>{t("removeActive")}</Badge> : null}
          </div>
        )}
      </Group>
      <ReviewDialog change={change} also={otherGateway} onApplied={() => keep(DRAFT, null)} />
      {removing ? <RemoveDialog profile={saved} onClose={() => setRemoving(false)} onRemoved={onRemoved} /> : null}
    </form>
  );
}

function AllowedExits({ exits, value, onChange }: { exits: readonly Exit[]; value: readonly string[]; onChange: (ids: string[]) => void }): ReactElement {
  const t = useText(T);
  return (
    <fieldset className="stack stack--tight">
      <legend className="cv-field__label">{t("allowed")}</legend>
      <p className="cv-field__hint">{t("allowedAll")}</p>
      {exits.map((exit) => (
        <Checkbox key={exit.exitId} label={exit.label} checked={value.includes(exit.exitId)} onChange={(on) => onChange(on ? [...value, exit.exitId] : value.filter((id) => id !== exit.exitId))} />
      ))}
    </fieldset>
  );
}

function Networks({ value, onChange }: { value: readonly string[]; onChange: (ids: string[]) => void }): ReactElement {
  const t = useText(T);
  return (
    <fieldset className="stack stack--tight">
      <legend className="cv-field__label">{t("networks")}</legend>
      <Loaded name="networks" rows={2}>
        {(networks) =>
          networks.length ? (
            networks.map((network) => (
              <Checkbox
                key={network.networkId}
                label={`${network.label ?? t(network.current ? "thisNetwork" : "otherNetwork")}${network.current && network.label ? ` (${t("now")})` : ""}`}
                checked={value.includes(network.networkId)}
                onChange={(on) => onChange(on ? [...value, network.networkId] : value.filter((id) => id !== network.networkId))}
              />
            ))
          ) : (
            <p className="cv-muted">{t("noNetworks")}</p>
          )
        }
      </Loaded>
    </fieldset>
  );
}

/** With a source it makes a copy, without one a profile that begins from the safe values. */
function NewDialog({ source, onClose, onCreated }: { source: Profile | null; onClose: () => void; onCreated: (id: string) => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const toast = useToast();
  const [name, setName] = useState(() => (source ? t("cloneName", { name: source.displayName }) : ""));
  const work = source ? "profile:clone" : "profile:new";
  const pending = usePending(work);
  const create = async (): Promise<void> => {
    const displayName = name.trim();
    const result = source
      ? await app.actions.call(work, "profiles.clone", { profileId: source.profileId, displayName })
      : await app.actions.call(work, "profiles.save", { profile: newProfile(randomProfileId(), displayName) });
    if (!result.ok) return;
    app.agent.patch("profiles", (all) => (all.some((p) => p.profileId === result.value.profileId) ? all : [...all, result.value]));
    toast(t(source ? "created" : "added"));
    onCreated(result.value.profileId);
    onClose();
  };
  return (
    <Modal
      open
      title={t(source ? "cloneTitle" : "add")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button variant="primary" disabled={!name.trim()} pending={pending ? t("creating") : null} onClick={() => void create()}>
            {t("create")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <p className="cv-muted">{t(source ? "cloneText" : "addText")}</p>
        <TextField label={t("name")} value={name} maxLength={60} onChange={(e) => setName(e.target.value)} />
        <FailureOf name={work} />
      </div>
    </Modal>
  );
}

function RemoveDialog({ profile, onClose, onRemoved }: { profile: Profile; onClose: () => void; onRemoved: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const pending = usePending("profile:remove");
  const text = useMemo(() => t("removeText", { name: profile.displayName }), [t, profile.displayName]);
  return (
    <Modal
      open
      title={t("remove")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button
            variant="danger"
            pending={pending ? t("removing") : null}
            onClick={() =>
              void app.actions.call("profile:remove", "profiles.remove", { profileId: profile.profileId }).then((result) => {
                if (!result.ok) return;
                app.agent.patch("profiles", (all) => all.filter((p) => p.profileId !== profile.profileId));
                onClose();
                onRemoved();
              })
            }
          >
            {t("remove")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <p>{text}</p>
        <FailureOf name="profile:remove" />
      </div>
    </Modal>
  );
}
