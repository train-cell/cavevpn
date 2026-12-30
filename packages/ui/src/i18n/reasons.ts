type Both = readonly [readonly [title: string, next: string], readonly [title: string, next: string]];

/**
 * The errors whose title is fixed for the whole product, first in Greek and then
 * in English. Every other explanation comes from the table of the service.
 */
export const OWN_REASONS: Readonly<Record<string, Both>> = {
  PERMISSION_DENIED: [["Δεν δόθηκε άδεια δικτύου", "Το λειτουργικό δεν επέτρεψε την αλλαγή. Τίποτα δεν άλλαξε. Η άδεια δίνεται στην εγκατάσταση, όχι με ερώτηση τώρα. Δοκίμασε ξανά και, αν δεν αλλάξει κάτι, εγκατάστησε ξανά το Cave VPN."], ["Network permission was not given", "The operating system did not allow the change. Nothing changed. The permission comes with the installation, not with a question now. Try again, and if it stays like this, install Cave VPN again."]],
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
};
