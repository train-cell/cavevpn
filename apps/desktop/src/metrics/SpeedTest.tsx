import { useEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import { ArrowDown, ArrowUp, Check, Cloud, Globe, Minus, Route, Server, Timer, X } from "lucide-react";
import { Alert, Badge, Button, ChoiceCards, EmptyState, IconButton, Modal, Skeleton, TextField, errorText, reasonText } from "@cavevpn/ui";
import type { Profile, SpeedProgress, SpeedResult } from "@cavevpn/contracts";
import { CONNECTION, go, reload, useAgent, useApp, useFailure, useLang, usePending, useReady, useText, useUi } from "../app";
import { clock, endOf } from "../lib/clock";
import { formatBytes, formatMbps, formatMoment, formatMs, formatNumber, formatTime } from "../lib/format";
import { texts } from "../lib/text";
import { SPEED_NUMBERS } from "../lib/topics";
import { StatusIcon, useStatus } from "../shell/StatusStrip";
import { isConfirmed } from "../state/agent";
import { STEPS, STOP_TEST, TEST, compare, comparisonBlock, connectAgain, measure, resumeNow, stopComparison, stopTest, type Comparison, type Outcome, type Step } from "../state/comparison";
import { CLOUDFLARE, columnsOf, differenceOf, endedBadly, finishedPhases, hostOf, isOld, networkNow, newestTest, placeOf, readServerUrl, runningTest, wayKey, wayNow, whyNotNow, type AddressProblem, type Column, type Difference, type SpeedServer, type Way } from "../state/speed";
import { FailureOf, Group, Problem } from "../views/parts";
import { SpeedDial } from "./SpeedDial";

const T = texts({
  title: ["Τεστ ταχύτητας", "Speed test"],
  text: ["Πόσα δεδομένα περνούν από τη γραμμή σου και σε πόσο χρόνο έρχεται απάντηση, χωρίς VPN και μέσα από κάθε έξοδο.", "How much data your line carries and how long an answer takes, without a VPN and through each exit."],
  help: ["Τι σημαίνουν οι αριθμοί", "What the numbers mean"],
  loading: ["Φόρτωση αποτελεσμάτων", "Loading results"],
  // The dial
  stage: ["Μέτρηση", "Measurement"],
  next: ["Θα μετρηθεί", "Will be measured"],
  live: ["Μετριέται τώρα", "Measured now"],
  direct: ["Χωρίς VPN", "Without a VPN"],
  through: ["Μέσα από {exit}", "Through {exit}"],
  gateway: ["Πύλη «{name}»", "Gateway “{name}”"],
  gatewayAlone: ["Πύλη σπιτιού", "Home gateway"],
  gatewayExit: ["Πύλη «{name}» και μετά έξοδος", "Gateway “{name}”, then an exit"],
  gatewayExitAlone: ["Πύλη σπιτιού και μετά έξοδος", "Home gateway, then an exit"],
  pausedWay: ["Το VPN είναι σε παύση", "The VPN is paused"],
  noWay: ["Τίποτα προς το παρόν", "Nothing at the moment"],
  measure: ["Μέτρηση", "Measure"],
  starting: ["Έναρξη…", "Starting…"],
  cancel: ["Ακύρωση", "Cancel"],
  cancelling: ["Ακύρωση…", "Cancelling…"],
  stop: ["Διακοπή", "Stop"],
  stopping: ["Διακοπή…", "Stopping…"],
  latency: ["Απόκριση", "Response"],
  download: ["Λήψη", "Download"],
  upload: ["Αποστολή", "Upload"],
  preparing: ["Προετοιμασία", "Preparing"],
  answers: ["Απόκριση {ms}", "Response {ms}"],
  ready: ["Έτοιμο", "Ready"],
  readyText: ["Μετρά λήψη, αποστολή και απόκριση", "Measures download, upload and response"],
  notNow: ["Όχι τώρα", "Not now"],
  noServer: ["Χωρίς server", "No server"],
  noServerText: ["Διάλεξε έναν για να ξεκινήσεις", "Choose one to begin"],
  last: ["Τελευταία μέτρηση", "Last measurement"],
  lastAt: ["Μέτρηση στις {when}", "Measured {when}"],
  notStopped: ["Η μέτρηση συνεχίζει, γιατί δεν σταμάτησε. {why}. {next}", "The measurement goes on, because it could not be stopped. {why}. {next}"],
  cost: ["Διαρκεί περίπου μισό λεπτό και χρησιμοποιεί έως 1 GB δεδομένων.", "It takes about half a minute and uses up to 1 GB of data."],
  movie: ["Το ενεργό προφίλ είναι τύπου Ταινία", "The active profile is of the type Movie"],
  movieText: ["Το τεστ γεμίζει τη γραμμή για περίπου μισό λεπτό, οπότε η ταινία μπορεί να κολλήσει.", "The test fills the line for about half a minute, so the movie may freeze."],
  offline: ["Χωρίς σύνδεση με την υπηρεσία δεν μετριέται τίποτα.", "Without a link to the service nothing is measured."],
  progress: ["Πορεία της μέτρησης", "Progress of the measurement"],
  progressText: ["{phase}, {p}%", "{phase}, {p}%"],
  server: ["Server: {host}", "Server: {host}"],
  change: ["Αλλαγή", "Change"],
  changeServer: ["Αλλαγή server", "Change the server"],
  cancelled: ["Η μέτρηση ακυρώθηκε. Δεν υπάρχει αποτέλεσμα.", "The measurement was cancelled. There is no result."],
  dismiss: ["Κλείσιμο", "Close"],
  // For a screen reader
  sayPhase: ["Μετριέται: {phase}.", "Measuring: {phase}."],
  sayResult: ["Η μέτρηση τελείωσε. {way}: λήψη {down}, αποστολή {up}, χρόνος απόκρισης {ms}.", "The measurement is over. {way}: download {down}, upload {up}, response time {ms}."],
  // The results
  results: ["Αποτελέσματα", "Results"],
  withVpn: ["Με VPN", "With a VPN"],
  gone: ["Έξοδος που δεν υπάρχει πια", "An exit that no longer exists"],
  profile: ["Προφίλ {name}", "Profile {name}"],
  goneProfile: ["Προφίλ που δεν υπάρχει πια", "A profile that no longer exists"],
  line: ["Η γραμμή σου, χωρίς σήραγγα", "Your line, without a tunnel"],
  here: ["Σε χρήση", "In use"],
  notMeasured: ["Δεν μετρήθηκε", "Not measured"],
  idle: ["Χρόνος απόκρισης", "Response time"],
  downLoaded: ["Απόκριση στη λήψη", "Response in download"],
  upLoaded: ["Απόκριση στην αποστολή", "Response in upload"],
  jitter: ["Διακύμανση", "Jitter"],
  data: ["Δεδομένα", "Data used"],
  at: ["Μετρήθηκε", "Measured"],
  serverName: ["Server", "Server"],
  elsewhere: ["Μετρήθηκε σε άλλο δίκτυο, στις {when}.", "Measured on another network, {when}."],
  noNetwork: ["Δεν είναι γνωστό αν μετρήθηκε στο δίκτυο που είσαι τώρα.", "It is not known whether this was measured on the network you are on now."],
  soFar: ["ως τώρα", "so far"],
  measuring: ["Μετριέται τώρα. Οι τελικοί αριθμοί έρχονται στο τέλος.", "Being measured now. The final numbers come at the end."],
  // A place without a result: which way is missing and how to get it
  "miss.way": ["Λείπει αυτή η διαδρομή", "This way is missing"],
  "miss.wayText": ["Πάτησε «Μέτρηση» και οι αριθμοί της θα γραφτούν εδώ.", "Press “Measure” and its numbers will be written here."],
  "miss.direct": ["Λείπει η μέτρηση χωρίς VPN", "The measurement without a VPN is missing"],
  "miss.directText": ["Η σύγκριση την κάνει με ένα πάτημα και μετά συνεχίζει το VPN.", "The comparison makes it with one press and then resumes the VPN."],
  "miss.directAlone": ["Όταν αποσυνδεθείς, πάτησε «Μέτρηση».", "Once you have disconnected, press “Measure”."],
  "miss.vpn": ["Λείπει η μέτρηση με VPN", "The measurement with a VPN is missing"],
  "miss.vpnText": ["Συνδέσου σε μια έξοδο και πάτησε «Μέτρηση». Κάθε έξοδος έχει τους δικούς της αριθμούς.", "Connect to an exit and press “Measure”. Each exit has numbers of its own."],
  "miss.vpnPaused": ["Όταν συνεχίσει το VPN, πάτησε «Μέτρηση».", "Once the VPN is on again, press “Measure”."],
  "miss.wait": ["Θα μετρηθεί όταν μπορεί να γίνει μέτρηση.", "It is measured as soon as a measurement is possible."],
  toMap: ["Επιλογή εξόδου", "Choose an exit"],
  toCompare: ["Σύγκριση", "Compare"],
  "less.rate": ["{n}% λιγότερα από τη μέτρηση χωρίς VPN", "{n}% less than without a VPN"],
  "more.rate": ["{n}% περισσότερα από τη μέτρηση χωρίς VPN", "{n}% more than without a VPN"],
  "less.time": ["{n} ms λιγότερο από τη μέτρηση χωρίς VPN", "{n} ms less than without a VPN"],
  "more.time": ["{n} ms περισσότερο από τη μέτρηση χωρίς VPN", "{n} ms more than without a VPN"],
  same: ["ίδιο", "same"],
  sameWords: ["ίδιο με τη μέτρηση χωρίς VPN", "the same as without a VPN"],
  compared: ["Οι διαφορές είναι σε σχέση με τη μέτρηση χωρίς VPN, στον ίδιο server και στο ίδιο δίκτυο.", "The differences are against the measurement without a VPN, on the same server and the same network."],
  "no.old": ["Η διαφορά δεν γράφεται, γιατί μια μέτρηση είναι παλιότερη από 24 ώρες.", "No difference is shown, because one measurement is older than 24 hours."],
  "no.server": ["Η διαφορά δεν γράφεται, γιατί οι μετρήσεις έγιναν σε άλλον server.", "No difference is shown, because the measurements used different servers."],
  "no.network": ["Η διαφορά δεν γράφεται, γιατί οι μετρήσεις έγιναν σε άλλο δίκτυο.", "No difference is shown, because the measurements were made on different networks."],
  "no.unknown-network": ["Η διαφορά δεν γράφεται, γιατί δεν είναι γνωστό αν οι μετρήσεις έγιναν στο ίδιο δίκτυο.", "No difference is shown, because it is not known whether the measurements were made on the same network."],
  kept: ["Μένει ένα αποτέλεσμα για κάθε διαδρομή, έως 7 ημέρες: αποθηκευμένο σε αυτόν τον υπολογιστή αν το ιστορικό ήταν ανοιχτό όταν μετρήθηκε, αλλιώς στη μνήμη του.", "One result is kept for each way, for up to 7 days: stored on this computer if the history was on when it was measured, otherwise in its memory."],
});

const P = texts({
  title: ["Διάλεξε πρώτα server", "Choose a server first"],
  again: ["Αλλαγή server", "Change the server"],
  text: ["Για να μετρηθεί η ταχύτητα, ο υπολογιστής ανταλλάσσει δεδομένα με έναν server. Μέχρι να διαλέξεις και να πατήσεις «Μέτρηση», δεν στέλνεται τίποτα.", "To measure speed, this computer exchanges data with a server. Until you have chosen one and pressed “Measure”, nothing is sent."],
  label: ["Server για το τεστ ταχύτητας", "Server for the speed test"],
  cloudflare: ["Cloudflare", "Cloudflare"],
  cloudflareText: ["Έτοιμος server της εταιρείας Cloudflare, στο speed.cloudflare.com. Η εταιρεία βλέπει την ώρα, πόσα δεδομένα πέρασαν και τη διεύθυνση IP από την οποία έρχεσαι.", "A ready server of the company Cloudflare, at speed.cloudflare.com. The company sees the time, how much data passed and the IP address you come from."],
  own: ["Δικός μου server", "A server of my own"],
  ownText: ["Ένας server με LibreSpeed, σε διεύθυνση που γράφεις εσύ. Τα ίδια στοιχεία τα βλέπει μόνο όποιος τον διαχειρίζεται.", "A server with LibreSpeed, at an address that you type. The same things are seen only by whoever runs it."],
  sees: ["Ποια διεύθυνση IP βλέπει ο server: χωρίς VPN τη δική σου, με VPN αυτή της εξόδου.", "Which IP address the server sees: yours without a VPN, that of the exit with one."],
  address: ["Διεύθυνση", "Address"],
  addressHint: ["Ο φάκελος με τα αρχεία garbage.php και empty.php, για παράδειγμα https://speed.example.net/backend/", "The folder with the files garbage.php and empty.php, for example https://speed.example.net/backend/"],
  "bad.empty": ["Γράψε τη διεύθυνση του server.", "Type the address of the server."],
  "bad.https": ["Η διεύθυνση πρέπει να ξεκινά με https://", "The address must begin with https://"],
  "bad.address": ["Αυτό δεν είναι διεύθυνση server.", "This is not the address of a server."],
  "bad.extra": ["Γράψε τη διεύθυνση χωρίς όνομα χρήστη, κωδικό, «?» ή «#».", "Type the address without a user name, a password, “?” or “#”."],
  save: ["Χρήση αυτού του server", "Use this server"],
  saving: ["Αποθήκευση…", "Saving…"],
  cancel: ["Ακύρωση", "Cancel"],
});

const C = texts({
  title: ["Σύγκριση με και χωρίς VPN", "Compare with and without the VPN"],
  text: ["Τέσσερα βήματα με ένα πάτημα. Ανάμεσα, το VPN μπαίνει σε παύση για περίπου μισό λεπτό.", "Four steps with one press. In between, the VPN is paused for about half a minute."],
  start: ["Σύγκριση", "Compare"],
  steps: ["Βήματα της σύγκρισης", "Steps of the comparison"],
  "step.tunnel": ["Μέτρηση με VPN", "Measure with the VPN"],
  "step.pause": ["Παύση του VPN", "Pause the VPN"],
  "step.direct": ["Μέτρηση χωρίς VPN", "Measure without the VPN"],
  "step.resume": ["Συνέχεια του VPN", "Resume the VPN"],
  "mark.waiting": ["περιμένει", "waiting"],
  "mark.running": ["σε εξέλιξη", "in progress"],
  "mark.done": ["έγινε", "done"],
  "mark.failed": ["δεν ολοκληρώθηκε", "not finished"],
  "mark.skipped": ["δεν έγινε", "not done"],
  "not.off": ["Χρειάζεται ανοιχτό VPN. Συνδέσου πρώτα και μετά γύρνα εδώ.", "It needs an open VPN. Connect first, then come back here."],
  "not.paused": ["Το VPN είναι ήδη σε παύση. Η σύγκριση γίνεται όταν συνεχίσει.", "The VPN is paused already. The comparison is possible once it is on again."],
  "not.moving": ["Η σύνδεση αλλάζει τώρα. Περίμενε να τελειώσει.", "The connection is changing now. Wait until it has finished."],
  "not.unsure": ["Χρειάζεται ανοιχτό VPN που έχει επιβεβαιωθεί.", "It needs an open VPN that has been confirmed."],
  "not.strict": ["Το προφίλ σου δεν επιτρέπει παύση, και η σύγκριση χρειάζεται μία. Μπορείς να μετρήσεις τώρα με VPN, και χωρίς VPN όταν αποσυνδεθείς εσύ.", "Your profile allows no pause, and the comparison needs one. You can measure now with the VPN, and without it once you have disconnected yourself."],
  "not.managed": ["Ο διαχειριστής του υπολογιστή ζητά προστασία που δεν μπαίνει σε παύση, και η σύγκριση χρειάζεται μία.", "The administrator of this computer asks for protection that cannot be paused, and the comparison needs a pause."],
  backBy: ["Το VPN επιστρέφει μόνο του το αργότερο στις {time}.", "The VPN comes back by itself at {time} at the latest."],
  pausedNow: ["Το VPN είναι σε παύση και επιστρέφει μόνο του το αργότερο στις {time}.", "The VPN is paused and comes back by itself at {time} at the latest."],
  ask: ["Για λίγο θα μείνεις χωρίς VPN", "You will be without a VPN for a while"],
  askText: ["Στη μέση της σύγκρισης, για περίπου μισό λεπτό, όλα τα προγράμματα βγαίνουν στο Internet χωρίς VPN και οι ιστοσελίδες βλέπουν τη δική σου IP. Το VPN επιστρέφει μόνο του σε 5 λεπτά το αργότερο, ακόμη κι αν κλείσει η εφαρμογή. Αν τότε δεν μπορεί να συνδεθεί, η κίνηση σταματά. Μόνο μετά από επανεκκίνηση του υπολογιστή συνδέεσαι εσύ.", "In the middle of the comparison, for about half a minute, every program reaches the Internet without the VPN and websites see your own IP. The VPN comes back by itself after 5 minutes at the latest, even if the app is closed. If it cannot connect then, traffic stops. Only after a restart of the computer you connect yourself."],
  "do.tunnel": ["Μέτρηση με VPN: {way}", "Measure with the VPN: {way}"],
  "do.pause": ["Παύση του VPN", "Pause the VPN"],
  "do.direct": ["Μέτρηση χωρίς VPN", "Measure without the VPN"],
  "do.resume": ["Συνέχεια του VPN όπως πριν, με το προφίλ {profile}", "Resume the VPN as before, with the profile {profile}"],
  movie: ["Το ενεργό προφίλ είναι τύπου Ταινία. Η ταινία μπορεί να κολλήσει, και στη μέση η υπηρεσία της βλέπει τη δική σου IP.", "The active profile is of the type Movie. The movie may freeze, and in between its service sees your own IP."],
  bothSeen: ["Ο server {host} βλέπει μέσα σε ένα λεπτό και τη δική σου IP και την IP της εξόδου. Μπορεί λοιπόν να καταλάβει ότι ανήκουν στο ίδιο άτομο.", "Within a minute the server {host} sees both your own IP and that of the exit. So it can tell that they belong to the same person."],
  cost: ["Διαρκεί περίπου ένα λεπτό και χρησιμοποιεί έως 2 GB δεδομένων.", "It takes about a minute and uses up to 2 GB of data."],
  begin: ["Έναρξη σύγκρισης", "Start the comparison"],
  cancel: ["Ακύρωση", "Cancel"],
  close: ["Κλείσιμο", "Close"],
  now: ["Κατάσταση τώρα: {state}", "State now: {state}"],
  "end.done": ["Η σύγκριση ολοκληρώθηκε", "The comparison is complete"],
  "end.cancelled": ["Η σύγκριση διακόπηκε", "The comparison was stopped"],
  "end.changed": ["Η σύγκριση σταμάτησε, γιατί η σύνδεση άλλαξε από αλλού", "The comparison stopped, because the connection was changed from elsewhere"],
  "end.failed": ["Η σύγκριση δεν ολοκληρώθηκε", "The comparison did not finish"],
  "end.back": ["Το VPN δεν συνέχισε αμέσως", "The VPN did not resume at once"],
  resume: ["Συνέχεια τώρα", "Resume now"],
  again: ["Σύνδεση ξανά", "Connect again"],
  sending: ["Αποστολή…", "Sending…"],
});

/** The names a person knows for the two ends of a way. A way through a gateway has no exit, so the gateway gives its name. */
function useNames(): { way: (way: Way) => string; profile: (id: string | null) => string | null } {
  const t = useText(T);
  const { exits, profiles, binding } = useAgent((s) => ({ exits: s.exits.data, profiles: s.profiles.data, binding: s.gateway.data?.binding ?? null }));
  const profileOf = (id: string | null): Profile | undefined => profiles?.find((p) => p.profileId === id);
  const gateway = ({ mode, profileId }: Way): string => {
    const known = binding !== null && profileOf(profileId)?.gatewayId === binding.gatewayId;
    const what = mode === "GATEWAY_EXIT" ? "gatewayExit" : "gateway";
    return known ? t(what, { name: binding.label }) : t(`${what}Alone`);
  };
  return {
    way: (way) => (way.way === "direct" ? t("direct") : way.exitId === null ? gateway(way) : (exits?.find((e) => e.exitId === way.exitId)?.label ?? t("gone"))),
    profile: (id) => profileOf(id)?.displayName ?? null,
  };
}

export function SpeedTest(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const list = useAgent((s) => s.speed);
  const denied = useAgent((s) => s.link === "denied");
  const server = useAgent((s) => s.service.data?.preferences.speedServer ?? null);
  const known = useAgent((s) => s.service.data !== null);
  const [choosing, setChoosing] = useState(false);
  const [asking, setAsking] = useState(false);
  const change = useRef<HTMLButtonElement>(null);
  // Where the numbers belong: to a network, and some of them to a gateway with a name.
  const settled = useAgent((s) => s.networks.data !== null || s.networks.error !== null);
  const viaGateway = useAgent((s) => [wayNow(s), ...(s.speed.data?.results ?? [])].some((way) => way?.way === "tunnel" && way.exitId === null));
  useEffect(() => {
    if (ready) reload(app, "speed", "networks");
  }, [app, ready]);
  useEffect(() => {
    if (ready && viaGateway) reload(app, "gateway");
  }, [app, ready, viaGateway]);
  const help = (
    <button
      type="button"
      className="text-button speed__help"
      onClick={() => {
        app.ui.set({ topic: SPEED_NUMBERS });
        go(app, "help");
      }}
    >
      {t("help")}
    </button>
  );
  const body = (): ReactNode => {
    if (denied) return null;
    if (!list.data || !settled) {
      // Without a link the top of the page says so already.
      if (list.error && ready) return <Problem error={list.error} onRetry={() => reload(app, "speed")} />;
      return ready ? <Skeleton label={t("loading")} rows={7} /> : <p className="cv-muted">{t("offline")}</p>;
    }
    const chooser = known && (choosing || !server);
    return (
      <div className="speed" data-first={(known && !server) || undefined} data-many={(!chooser && list.data.results.filter((r) => r.way === "tunnel").length > 1) || undefined}>
        <Stage server={server} choosing={chooser} change={change} onChange={() => setChoosing(true)} />
        {chooser ? (
          <ServerChoice
            server={server}
            onDone={() => {
              setChoosing(false);
              // The button comes back with the next picture.
              requestAnimationFrame(() => (change.current ?? document.querySelector<HTMLElement>(".speed__main"))?.focus());
            }}
          />
        ) : (
          <>
            <Results results={list.data.results} onCompare={() => setAsking(true)} />
            <Compare asking={asking} ask={setAsking} />
          </>
        )}
      </div>
    );
  };
  return (
    <Group wide title={t("title")} text={t("text")} actions={help}>
      {body()}
    </Group>
  );
}

const PHASES = ["latency", "download", "upload"] as const;

/** Somebody may be watching right now, and a test takes the whole line. */
const useMovie = (): boolean => useAgent((s) => s.profiles.data?.find((p) => p.profileId === wayNow(s)?.profileId)?.preset === "movie");

/** The dial, what it measures now and the one button. */
function Stage({ server, choosing, change, onChange }: { server: SpeedServer | null; choosing: boolean; change: React.RefObject<HTMLButtonElement | null>; onChange: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const say = useText(C);
  const lang = useLang();
  const names = useNames();
  const way = useAgent(wayNow);
  const network = useAgent(networkNow);
  const { not, running, begun } = useAgent((s) => ({ not: whyNotNow(s), running: runningTest(s), begun: s.link === "ready" && newestTest(s)?.result === "pending" }));
  const results = useAgent((s) => s.speed.data?.results ?? []);
  const paused = useAgent((s) => s.snapshot?.state === "PAUSED");
  const movie = useMovie();
  const cancelled = useAgent((s) => newestTest(s)?.result === "cancelled");
  const comparison = useUi((s) => s.compare);
  const starting = usePending(TEST);
  const stopping = usePending(STOP_TEST);
  const failure = useFailure(TEST);
  const notStopped = useFailure(STOP_TEST);
  const failed = useAgent((s) => endedBadly(s, failure));
  const [closed, setClosed] = useState<string | null>(null);
  // The dial keeps the last speed of the download while the upload is measured.
  const last = useAgent((s) => ({ down: s.soFar?.downMbps ?? null, up: s.soFar?.upMbps ?? null }));

  const comparing = comparison?.state === "running";
  const step = comparing ? STEPS.find((one) => comparison.steps[one] === "running") : undefined;
  const between = step === "pause" || step === "resume";
  // A step of the comparison goes on also while it waits for the test of somebody else to end.
  const busy = !between && (running !== null || begun || starting || step !== undefined);
  const phase = busy ? (running?.phase ?? "latency") : null;

  const key = way ? wayKey(way) : null;
  // What was measured on another network says nothing about the line that the dial stands for.
  const shown = busy || between ? null : (results.find((r) => wayKey(r) === key && placeOf(r, network) !== "elsewhere") ?? null);
  const now = clock().now();
  const testId = useAgent((s) => newestTest(s)?.operationId ?? "none");
  const problem = !busy && !comparison && failed && closed !== testId ? failed : null;
  const reason = not && not !== "AGENT_UNREACHABLE" ? reasonText(not, lang) : null;

  const press = (event: React.MouseEvent): void => {
    if (comparing) return stopComparison(app);
    // The second half of a double click must not take back what the first one started.
    if (busy) return event.detail > 1 ? undefined : void stopTest(app);
    setClosed(null);
    app.ui.set({ compare: null });
    void measure(app);
  };

  const middle = (number: ReactElement): ReactNode => {
    if (between) {
      return (
        <>
          <p className="dial__title">{say(`step.${step}`)}</p>
          <p className="dial__note">{say("mark.running")}</p>
        </>
      );
    }
    if (busy) {
      const Icon = phase === "download" ? ArrowDown : phase === "upload" ? ArrowUp : null;
      return (
        <>
          <p className="dial__what" data-series={phase === "download" ? "rx" : phase === "upload" ? "tx" : undefined}>
            {Icon ? <Icon size={18} aria-hidden="true" /> : null}
            {t(running ? running.phase : "preparing")}
          </p>
          {number}
          <p className="dial__unit" aria-hidden="true">
            {phase === "latency" ? "ms" : "Mbps"}
          </p>
          <p className="dial__note cv-num" aria-hidden="true">
            {phase !== "latency" && running?.latencyMs != null ? t("answers", { ms: formatMs(running.latencyMs, lang) }) : "\u00a0"}
          </p>
        </>
      );
    }
    if (shown) {
      const pair = (value: number | null): ReactElement => (value === null ? <span className="dial__note">{t("notMeasured")}</span> : <strong className="cv-num">{formatMbps(value, lang)}</strong>);
      // The card beside it says the same with all its words.
      return (
        <div aria-hidden="true" className="dial__result">
          <p className="dial__note">{isOld(shown, now) ? t("lastAt", { when: formatMoment(shown.at, now, lang) }) : t("last")}</p>
          <p className="dial__pair" data-series="rx">
            <ArrowDown size={20} />
            {pair(shown.downMbps)}
          </p>
          <p className="dial__pair" data-series="tx">
            <ArrowUp size={20} />
            {pair(shown.upMbps)}
          </p>
          <p className="dial__unit">Mbps</p>
        </div>
      );
    }
    const [title, note] = !server ? (["noServer", "noServerText"] as const) : not ? (["notNow", null] as const) : (["ready", "readyText"] as const);
    return (
      <>
        <p className="dial__title">{t(title)}</p>
        {note ? <p className="dial__note">{t(note)}</p> : null}
      </>
    );
  };

  return (
    <section className="speed__stage" aria-label={t("stage")} data-testid="speed-stage" data-busy={busy || between || undefined}>
      <p className="speed__way">
        <span>{t(busy ? "live" : "next")}</span>
        <strong>{way ? (way.exitId === null ? names.way(way) : t("through", { exit: names.way(way) })) : t("noWay")}</strong>
        <span>{way?.way === "tunnel" ? t("profile", { name: names.profile(way.profileId) ?? "…" }) : way && paused ? t("pausedWay") : "\u00a0"}</span>
      </p>
      <div className="speed__dial">
        <SpeedDial
          down={busy ? last.down : (shown?.downMbps ?? null)}
          up={busy ? last.up : (shown?.upMbps ?? null)}
          phase={phase}
          value={!running ? null : running.phase === "latency" ? running.latencyMs : running.mbps}
        >
          {middle}
        </SpeedDial>
        {server ? (
          <Button
            size="l"
            className="speed__main"
            data-testid="speed-main"
            variant={busy || comparing ? "secondary" : "primary"}
            waiting={comparing ? (comparison.stopping && !notStopped) || step === "resume" : !busy && (not !== null || choosing)}
            pending={comparing ? (comparison.stopping && !notStopped ? t("stopping") : null) : stopping ? t("cancelling") : starting ? t("starting") : null}
            onClick={press}
          >
            {t(comparing ? "stop" : busy ? "cancel" : "measure")}
          </Button>
        ) : null}
      </div>
      {/* It stays while the test runs, because nothing may move under the button that cancels. */}
      {server && movie ? (
        <Alert tone="wait" title={t("movie")}>
          {t("movieText")}
        </Alert>
      ) : null}
      {problem ? (
        <Alert
          tone="bad"
          live="alert"
          className="speed__failed"
          title={errorText(problem, lang).title}
          actions={
            <IconButton
              label={t("dismiss")}
              icon={<X size={18} aria-hidden="true" />}
              onClick={() => {
                setClosed(testId);
                app.actions.forget(TEST);
              }}
            />
          }
        >
          {errorText(problem, lang).next}
        </Alert>
      ) : (
        <div className="speed__status">{busy ? <Progress running={running} /> : <p>{reason ? `${reason.title}. ${reason.next}` : not ? t("offline") : t("cost")}</p>}</div>
      )}
      {busy && notStopped ? (
        <p role="alert" className="speed__said">
          {t("notStopped", { why: errorText(notStopped, lang).title, next: errorText(notStopped, lang).next })}
        </p>
      ) : null}
      {!busy && !comparison && cancelled && !problem ? (
        <p role="status" className="speed__said">
          {t("cancelled")}
        </p>
      ) : null}
      {server ? (
        <div className="speed__server">
          <span>{t("server", { host: hostOf(server) })}</span>
          {choosing ? null : (
            <Button ref={change} variant="quiet" aria-label={t("changeServer")} waiting={busy || comparing} onClick={onChange}>
              {t("change")}
            </Button>
          )}
        </div>
      ) : null}
      <Announcer running={running} />
    </section>
  );
}

function Progress({ running }: { running: SpeedProgress | null }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const percent = Math.min(100, running?.percent ?? 0);
  const phase = running?.phase ?? "latency";
  return (
    <>
      <div className="speed__bar" role="progressbar" aria-label={t("progress")} aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent} aria-valuetext={t("progressText", { phase: t(phase), p: percent })}>
        <i style={{ transform: `scaleX(${percent / 100})` }} />
      </div>
      <div className="speed__line">
        <ol className="speed__phases">
          {PHASES.map((one) => (
            <li key={one} aria-current={one === phase ? "step" : undefined}>
              {t(one)}
            </li>
          ))}
        </ol>
        <span className="cv-num">
          {percent}% · {formatBytes(running?.bytesUsed ?? 0, lang)}
        </span>
      </div>
    </>
  );
}

/** Tells a screen reader each phase once and the result once. The numbers in between would never let it finish. */
function Announcer({ running }: { running: SpeedProgress | null }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const names = useNames();
  const newest = useAgent((s) => s.speed.data?.results[0] ?? null);
  const before = useRef<{ operationId: string; resultId: string | null } | null>(null);
  const [over, setOver] = useState<string | null>(null);
  const operationId = running?.operationId ?? null;
  const resultId = newest?.resultId ?? null;
  useEffect(() => {
    if (operationId !== null) {
      if (before.current?.operationId !== operationId) before.current = { operationId, resultId };
      setOver(null);
      return;
    }
    if (before.current && resultId !== before.current.resultId) {
      before.current = null;
      setOver(resultId);
    }
  }, [operationId, resultId]);
  const value = (n: number | null, write: (n: number) => string): string => (n === null ? t("notMeasured") : write(n));
  const mbps = (n: number): string => `${formatMbps(n, lang)} Mbps`;
  return (
    <p className="cv-hidden" role="status" data-testid="speed-says">
      {running
        ? t("sayPhase", { phase: t(running.phase) })
        : newest && over === newest.resultId
          ? t("sayResult", { way: names.way(newest), down: value(newest.downMbps, mbps), up: value(newest.upMbps, mbps), ms: value(newest.idleMs, (n) => formatMs(n, lang)) })
          : ""}
    </p>
  );
}

function Results({ results, onCompare }: { results: readonly SpeedResult[]; onCompare: () => void }): ReactElement {
  const t = useText(T);
  const way = useAgent(wayNow);
  const network = useAgent(networkNow);
  const testing = useAgent((s) => runningTest(s) !== null);
  const soFar = useAgent((s) => finishedPhases(s.soFar));
  const now = clock().now();
  const columns = columnsOf(results, way);
  // While a way is measured its place shows the new numbers one by one. The old ones come back when there is no result.
  const live = (column: Column): boolean => testing && column.now;
  const direct = columns[0]!;
  const differences = columns.map((column) => (direct.result && column.result?.way === "tunnel" && !live(column) && !live(direct) ? differenceOf(direct.result, column.result, now) : null));
  // One scale for every bar, or two bars beside each other would mean two things.
  const top = Math.max(0, ...columns.flatMap((c) => (live(c) ? [soFar.downMbps ?? 0] : [c.result?.downMbps ?? 0, c.result?.upMbps ?? 0])));
  const why = differences.find((d) => typeof d === "string");
  const some = differences.some((d) => d !== null && typeof d === "object");
  return (
    <section className="speed__results" aria-label={t("results")}>
      <div className="speed__cards">
        {columns.map((column, i) => {
          const difference = differences[i];
          return <Card key={column.key} column={column} top={top} difference={typeof difference === "object" ? difference : null} soFar={live(column) ? soFar : null} now={now} network={network} onCompare={onCompare} />;
        })}
      </div>
      <p className="speed__foot">
        {some ? `${t("compared")} ` : ""}
        {typeof why === "string" ? `${t(`no.${why}`)} ` : ""}
        {t("kept")}
      </p>
    </section>
  );
}

/** The sign for the eye, the words for a screen reader. No colour, because more is not always better. */
function Off({ value, unit }: { value: number | null | undefined; unit: "rate" | "time" }): ReactElement | null {
  const t = useText(T);
  const lang = useLang();
  if (value === null || value === undefined) return null;
  const n = formatNumber(Math.abs(value), lang);
  return (
    <span className="speed__off cv-num">
      <span aria-hidden="true">{value === 0 ? t("same") : `${value > 0 ? "+" : "\u2212"}${n}${unit === "rate" ? "%" : " ms"}`}</span>
      <span className="cv-hidden">{value === 0 ? t("sameWords") : t(`${value > 0 ? "more" : "less"}.${unit}`, { n })}</span>
    </span>
  );
}

/** One of the three numbers that matter most, with a bar where bars can be compared. */
function Meter({ what, value, top, children }: { what: "download" | "upload" | "idle"; value: number | null; top?: number; children?: ReactNode }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const Icon = { download: ArrowDown, upload: ArrowUp, idle: Timer }[what];
  return (
    <div className="speed__meter" data-series={what === "download" ? "rx" : what === "upload" ? "tx" : undefined}>
      <dt>
        <Icon size={16} aria-hidden="true" />
        {t(what)}
      </dt>
      <dd>
        <span className="speed__value">
          {value === null ? (
            children
          ) : (
            <>
              <strong className="cv-num">{what === "idle" ? formatNumber(value, lang, value < 10 ? 1 : 0) : formatMbps(value, lang)}</strong> {what === "idle" ? "ms" : "Mbps"} {children}
            </>
          )}
        </span>
        {what === "idle" ? null : (
          <i aria-hidden="true" className="speed__track">
            <i style={{ transform: `scaleX(${value !== null && top ? Math.max(0.01, value / top) : 0})` }} />
          </i>
        )}
      </dd>
    </div>
  );
}

function Card({ column, top, difference, soFar, now, network, onCompare }: { column: Column; top: number; difference: Difference | null; soFar: ReturnType<typeof finishedPhases> | null; now: number; network: string | null; onCompare: () => void }): ReactElement {
  const t = useText(T);
  const lang = useLang();
  const names = useNames();
  const { way, result } = column;
  // While it is measured the numbers are of this network, whatever stood here before.
  const place = result && !soFar ? placeOf(result, network) : "here";
  const Icon = way?.way === "direct" ? Globe : Route;
  const profile = way?.way === "tunnel" ? names.profile(way.profileId) : null;
  const missing = <span>{t("notMeasured")}</span>;
  const line = (label: "downLoaded" | "upLoaded" | "jitter" | "data" | "at" | "serverName", value: ReactNode): ReactElement => (
    <div>
      <dt>{t(label)}</dt>
      <dd className="cv-num">{value}</dd>
    </div>
  );
  const ms = (value: number | null): ReactNode => (value === null ? missing : formatMs(value, lang));
  const body = (): ReactElement => {
    if (soFar) {
      const word = (value: number | null): ReactElement => <span className="speed__off">{value === null ? "\u00a0" : t("soFar")}</span>;
      return (
        <>
          <dl className="speed__speeds">
            <Meter what="download" value={soFar.downMbps} top={top}>
              {word(soFar.downMbps)}
            </Meter>
            <Meter what="upload" value={null}>
              {word(null)}
            </Meter>
            <Meter what="idle" value={soFar.idleMs}>
              {word(soFar.idleMs)}
            </Meter>
          </dl>
          <p className="speed__yet">{t("measuring")}</p>
        </>
      );
    }
    if (!result) return <Missing column={column} onCompare={onCompare} />;
    return (
      <>
        <dl className="speed__speeds">
          <Meter what="download" value={result.downMbps} top={top}>
            {result.downMbps === null ? missing : <Off value={difference?.down} unit="rate" />}
          </Meter>
          <Meter what="upload" value={result.upMbps} top={top}>
            {result.upMbps === null ? missing : <Off value={difference?.up} unit="rate" />}
          </Meter>
          <Meter what="idle" value={result.idleMs}>
            {result.idleMs === null ? missing : <Off value={difference?.idle} unit="time" />}
          </Meter>
        </dl>
        {place === "here" ? null : <p className="speed__why">{place === "elsewhere" ? t("elsewhere", { when: formatMoment(result.at, now, lang) }) : t("noNetwork")}</p>}
        {result.reasonCode ? (
          <p className="speed__why">
            {reasonText(result.reasonCode, lang).title}. {reasonText(result.reasonCode, lang).next}
          </p>
        ) : null}
        <dl className="speed__more">
          {line("downLoaded", ms(result.downLoadedMs))}
          {line("upLoaded", ms(result.upLoadedMs))}
          {line("jitter", ms(result.jitterMs))}
          {line("data", formatBytes(result.bytesUsed, lang))}
          {line("at", formatMoment(result.at, now, lang))}
          {line("serverName", result.serverHost)}
        </dl>
      </>
    );
  };
  return (
    <article className="speed__card" data-testid={`speed-${way ? (way.way === "direct" ? "direct" : (way.exitId ?? way.mode)) : "none"}`} data-empty={(!result && !soFar) || undefined}>
      <header>
        <Icon size={18} aria-hidden="true" />
        <div>
          <h3>{way ? names.way(way) : t("withVpn")}</h3>
          <p>{!way ? "\u00a0" : way.way === "direct" ? t("line") : profile === null ? t("goneProfile") : t("profile", { name: profile })}</p>
        </div>
      </header>
      {column.now && place !== "elsewhere" ? <Badge tone="info">{t("here")}</Badge> : null}
      {body()}
    </article>
  );
}

/** A place without a result says which way is missing and what brings it. */
function Missing({ column, onCompare }: { column: Column; onCompare: () => void }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const online = useAgent((s) => wayNow(s)?.way === "tunnel");
  const possible = useAgent((s) => whyNotNow(s) === null);
  const block = useAgent(comparisonBlock);
  const paused = useAgent((s) => s.snapshot?.state === "PAUSED");
  const busy = useUi((s) => s.compare?.state === "running");
  const place = (title: keyof typeof T, text: keyof typeof T, action?: ReactNode): ReactElement => (
    <EmptyState compact title={t(title)} actions={action}>
      {t(text)}
    </EmptyState>
  );
  if (column.now) return place("miss.way", "miss.wayText");
  if (!possible) return place(column.way ? "miss.direct" : "miss.vpn", "miss.wait");
  if (!column.way && paused) return place("miss.vpn", "miss.vpnPaused");
  if (!column.way) return place("miss.vpn", "miss.vpnText", <Button onClick={() => go(app, "map")}>{t("toMap")}</Button>);
  if (online && !block)
    return place("miss.direct", "miss.directText", busy ? null : <Button onClick={onCompare}>{t("toCompare")}</Button>);
  return place("miss.direct", "miss.directAlone");
}

function ServerChoice({ server, onDone }: { server: SpeedServer | null; onDone: () => void }): ReactElement {
  const app = useApp();
  const t = useText(P);
  const ready = useReady();
  const pending = usePending("speed:server");
  const [kind, setKind] = useState<SpeedServer["kind"] | null>(server?.kind ?? null);
  const [text, setText] = useState(server?.kind === "librespeed" ? server.url : "");
  const [problem, setProblem] = useState<AddressProblem | null>(null);
  const field = useRef<HTMLInputElement>(null);
  const title = useRef<HTMLHeadingElement>(null);
  const again = server !== null;
  useEffect(() => {
    if (again) title.current?.focus();
    return () => app.actions.forget("speed:server");
  }, [app, again]);
  const save = async (): Promise<void> => {
    let chosen = CLOUDFLARE;
    if (kind === "librespeed") {
      const read = readServerUrl(text);
      if ("problem" in read) {
        setProblem(read.problem);
        field.current?.focus();
        return;
      }
      chosen = { kind, url: read.url };
    }
    const result = await app.actions.call("speed:server", "preferences.patch", { speedServer: chosen });
    if (!result.ok) return;
    app.agent.patch("service", (s) => ({ ...s, preferences: result.value }));
    onDone();
  };
  return (
    <form
      className="speed__choice"
      noValidate
      onSubmit={(event) => {
        event.preventDefault();
        if (kind && ready && !pending) void save();
      }}
    >
      <h3 ref={title} tabIndex={-1}>
        {t(again ? "again" : "title")}
      </h3>
      <p className="cv-muted">{t("text")}</p>
      <ChoiceCards<SpeedServer["kind"]>
        label={t("label")}
        name="speed-server"
        value={kind}
        onChange={(next) => {
          setKind(next);
          setProblem(null);
        }}
        choices={[
          { value: "cloudflare", label: t("cloudflare"), icon: <Cloud size={20} aria-hidden="true" />, detail: t("cloudflareText") },
          { value: "librespeed", label: t("own"), icon: <Server size={20} aria-hidden="true" />, detail: t("ownText") },
        ]}
      />
      {kind === "librespeed" ? (
        <TextField
          ref={field}
          label={t("address")}
          hint={t("addressHint")}
          inputMode="url"
          placeholder="https://"
          value={text}
          error={problem ? t(`bad.${problem}`) : null}
          onChange={(event) => {
            setText(event.target.value);
            setProblem(null);
          }}
        />
      ) : null}
      <p className="speed__sees">{t("sees")}</p>
      <div className="row">
        <Button type="submit" variant="primary" waiting={!kind || !ready} pending={pending ? t("saving") : null}>
          {t("save")}
        </Button>
        {again ? <Button onClick={onDone}>{t("cancel")}</Button> : null}
      </div>
      <FailureOf name="speed:server" />
    </form>
  );
}

const MARKS = { waiting: null, running: null, done: Check, failed: X, skipped: Minus } as const;

/** When a pause ends by itself, or null outside of one. */
function usePauseEnd(): string | null {
  const lang = useLang();
  const end = useAgent((s) => (isConfirmed(s) && s.snapshot.state === "PAUSED" ? s.snapshot.pausedUntil : null));
  return end ? formatTime(endOf(end), lang) : null;
}

/** With and without the VPN in one go. It always shows its four steps, so that nobody has to guess what it will do. */
function Compare({ asking, ask }: { asking: boolean; ask: (open: boolean) => void }): ReactElement {
  const app = useApp();
  const t = useText(C);
  const comparison = useUi((s) => s.compare);
  const block = useAgent(comparisonBlock);
  const testing = useAgent((s) => runningTest(s) !== null || newestTest(s)?.result === "pending");
  const starting = usePending(TEST);
  const running = comparison?.state === "running";
  const until = usePauseEnd();
  // Somebody else may change the connection while the question is open.
  useEffect(() => {
    if (block) ask(false);
  }, [block, ask]);
  return (
    <section className="speed__compare" aria-label={t("title")} data-testid="speed-compare">
      <div className="row row--between">
        <div className="line__text">
          <h3>{t("title")}</h3>
          <p className="cv-muted">{running && until ? t("pausedNow", { time: until }) : t(block && !comparison ? `not.${block}` : "text")}</p>
        </div>
        {running || block ? null : (
          <Button waiting={testing || starting} onClick={() => ask(true)}>
            {t("start")}
          </Button>
        )}
      </div>
      <ol className="speed__steps" aria-label={t("steps")}>
        {STEPS.map((step, i) => {
          const mark = comparison?.steps[step] ?? "waiting";
          const Mark = MARKS[mark];
          return (
            <li key={step} data-mark={comparison ? mark : undefined} aria-current={mark === "running" ? "step" : undefined}>
              <span className="speed__mark" aria-hidden="true">
                {Mark ? <Mark size={14} /> : i + 1}
              </span>
              <span>
                {t(`step.${step}`)}
                {comparison ? <span className="cv-hidden">, {t(`mark.${mark}`)}</span> : null}
              </span>
            </li>
          );
        })}
      </ol>
      {comparison && !running ? <CompareEnd comparison={comparison} /> : null}
      {asking && !block ? (
        <CompareQuestion
          onClose={() => ask(false)}
          onStart={() => {
            ask(false);
            void compare(app);
          }}
        />
      ) : null}
    </section>
  );
}

function CompareQuestion({ onClose, onStart }: { onClose: () => void; onStart: () => void }): ReactElement | null {
  const t = useText(C);
  const names = useNames();
  const way = useAgent(wayNow);
  const host = useAgent((s) => (s.service.data?.preferences.speedServer ? hostOf(s.service.data.preferences.speedServer) : null));
  const movie = useMovie();
  if (!way) return null;
  const words: Partial<Record<Step, Record<string, string>>> = { tunnel: { way: names.way(way) }, resume: { profile: names.profile(way.profileId) ?? "…" } };
  return (
    <Modal
      open
      title={t("title")}
      closeLabel={t("close")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button variant="primary" onClick={onStart}>
            {t("begin")}
          </Button>
        </>
      }
    >
      <div className="stack stack--tight">
        <Alert tone="wait" title={t("ask")}>
          {t("askText")}
        </Alert>
        <ol className="speed__plan">
          {STEPS.map((step) => (
            <li key={step}>{t(`do.${step}`, words[step])}</li>
          ))}
        </ol>
        {/* Through the house websites see the same address as without the VPN. */}
        {host && way.mode !== "HOME_GATEWAY" ? <p>{t("bothSeen", { host })}</p> : null}
        {movie ? <p>{t("movie")}</p> : null}
        <p className="cv-muted">{t("cost")}</p>
      </div>
    </Modal>
  );
}

/**
 * Says how it ended and what the connection is now, from the service and not
 * from the plan. It follows the state, because a pause can end by itself while
 * somebody reads this.
 */
function CompareEnd({ comparison }: { comparison: Comparison }): ReactElement {
  const app = useApp();
  const t = useText(C);
  const lang = useLang();
  const status = useStatus();
  const state = useAgent((s) => s.snapshot?.state);
  const online = useAgent((s) => wayNow(s)?.way === "tunnel");
  // Off or closed, and no pause that would end.
  const stuck = useAgent((s) => isConfirmed(s) && ["OFF", "LOCAL_FILTERS", "BLOCKED", "ERROR"].includes(s.snapshot.state));
  const until = usePauseEnd();
  const pending = usePending(CONNECTION);
  const failure = useFailure(CONNECTION);
  const { why, steps } = comparison;
  const both = steps.tunnel === "done" && steps.direct === "done";
  const well = !why || (online && both && steps.resume === "failed");
  const text = !well && why?.kind === "failed" ? errorText(why.error, lang) : null;
  const again = !well && failure ? errorText(failure, lang) : null;
  const place = useRef<HTMLDivElement>(null);
  // Whoever is left without a VPN must not have to look for the words that say so.
  useEffect(() => {
    if (why) place.current?.scrollIntoView({ block: "nearest" });
  }, [why]);
  const close = (): void => {
    app.actions.forget(TEST, CONNECTION);
    app.ui.set({ compare: null });
  };
  const bring = (work: Promise<Outcome>): void => void work.then((outcome) => outcome.kind === "ok" && close());
  return (
    <div ref={place} className="speed__end">
      <Alert
        tone={well ? "neutral" : online && why.kind !== "failed" ? "wait" : "bad"}
        live={well ? "status" : "alert"}
        title={t(well ? "end.done" : steps.resume === "failed" && !online ? "end.back" : `end.${why.kind}`)}
        actions={
          <>
            {until ? (
              <Button variant="primary" pending={pending ? t("sending") : null} onClick={() => bring(resumeNow(app))}>
                {t("resume")}
              </Button>
            ) : stuck && why ? (
              <Button variant="primary" pending={pending ? t("sending") : null} onClick={() => bring(connectAgain(app, comparison.way))}>
                {t("again")}
              </Button>
            ) : null}
            <Button onClick={close}>{t("close")}</Button>
          </>
        }
      >
        {text ? (
          <p>
            {text.title}. {text.next}
          </p>
        ) : null}
        {again && again.title !== text?.title ? (
          <p>
            {again.title}. {again.next}
          </p>
        ) : null}
        <p className="speed__state">
          <StatusIcon tone={status.tone} state={status.confirmed ? state : undefined} size={16} />
          {t("now", { state: status.title })}
        </p>
        {until ? <p>{t("backBy", { time: until })}</p> : null}
      </Alert>
    </div>
  );
}
