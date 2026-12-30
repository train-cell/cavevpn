package explain

// What a computer or a profile lacks. These names come in the list "missing" of
// a refusal and in "requirements" of a capability. They stand apart from the
// reason codes because they name things and not events.
const (
	Computer = "What the computer lacks"
	Profile  = "What an exit or a rule lacks"
)

var lacking = []Entry{
	{"administrator-rights", Computer, Text{"Η υπηρεσία δεν έχει δικαιώματα διαχειριστή.", "Εγκατάστησε ξανά το Cave VPN."}, Text{"The service has no administrator rights.", "Install Cave VPN again."}},
	{"programs-that-only-administrators-can-change", Computer, Text{"Τα προγράμματα του Cave VPN βρίσκονται σε φάκελο που αλλάζουν και άλλοι εκτός από διαχειριστές.", "Εγκατάστησέ το ξανά στον προτεινόμενο φάκελο."}, Text{"The programs of Cave VPN are in a folder that others than administrators can change.", "Install it again in the suggested folder."}},
	{"kernel-wireguard", Computer, Text{"Ο πυρήνας του συστήματος δεν έχει WireGuard.", "Ενημέρωσε το σύστημα."}, Text{"The kernel of the system has no WireGuard.", "Update the system."}},
	{"kernel-nftables", Computer, Text{"Ο πυρήνας του συστήματος δεν έχει nftables.", "Ενημέρωσε το σύστημα."}, Text{"The kernel of the system has no nftables.", "Update the system."}},
	{"kernel-ipv6", Computer, Text{"Το IPv6 είναι κλειστό στο σύστημα.", ""}, Text{"IPv6 is turned off in the system.", ""}},
	{"cavevpn-guard.service", Computer, Text{"Δεν είναι ενεργή η υπηρεσία που κλείνει το δίκτυο όσο ξεκινά ο υπολογιστής.", "Εγκατάστησε ξανά το Cave VPN ή διάλεξε προφίλ χωρίς αυστηρή προστασία."}, Text{"The service that closes the network while the computer starts is not enabled.", "Install Cave VPN again, or choose a profile without strict protection."}},
	{"guard-before-network", Computer, Text{"Το macOS δεν μπορεί να κλείσει το δίκτυο πριν ανοίξει, οπότε εδώ δεν υπάρχει αυστηρή προστασία.", "Διάλεξε προφίλ χωρίς αυστηρή προστασία."}, Text{"macOS cannot close the network before it opens, so there is no strict protection here.", "Choose a profile without strict protection."}},
	{"cavevpn-dns-account", Computer, Text{"Λείπει ο λογαριασμός συστήματος για το τοπικό DNS.", "Εγκατάστησε ξανά το Cave VPN."}, Text{"The system account for local DNS is missing.", "Install Cave VPN again."}},
	{"_cavevpndns-account", Computer, Text{"Λείπει ο λογαριασμός συστήματος για το τοπικό DNS.", "Εγκατάστησε ξανά το Cave VPN."}, Text{"The system account for local DNS is missing.", "Install Cave VPN again."}},
	{"systemd-resolved", Computer, Text{"Δεν λειτουργεί το systemd-resolved, που αλλάζει το DNS με ασφάλεια.", "Ενεργοποίησέ το."}, Text{"systemd-resolved, which changes DNS safely, is not running.", "Turn it on."}},
	{"resolv.conf-managed-by-systemd-resolved", Computer, Text{"Άλλο πρόγραμμα γράφει το DNS στο /etc/resolv.conf.", "Άφησε το systemd-resolved να διαχειρίζεται το αρχείο."}, Text{"Another program writes the DNS in /etc/resolv.conf.", "Let systemd-resolved manage the file."}},
	{"networkmanager-managed-link", Computer, Text{"Το NetworkManager δεν δέχτηκε τη σήραγγα και δεν υπάρχει άλλος τρόπος να οριστεί το DNS.", "Ενεργοποίησε το systemd-resolved."}, Text{"NetworkManager did not accept the tunnel, and there is no other way to set the DNS.", "Turn on systemd-resolved."}},
	{"packet-filter", Computer, Text{"Το τείχος προστασίας του macOS δεν απαντά.", "Κάνε επανεκκίνηση του Mac."}, Text{"The firewall of macOS does not answer.", "Restart the Mac."}},
	{"pf-anchor-com.apple", Computer, Text{"Οι κανόνες του macOS άλλαξαν και αγνοούν τους δικούς μας.", "Επανέφερε το αρχικό /etc/pf.conf."}, Text{"The rules of macOS were changed and ignore ours.", "Restore the original /etc/pf.conf."}},
	{"pf-on-loopback", Computer, Text{"Οι κανόνες του macOS αγνοούν την κίνηση μέσα στον υπολογιστή, οπότε τα τοπικά φίλτρα δεν προστατεύονται.", "Αφαίρεσε το «set skip on lo0» από το /etc/pf.conf."}, Text{"The rules of macOS ignore traffic inside the computer, so local filters are not protected.", "Remove \"set skip on lo0\" from /etc/pf.conf."}},
	{"secret-store", Computer, Text{"Το σύστημα δεν έχει χώρο όπου να φυλάσσονται με ασφάλεια τα κλειδιά.", "Εγκατάστησε ξανά το Cave VPN."}, Text{"The system has no place where keys can be kept safely.", "Install Cave VPN again."}},
	{"signed-wireguard-driver", Computer, Text{"Λείπει ο υπογεγραμμένος οδηγός του WireGuard.", "Βάλε το wireguard.dll δίπλα στο πρόγραμμα εγκατάστασης του Cave VPN και τρέξε το ξανά."}, Text{"The signed WireGuard driver is missing.", "Put wireguard.dll beside the setup of Cave VPN and run it again."}},
	{"name-resolution-not-set-by-group-policy", Computer, Text{"Ο οργανισμός σου ορίζει το DNS σε αυτόν τον υπολογιστή.", "Ρώτησε τον διαχειριστή."}, Text{"Your organisation sets the DNS on this computer.", "Ask the administrator."}},
	{"ipv4-route-to-exit", Computer, Text{"Αυτό το δίκτυο δεν φτάνει στην έξοδο με IPv4.", "Έλεγξε το δίκτυο."}, Text{"This network does not reach the exit over IPv4.", "Check the network."}},
	{"ipv6-route-to-exit", Computer, Text{"Αυτό το δίκτυο δεν φτάνει στην έξοδο με IPv6.", "Έλεγξε το δίκτυο ή διάλεξε έξοδο με διεύθυνση IPv4."}, Text{"This network does not reach the exit over IPv6.", "Check the network, or choose an exit with an IPv4 address."}},
	{"wireguard", Computer, Text{"Εδώ δεν μπορεί να ανοίξει σήραγγα WireGuard.", ""}, Text{"No WireGuard tunnel can be opened here.", ""}},
	{"dns", Computer, Text{"Εδώ δεν μπορεί να αλλάξει το DNS.", ""}, Text{"The DNS cannot be changed here.", ""}},
	{"strict-killswitch", Computer, Text{"Εδώ δεν υπάρχει αυστηρή προστασία.", "Διάλεξε προφίλ χωρίς αυτήν."}, Text{"There is no strict protection here.", "Choose a profile without it."}},
	{"hold-until-verified", Computer, Text{"Εδώ δεν μπορεί να ελεγχθεί η έξοδος πριν τη χρησιμοποιήσουν οι εφαρμογές.", "Διάλεξε προφίλ που δεν το ζητά."}, Text{"An exit cannot be checked here before applications use it.", "Choose a profile that does not ask for it."}},
	{"local-filters", Computer, Text{"Εδώ δεν λειτουργούν τα τοπικά φίλτρα.", ""}, Text{"Local filters do not work here.", ""}},

	{"dns-provider", Profile, Text{"Δεν έχεις διαλέξει πάροχο DNS για τα τοπικά φίλτρα.", "Διάλεξε έναν στα φίλτρα."}, Text{"No DNS provider is chosen for local filters.", "Choose one under filters."}},
	{"exit-ip-verifier", Profile, Text{"Δεν έχει οριστεί υπηρεσία που επιβεβαιώνει τη δημόσια διεύθυνση.", "Όρισέ την στις ρυθμίσεις."}, Text{"No service that confirms the public address is set.", "Set one in the settings."}},
	{"gateway", Profile, Text{"Κανόνες για άλλες συσκευές εφαρμόζει μόνο η οικιακή πύλη.", "Όρισέ τους στην πύλη."}, Text{"Only the home gateway applies rules for other devices.", "Set them on the gateway."}},
	{"block-rule", Profile, Text{"Ό,τι δεν περνά από το VPN κόβεται ήδη, οπότε εδώ γίνονται μόνο εξαιρέσεις.", ""}, Text{"Everything outside the VPN is stopped already, so only exceptions can be made here.", ""}},
	{"no-exit", Profile, Text{"Δεν έχεις προσθέσει ακόμη καμία έξοδο.", "Πρόσθεσε μία στις τοποθεσίες."}, Text{"You have not added an exit yet.", "Add one under Places."}},
	{"not-allowed", Profile, Text{"Το προφίλ δεν επιτρέπει αυτή την έξοδο.", "Διάλεξε άλλη ή άλλαξε το προφίλ."}, Text{"The profile does not allow this exit.", "Choose another one, or change the profile."}},
	{"disabled", Profile, Text{"Η έξοδος είναι απενεργοποιημένη.", "Διάλεξε άλλη."}, Text{"The exit is disabled.", "Choose another one."}},
	{"expired", Profile, Text{"Η έξοδος έχει λήξει.", "Ζήτησε καινούριο αρχείο από τον διαχειριστή της."}, Text{"The exit has expired.", "Ask whoever runs it for a new file."}},
	{"no-dns", Profile, Text{"Η έξοδος δεν δίνει δικό της DNS.", "Διάλεξε άλλη ή προφίλ με τοπικά φίλτρα."}, Text{"The exit brings no DNS of its own.", "Choose another one, or a profile with local filters."}},
	{"no-expected-ip", Profile, Text{"Για αυτή την έξοδο δεν έχει οριστεί ποια δημόσια διεύθυνση περιμένουμε.", "Επιβεβαίωσέ την μία φορά."}, Text{"No public address is known that this exit should have.", "Confirm it once."}},
	{"filter-malware", Profile, Text{"Δεν ισχύει το φίλτρο για κακόβουλο λογισμικό.", "Τα φίλτρα ανοίγουν στη σελίδα Φίλτρα. Όσα δεν έχουν λίστα χρειάζονται πρώτα μία λήψη."}, Text{"The filter for malware is not in force.", "Filters are turned on in Filters. One without a list needs a download first."}},
	{"filter-phishing", Profile, Text{"Δεν ισχύει το φίλτρο για phishing.", "Τα φίλτρα ανοίγουν στη σελίδα Φίλτρα. Όσα δεν έχουν λίστα χρειάζονται πρώτα μία λήψη."}, Text{"The filter for phishing is not in force.", "Filters are turned on in Filters. One without a list needs a download first."}},
	{"filter-trackers", Profile, Text{"Δεν ισχύει το φίλτρο για trackers.", "Τα φίλτρα ανοίγουν στη σελίδα Φίλτρα. Όσα δεν έχουν λίστα χρειάζονται πρώτα μία λήψη."}, Text{"The filter for trackers is not in force.", "Filters are turned on in Filters. One without a list needs a download first."}},
	{"filter-ads", Profile, Text{"Δεν ισχύει το φίλτρο για διαφημίσεις.", "Τα φίλτρα ανοίγουν στη σελίδα Φίλτρα. Όσα δεν έχουν λίστα χρειάζονται πρώτα μία λήψη."}, Text{"The filter for ads is not in force.", "Filters are turned on in Filters. One without a list needs a download first."}},
	{"gateway-filters", Profile, Text{"Η οικιακή πύλη δεν λέει ποια φίλτρα εφαρμόζει.", "Έλεγξέ τα στην πύλη."}, Text{"The home gateway does not say which filters it uses.", "Check them on the gateway."}},
	{"confirmed-address", Profile, Text{"Δεν επιβεβαιώθηκε η δημόσια διεύθυνση της εξόδου.", "Δοκίμασε ξανά τον έλεγχο ή διάλεξε άλλη υπηρεσία ελέγχου."}, Text{"The public address of the exit is not confirmed.", "Run the check again, or choose another address service."}},
}
