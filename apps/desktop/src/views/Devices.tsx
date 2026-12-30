import { useState, type ReactElement } from "react";
import { FileUp, Plus, Unplug } from "lucide-react";
import type { Capabilities, GatewayBinding, ServiceStatus } from "@cavevpn/contracts";
import { Alert, Badge, Button, Checkbox, Fingerprint, Modal, Table, TextArea, TextField, lackText, reasonText, type Tone } from "@cavevpn/ui";
import { go, previewGateway, reload, useAgent, useApp, useFailure, useLang, usePending, useReady, useText } from "../app";
import { clock } from "../lib/clock";
import { formatDateTime, formatMoment } from "../lib/format";
import { texts } from "../lib/text";
import { abilityName } from "../state/abilities";
import type { Gateway } from "../state/agent";
import { newProfile, randomProfileId } from "../state/firstProfiles";
import { profileThrough } from "../state/route";
import { GatewayAdmin, endAdminSession } from "./GatewayAdmin";
import { CommandLine, FailureOf, Group, Loaded } from "./parts";

const T = texts({
  this: ["Αυτός ο υπολογιστής", "This computer"],
  thisText: ["Τι μπορεί να κάνει το Cave VPN εδώ και τι έχει επιβεβαιωθεί.", "What Cave VPN can do here and what has been confirmed."],
  platform: ["Σύστημα", "System"],
  service: ["Έκδοση υπηρεσίας", "Service version"],
  resolver: ["Πρόγραμμα DNS", "DNS program"],
  "resolver.bundled": ["Unbound {version}, από το Cave VPN", "Unbound {version}, from Cave VPN"],
  "resolver.system": ["Unbound {version}, από το σύστημα", "Unbound {version}, from the system"],
  "resolver.checking": ["Το Unbound βρέθηκε και δεν έχει απαντήσει ακόμη.", "Unbound was found and has not answered yet."],
  "resolver.broken": ["Το Unbound υπάρχει αλλά δεν λειτουργεί. Τα τοπικά φίλτρα δεν μπορούν να τρέξουν.", "Unbound is here but does not work. Local filters cannot run."],
  "resolver.none": ["Δεν βρέθηκε το Unbound. Τα τοπικά φίλτρα το χρειάζονται.", "Unbound was not found. Local filters need it."],
  recovery: ["Οδηγίες ανάκτησης", "Recovery steps"],
  capabilities: ["Δυνατότητες", "Abilities"],
  ability: ["Δυνατότητα", "Ability"],
  state: ["Κατάσταση", "State"],
  checked: ["Έλεγχος", "Checked"],
  verified: ["Επιβεβαιώθηκε", "Confirmed"],
  configured: ["Έτοιμη, χωρίς επιβεβαίωση", "Set up, not confirmed"],
  supported: ["Υποστηρίζεται, δεν έχει ρυθμιστεί", "Supported, not set up"],
  unsupported: ["Δεν υποστηρίζεται εδώ", "Not supported here"],
  never: ["Ποτέ", "Never"],
  gateway: ["Πύλη σπιτιού", "Home gateway"],
  noGateway: ["Δεν έχεις πύλη", "You have no gateway"],
  noGatewayText: ["Η πύλη είναι ένα μικρό Linux στο σπίτι σου. Φιλτράρει τα ονόματα για τις συσκευές του σπιτιού και στέλνει την κίνησή τους από το σπίτι ή από μια έξοδο αλλού. Δουλεύει μόνο μέσα στο δίκτυο του σπιτιού, όχι όταν λείπεις. Είναι προαιρετική.", "A gateway is a small Linux machine in your home. It filters names for the devices there and sends their traffic out through the house or through an exit elsewhere. It works only inside your home network, not while you are away. It is optional."],
  add: ["Προσθήκη πύλης", "Add gateway"],
  "g.active": ["Συνδεδεμένη πύλη", "Linked gateway"],
  "g.pending": ["Η εγγραφή δεν ολοκληρώθηκε", "Registration is not complete"],
  "g.revoked": ["Η πρόσβαση ανακλήθηκε", "Access was revoked"],
  "g.expired": ["Η πρόσβαση έληξε", "Access has expired"],
  expires: ["Λήξη", "Expires"],
  noExpiry: ["Χωρίς λήξη", "No expiry"],
  group: ["Ομάδα", "Group"],
  gatewayPrint: ["Αποτύπωμα πύλης", "Gateway fingerprint"],
  devicePrint: ["Αποτύπωμα αυτού του υπολογιστή", "Fingerprint of this computer"],
  deviceKey: ["Δημόσιο κλειδί αυτού του υπολογιστή", "Public key of this computer"],
  join1: ["Έγκριση στην πύλη", "Approval on the gateway"],
  join1Text: ["Ο διαχειριστής επικολλά το κλειδί στην πύλη και συγκρίνει το αποτύπωμα με αυτό που βλέπεις εδώ. Η πρόσκληση ισχύει πέντε λεπτά.", "The administrator pastes the key into the gateway and compares the fingerprint with the one you see here. The invitation is valid for five minutes."],
  join2: ["Επιβεβαίωση από εδώ", "Confirmation from here"],
  join2Text: ["Μετά την έγκριση έχεις άλλα πέντε λεπτά. Σύγκρινε το αποτύπωμα της πύλης με αυτό που γράφει η κονσόλα της και επιβεβαίωσε μόνο αν είναι ίδια.", "After the approval you have another five minutes. Compare the fingerprint of the gateway with the one on its console, and confirm only if they are the same."],
  matches: ["Τα αποτυπώματα είναι ίδια", "The fingerprints match"],
  asking: ["Αναμονή για την πύλη…", "Waiting for the gateway…"],
  notYet: ["Η πύλη δεν έχει εγκρίνει ακόμη αυτόν τον υπολογιστή", "The gateway has not approved this computer yet"],
  notYetText: ["Πρώτα ο διαχειριστής κάνει το βήμα 1. Μόλις τελειώσει, δοκίμασε ξανά.", "The administrator does step 1 first. When that is done, try again."],
  tryAgain: ["Δοκιμή ξανά", "Try again"],
  leave: ["Αποσύνδεση από την πύλη", "Leave the gateway"],
  leaveText: ["Αυτός ο υπολογιστής θα ξεχάσει την πύλη «{name}». Προφίλ που περνούν από αυτήν δεν θα συνδέονται.", "This computer will forget the gateway “{name}”. Profiles that go through it will not connect."],
  again: ["Νέα πρόσκληση", "New invitation"],
  useText: ["Για να περνά η κίνησή σου από την πύλη χρειάζεται ένα προφίλ με αυτόν τον δρόμο.", "A profile with this path sends your traffic through the gateway."],
  make: ["Δημιουργία προφίλ για την πύλη", "Make a profile for the gateway"],
  making: ["Δημιουργία…", "Creating…"],
  show: ["Άνοιγμα στον χάρτη", "Open on the map"],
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
  label: ["Πώς θα λέγεται η πύλη εδώ", "What to call the gateway here"],
  labelHint: ["Το όνομα αυτού του υπολογιστή το έβαλε ο διαχειριστής στην πρόσκληση.", "The administrator named this computer in the invitation."],
  register: ["Εγγραφή", "Register"],
  registering: ["Εγγραφή…", "Registering…"],
  noOffer: ["Η πρόσκληση δεν περιέχει στοιχεία πύλης.", "The invitation holds no gateway details."],
  working: ["Αποστολή…", "Sending…"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
});

type Key = keyof typeof T;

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
                <>
                  <div>
                    <dt>{t("service")}</dt>
                    <dd>{service.agentVersion}</dd>
                  </div>
                  <div>
                    <dt>{t("resolver")}</dt>
                    <dd><ResolverLine service={service} /></dd>
                  </div>
                </>
              ) : null}
            </dl>
            <Table
              hideCaption
              caption={t("capabilities")}
              rows={capabilities.items}
              rowKey={(item) => item.name}
              columns={[
                { key: "name", title: t("ability"), header: true, cell: (item) => abilityName(item.name, lang) },
                {
                  key: "state",
                  title: t("state"),
                  cell: (item) => {
                    const [tone, key] = state(item);
                    return (
                      <>
                        <Badge tone={tone}>{t(key)}</Badge>
                        {!item.supported && item.requirements?.length ? <p className="cv-muted">{lackText(item.requirements, lang)}</p> : item.reasonCode ? <p className="cv-muted">{reasonText(item.reasonCode, lang).title}</p> : null}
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

/** Who answers for the local filters. One that still starts is no reason to worry, one that cannot is. */
function ResolverLine({ service }: { service: ServiceStatus }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const program = service.resolverProgram;
  if (!program) return <>{t("resolver.none")}</>;
  if (program.state === "broken") {
    return (
      <>
        {t("resolver.broken")}{" "}
        <Button variant="quiet" onClick={() => go(app, "recovery")}>
          {t("recovery")}
        </Button>
      </>
    );
  }
  return <>{program.state === "ready" && program.version ? t(`resolver.${program.origin}`, { version: program.version }) : t("resolver.checking")}</>;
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
      {binding?.status === "active" ? <GatewayAdmin binding={binding} /> : null}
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
  const making = usePending("gateway:profile");
  const known = useAgent((s) => s.profiles.data !== null);
  const through = useAgent((s) => profileThrough(s.profiles.data, binding) !== null);
  /** Leads to the map with the way through the gateway chosen. Nothing connects before the person says so. */
  const use = async (): Promise<void> => {
    if (!through) {
      const profile = newProfile(randomProfileId(), binding.label, { routingMode: "HOME_GATEWAY", dnsPolicy: "gateway", gatewayId: binding.gatewayId });
      const made = await app.actions.call("gateway:profile", "profiles.save", { profile });
      if (!made.ok) return;
      app.agent.patch("profiles", (all) => [...all.filter((p) => p.profileId !== made.value.profileId), made.value]);
    }
    previewGateway(app, binding);
    go(app, "map");
  };
  const silent = useFailure("gateway:confirm")?.safeParams?.["reason"] === "GATEWAY_SILENT";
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
        {binding.status === "pending" ? null : (
          <>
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
          </>
        )}
      </dl>
      {binding.status === "pending" ? (
        <ol className="guide">
          <li>
            <h3>{t("join1")}</h3>
            <p className="cv-muted">{t("join1Text")}</p>
            <p className="cv-field__label">{t("deviceKey")}</p>
            <CommandLine text={binding.devicePublicKey} isKey />
            <p className="cv-field__label">{t("devicePrint")}</p>
            <Fingerprint value={binding.deviceFingerprint} label={t("devicePrint")} />
          </li>
          <li>
            <h3>{t("join2")}</h3>
            <p className="cv-muted">{t("join2Text")}</p>
            <p className="cv-field__label">{t("gatewayPrint")}</p>
            <Fingerprint value={binding.gatewayFingerprint} label={t("gatewayPrint")} />
          </li>
        </ol>
      ) : null}
      {/* Before the approval the gateway says nothing at all. That is a step, not a fault. */}
      {silent ? (
        <Alert tone="wait" live="status" title={t("notYet")}>
          {t("notYetText")}
        </Alert>
      ) : (
        <FailureOf name="gateway:confirm" />
      )}
      {binding.status === "active" && known && !through ? <p className="cv-muted">{t("useText")}</p> : null}
      <FailureOf name="gateway:profile" />
      <div className="row">
        {binding.status === "active" && known ? (
          <Button variant="primary" disabled={!ready} pending={making ? t("making") : null} onClick={() => void use()}>
            {t(through ? "show" : "make")}
          </Button>
        ) : null}
        {binding.status === "pending" ? (
          <Button
            variant="primary"
            disabled={!ready}
            pending={confirming ? t("asking") : null}
            onClick={() => void app.actions.call("gateway:confirm", "gateway.confirm", { gatewayId: binding.gatewayId, gatewayFingerprint: binding.gatewayFingerprint }).then((r) => r.ok && reload(app, "gateway", "exits"))}
          >
            {t(silent ? "tryAgain" : "matches")}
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
                  endAdminSession();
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
    setName(result.value.offer?.label ?? "");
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
          <TextField label={t("label")} hint={t("labelHint")} value={name} maxLength={60} onChange={(e) => setName(e.target.value)} />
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
