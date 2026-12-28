import type { Lang } from "./translate";
import type { ReasonText } from "./state";

/**
 * Codes that explain a state, a check, a missing ability or a list, and that
 * are not errors of a command. Each entry is [title, what to do], first in
 * Greek and then in English.
 */
const TEXTS: Record<string, readonly [readonly [string, string], readonly [string, string]]> = {
  // Why a state is what it is
  TUNNEL_LOST: [["Η σήραγγα έκλεισε", "Ο server σταμάτησε να απαντά. Δοκίμασε ξανά ή διάλεξε άλλη έξοδο."], ["The tunnel closed", "The server stopped answering. Try again or choose another exit."]],
  TUNNEL_DOWN: [["Η σήραγγα δεν είναι ανοιχτή", "Δοκίμασε ξανά. Αν συνεχιστεί, έλεγξε αν λειτουργεί ο server."], ["The tunnel is not open", "Try again. If it keeps happening, check that the server is running."]],
  NO_HANDSHAKE: [["Ο server δεν απάντησε στη χειραψία", "Έλεγξε ότι λειτουργεί, ότι η θύρα UDP είναι ανοιχτή και ότι το κλειδί σου είναι ακόμη δηλωμένο."], ["The server did not answer the handshake", "Check that it is running, that its UDP port is open and that your key is still registered."]],
  ROUTE_LOST: [["Η κίνηση δεν περνά από τη σήραγγα", "Άλλαξε η διαδρομή του δικτύου. Δοκίμασε ξανά."], ["Traffic does not go through the tunnel", "The network route changed. Try again."]],
  ROUTE_OUTSIDE_TUNNEL: [["Η διαδρομή βγαίνει έξω από τη σήραγγα", "Δοκίμασε ξανά. Αν συνεχιστεί, κλείσε άλλα προγράμματα VPN."], ["The route leaves outside the tunnel", "Try again. If it keeps happening, close other VPN programs."]],
  BYPASS_ROUTE: [["Άλλο πρόγραμμα έβαλε διαδρομή έξω από το VPN", "Κλείσε το άλλο πρόγραμμα VPN ή εικονικών μηχανών και κάνε νέο έλεγχο."], ["Another program added a route around the VPN", "Close the other VPN or virtual machine program and check again."]],
  EGRESS_FAILED: [["Η έξοδος δεν βγάζει στο Internet", "Η σήραγγα είναι ανοιχτή, αλλά ο server δεν περνά την κίνηση. Έλεγξε τον server ή διάλεξε άλλη έξοδο."], ["The exit does not reach the Internet", "The tunnel is open, but the server does not pass traffic on. Check the server or choose another exit."]],
  EXIT_IP_UNCONFIRMED: [["Η δημόσια IP δεν έχει επιβεβαιωθεί", "Άνοιξε τις Λεπτομέρειες, δες την IP και επιβεβαίωσέ την."], ["The public IP is not confirmed", "Open Details, look at the IP and confirm it."]],
  EXIT_REMOVED: [["Η έξοδος που χρησιμοποιούσες αφαιρέθηκε", "Διάλεξε άλλη έξοδο."], ["The exit you were using was removed", "Choose another exit."]],
  NETWORK_CHANGED: [["Άλλαξε το δίκτυο", "Οι παλιοί έλεγχοι δεν ισχύουν πια. Γίνονται νέοι."], ["The network changed", "The old checks no longer count. New ones are running."]],
  NO_NETWORK: [["Ο υπολογιστής δεν έχει δίκτυο", "Σύνδεσε το Wi-Fi ή το καλώδιο. Η προστασία συνεχίζει μόλις επιστρέψει το δίκτυο."], ["This computer has no network", "Connect Wi-Fi or a cable. Protection goes on as soon as the network is back."]],
  CAPTIVE_PORTAL: [["Το Wi-Fi ζητά σύνδεση σε σελίδα εισόδου", "Αποσυνδέσου για λίγο, άνοιξε τη σελίδα του Wi-Fi και συνδέσου ξανά."], ["The Wi-Fi asks you to sign in on a page", "Disconnect for a moment, open the page of the Wi-Fi and connect again."]],
  INTERRUPTED: [["Η προηγούμενη αλλαγή διακόπηκε", "Άνοιξε την ανάκτηση για να δεις τι έμεινε."], ["The last change was interrupted", "Open recovery to see what was left."]],
  RECOVERY_RECORD_DAMAGED: [["Το αρχείο ανάκτησης είναι κατεστραμμένο", "Άνοιξε την ανάκτηση και έλεγξε τις ρυθμίσεις μία μία."], ["The recovery record is damaged", "Open recovery and check the settings one by one."]],
  DATABASE_DAMAGED: [["Οι αποθηκευμένες ρυθμίσεις δεν διαβάζονται", "Δεν έγινε καμία αλλαγή στο δίκτυο. Δες τις οδηγίες ανάκτησης."], ["The stored settings cannot be read", "Nothing changed on the network. See the recovery steps."]],
  POLICY_NO_ELIGIBLE_EXIT: [["Καμία έξοδος δεν καλύπτει το προφίλ", "Διάλεξε άλλη έξοδο ή άλλαξε εσύ τις απαιτήσεις του προφίλ."], ["No exit meets this profile", "Choose another exit, or change the requirements of the profile yourself."]],
  // The leak block
  BLOCK_NOT_CONFIRMED: [["Ο αποκλεισμός διαρροών δεν επιβεβαιώθηκε", "Κίνηση μπορεί να βγει χωρίς VPN. Δοκίμασε ξανά ή άνοιξε την ανάκτηση."], ["The leak block is not confirmed", "Traffic may leave without the VPN. Try again or open recovery."]],
  GUARD_INACTIVE: [["Ο αποκλεισμός διαρροών δεν είναι ενεργός", "Κίνηση μπορεί να βγει χωρίς VPN. Δοκίμασε ξανά."], ["The leak block is not on", "Traffic may leave without the VPN. Try again."]],
  GUARD_MISSING: [["Οι κανόνες αποκλεισμού λείπουν", "Κίνηση μπορεί να βγει χωρίς VPN. Δοκίμασε ξανά."], ["The blocking rules are missing", "Traffic may leave without the VPN. Try again."]],
  GUARD_CHANGED: [["Άλλο πρόγραμμα άλλαξε τους κανόνες αποκλεισμού", "Δες στην ανάκτηση τι άλλαξε."], ["Another program changed the blocking rules", "Open recovery to see what changed."]],
  GUARD_INEFFECTIVE: [["Ο αποκλεισμός δεν σταματά την κίνηση", "Αποσυνδέσου και δες τις οδηγίες ανάκτησης."], ["The block does not stop traffic", "Disconnect and see the recovery steps."]],
  FLOW_NOT_OBSERVED: [["Ο έλεγχος δεν είδε κίνηση", "Κάνε νέο έλεγχο."], ["The check saw no traffic", "Run the check again."]],
  FAMILY_BLOCKED: [["Αυτή η έκδοση IP μένει κλειστή επίτηδες", "Η έξοδος δεν την υποστηρίζει, οπότε δεν μπορεί να διαρρεύσει."], ["This IP version stays off on purpose", "The exit does not support it, so it cannot leak."]],
  // What this computer can do
  DNS_NOT_MANAGED: [["Το DNS το ρυθμίζει άλλο πρόγραμμα", "Το Cave VPN δεν μπορεί να το αλλάξει με ασφάλεια σε αυτόν τον υπολογιστή."], ["Another program manages DNS", "Cave VPN cannot change it safely on this computer."]],
  MISSING_REQUIREMENT: [["Λείπει κάτι που χρειάζεται το σύστημα", "Δες τι λείπει στη σελίδα Συσκευές."], ["The system lacks something it needs", "See what is missing on the Devices page."]],
  NOT_APPLICABLE: [["Δεν χρειάζεται εδώ", "Αυτός ο έλεγχος δεν αφορά τη σύνδεση που χρησιμοποιείς."], ["Not needed here", "This check does not concern the connection you use."]],
  // Filter lists
  LIST_UNREACHABLE: [["Η πηγή της λίστας δεν απάντησε", "Μένει η τελευταία σωστή λίστα. Δοκίμασε ξανά αργότερα."], ["The source of the list did not answer", "The last good list stays. Try again later."]],
  LIST_UNTRUSTED: [["Η ταυτότητα της πηγής δεν επιβεβαιώθηκε", "Η λίστα δεν χρησιμοποιήθηκε. Μένει η προηγούμενη."], ["The identity of the source was not confirmed", "The list was not used. The earlier one stays."]],
  LIST_REDIRECTED: [["Η πηγή έστειλε σε άλλη διεύθυνση", "Η λίστα δεν χρησιμοποιήθηκε. Μένει η προηγούμενη."], ["The source pointed to another address", "The list was not used. The earlier one stays."]],
  LIST_TOO_LARGE: [["Η λίστα είναι μεγαλύτερη από το όριο", "Μένει η προηγούμενη."], ["The list is larger than the limit", "The earlier one stays."]],
  LIST_BROKEN: [["Η λίστα δεν διαβάζεται", "Μένει η προηγούμενη. Δοκίμασε ξανά αργότερα."], ["The list cannot be read", "The earlier one stays. Try again later."]],
  LIST_INCOMPLETE: [["Η λήψη δεν ολοκληρώθηκε", "Μένει η προηγούμενη λίστα. Δοκίμασε ξανά."], ["The download did not finish", "The earlier list stays. Try again."]],
  LIST_SHRUNK: [["Η νέα λίστα είναι ύποπτα μικρή", "Δεν χρησιμοποιήθηκε. Μένει η προηγούμενη."], ["The new list is suspiciously small", "It was not used. The earlier one stays."]],
  LIST_CHECKSUM: [["Η λίστα δεν ταιριάζει με το αποτύπωμά της", "Δεν χρησιμοποιήθηκε. Μένει η προηγούμενη."], ["The list does not match its checksum", "It was not used. The earlier one stays."]],
  LIST_NOT_SAVED: [["Η λίστα δεν αποθηκεύτηκε", "Έλεγξε τον ελεύθερο χώρο και δοκίμασε ξανά."], ["The list was not saved", "Check the free space and try again."]],
  // Updates
  SIGNING_KEY_MISSING: [["Αυτή η έκδοση δεν ενημερώνεται από την εφαρμογή", "Δεν έχει κλειδί υπογραφής, οπότε δεν γίνεται κανένας έλεγχος."], ["This build does not update itself", "It has no signing key, so nothing is checked."]],
  CONSENT_REQUIRED: [["Ο έλεγχος για νέες εκδόσεις είναι κλειστός", "Άνοιξέ τον από τις Ρυθμίσεις."], ["Checks for new versions are off", "Turn them on in Settings."]],
  NOT_MANAGED_HERE: [["Το ενημερώνει το σύστημα", "Ο διαχειριστής πακέτων του υπολογιστή σου φέρνει τις νέες εκδόσεις."], ["The system updates it", "The package manager of your computer brings the new versions."]],
  ACTIVE_CONNECTION: [["Η προστασία είναι ανοιχτή", "Διάλεξε πότε να γίνει η εγκατάσταση."], ["Protection is on", "Choose when to install."]],
  SOURCE_UNREACHABLE: [["Η πηγή των ενημερώσεων δεν απάντησε", "Δεν άλλαξε τίποτα. Δοκίμασε ξανά αργότερα."], ["The source of the updates did not answer", "Nothing changed. Try again later."]],
  SIGNATURE_INVALID: [["Η υπογραφή δεν είναι του έργου", "Το πακέτο απορρίφθηκε. Μένει η τρέχουσα έκδοση."], ["The signature is not from the project", "The package was refused. The current version stays."]],
  MANIFEST_INVALID: [["Η περιγραφή της έκδοσης είναι κατεστραμμένη", "Δεν χρησιμοποιήθηκε. Μένει η τρέχουσα έκδοση."], ["The description of the version is damaged", "It was not used. The current version stays."]],
  WRONG_TARGET: [["Το πακέτο είναι για άλλο σύστημα", "Δεν εγκαταστάθηκε. Μένει η τρέχουσα έκδοση."], ["The package is for another system", "It was not installed. The current version stays."]],
  MANIFEST_EXPIRED: [["Η περιγραφή της έκδοσης έχει λήξει", "Κάνε νέο έλεγχο αργότερα."], ["The description of the version has expired", "Check again later."]],
  VERSION_OLDER: [["Η έκδοση είναι παλιότερη από όσες έχεις δει", "Δεν εγκαταστάθηκε, επειδή μια παλιά έκδοση μπορεί να έχει γνωστό κενό."], ["The version is older than one you have seen", "It was not installed, because an old version may have a known hole."]],
  INCOMPATIBLE: [["Χρειάζεται πρώτα μια ενδιάμεση έκδοση", "Ενημέρωσε πρώτα την εφαρμογή και την υπηρεσία."], ["It needs a version in between", "Update the app and the service first."]],
  PACKAGE_DAMAGED: [["Το πακέτο δεν ταιριάζει με την περιγραφή του", "Δεν εγκαταστάθηκε. Δοκίμασε ξανά τη λήψη."], ["The package does not match its description", "It was not installed. Try the download again."]],
  PACKAGE_UNSAFE: [["Το πακέτο περιέχει κάτι που δεν επιτρέπεται", "Δεν εγκαταστάθηκε. Μένει η τρέχουσα έκδοση."], ["The package holds something that is not allowed", "It was not installed. The current version stays."]],
  SELF_CHECK_FAILED: [["Η νέα έκδοση δεν ξεκίνησε στη δοκιμή", "Δεν εγκαταστάθηκε. Μένει η τρέχουσα έκδοση."], ["The new version did not start in the trial", "It was not installed. The current version stays."]],
  HEALTH_CHECK_FAILED: [["Η νέα έκδοση δεν δούλεψε σωστά", "Χρησιμοποιείται ξανά η προηγούμενη."], ["The new version did not work properly", "The earlier one is in use again."]],
  UPDATE_INTERRUPTED: [["Η εγκατάσταση διακόπηκε", "Χρησιμοποιείται ξανά η προηγούμενη έκδοση."], ["The installation was interrupted", "The earlier version is in use again."]],
};

export const moreReasons = (lang: Lang): Record<string, ReasonText> =>
  Object.fromEntries(Object.entries(TEXTS).map(([code, both]) => [code, { title: both[lang === "el" ? 0 : 1][0], next: both[lang === "el" ? 0 : 1][1] }]));
