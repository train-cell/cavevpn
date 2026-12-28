type Both = readonly [readonly [title: string, next: string], readonly [title: string, next: string]];

/**
 * Words of our own, first in Greek and then in English. They exist only for the
 * errors whose title is fixed for the whole product, and for codes that the
 * table of the service does not have. Everything else comes from that table.
 */
export const OWN_REASONS: Readonly<Record<string, Both>> = {
  PERMISSION_DENIED: [["Δεν δόθηκε άδεια δικτύου", "Το λειτουργικό δεν επέτρεψε την αλλαγή. Τίποτα δεν άλλαξε. Δοκίμασε ξανά όταν είσαι έτοιμος να εγκρίνεις την άδεια."], ["Network permission was not given", "The operating system did not allow the change. Nothing changed. Try again when you are ready to approve it."]],
  POLICY_MANAGED: [["Αυτή τη ρύθμιση ελέγχει ο διαχειριστής συστήματος", "Μπορείς να τη δεις, αλλά όχι να την αλλάξεις από εδώ."], ["The system administrator controls this setting", "You can see it, but you cannot change it here."]],
  AGENT_UNREACHABLE: [["Δεν μπορώ να επιβεβαιώσω την τρέχουσα προστασία", "Η υπηρεσία του Cave VPN δεν απαντά. Μπορεί να ισχύει ακόμη αποκλεισμός. Δοκίμασε ξανά ή άνοιξε την ανάκτηση."], ["I cannot confirm the current protection", "The Cave VPN service does not answer. A block may still be in place. Try again or open recovery."]],
  PROFILE_UNSUPPORTED: [["Το προφίλ ζητά μη διαθέσιμη δυνατότητα", "Άλλαξε τα πεδία που σημειώνονται. Δεν χαμηλώνω μόνος μου την προστασία."], ["The profile asks for something that is not available", "Change the marked fields. Protection is never lowered on its own."]],
  STALE_REVISION: [["Η πολιτική άλλαξε όσο την επεξεργαζόσουν", "Φόρτωσα τη νέα έκδοση. Κάνε ξανά έλεγχο πριν από την εφαρμογή."], ["The policy changed while you were editing", "The new version is loaded. Check again before you apply."]],
  NO_SAFE_EXIT: [["Καμία έξοδος δεν καλύπτει το προφίλ", "Διάλεξε άλλη έξοδο ή άλλαξε εσύ τις απαιτήσεις του προφίλ."], ["No exit meets this profile", "Choose another exit, or change the requirements of the profile yourself."]],
  DNS_UNAVAILABLE: [["Δεν επιβεβαιώθηκε το προστατευμένο DNS", "Τα ερωτήματα δεν στέλνονται χωρίς κρυπτογράφηση. Τρέξε έλεγχο DNS ή διάλεξε άλλον πάροχο."], ["Protected DNS is not confirmed", "Queries are never sent without encryption. Run a DNS check or choose another provider."]],
  EXIT_MISMATCH: [["Η έξοδος διαφέρει από την αναμενόμενη", "Οι ιστοσελίδες βλέπουν άλλη διεύθυνση από αυτή που επιβεβαίωσες. Έλεγξε τον server πριν συνεχίσεις."], ["The exit is not the one expected", "Websites see a different address from the one you confirmed. Check the server before you continue."]],
  VERIFIER_UNREACHABLE: [["Η δημόσια IP δεν επιβεβαιώθηκε πρόσφατα", "Η σύνδεση μένει ενεργή όσο ισχύουν οι τοπικοί έλεγχοι. Δοκίμασε ξανά ή άλλαξε υπηρεσία ελέγχου."], ["The public IP was not confirmed recently", "The connection stays up while the local checks hold. Try again or use another check service."]],
  UPDATE_REJECTED: [["Η ενημέρωση δεν πέρασε τον έλεγχο", "Μένει η τρέχουσα έκδοση. Δεν άλλαξε τίποτα."], ["The update did not pass the check", "The current version stays. Nothing changed."]],
  RESTORE_CONFLICT: [["Το δίκτυο άλλαξε από άλλη υπηρεσία", "Δες στην ανάκτηση ποιες ρυθμίσεις επηρεάζονται και διάλεξε τι θα γίνει."], ["Another service changed the network", "Open recovery to see which settings are affected and choose what happens."]],
  STORAGE_FULL: [["Δεν επαρκεί ο χώρος για ασφαλή αλλαγή", "Ελευθέρωσε χώρο στον δίσκο. Μέχρι τότε δεν γίνεται καμία νέα αλλαγή."], ["There is not enough space for a safe change", "Free some disk space. Until then no new change is made."]],
  // Not in the table of the service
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
