package rescue

// Greek first, English second.
var words = map[string][2]string{
	"agent running": {"Η υπηρεσία του Cave VPN λειτουργεί.", "The Cave VPN service is running."},
	"agent silent":  {"Η υπηρεσία του Cave VPN υπάρχει, αλλά δεν απαντά.", "The Cave VPN service is there, but it does not answer."},
	"agent absent":  {"Η υπηρεσία του Cave VPN δεν λειτουργεί.", "The Cave VPN service is not running."},

	"state OFF":           {"Δεν υπάρχει ενεργή σύνδεση.", "There is no active connection."},
	"state LOCAL_FILTERS": {"Λειτουργούν μόνο τα τοπικά φίλτρα, χωρίς VPN.", "Only local filters are on, without a VPN."},
	"state PAUSED":        {"Η προστασία είναι σε παύση.", "Protection is paused."},
	"state RECOVERING":    {"Η υπηρεσία ελέγχει τι έμεινε από πριν.", "The service checks what was left from before."},
	"state DISCONNECTING": {"Γίνεται αποσύνδεση.", "It is disconnecting."},
	"state CONNECTING":    {"Γίνεται σύνδεση.", "It is connecting."},
	"state CHECKING":      {"Γίνεται έλεγχος της σύνδεσης.", "The connection is being checked."},
	"state HOME_ACTIVE":   {"Υπάρχει σύνδεση με την οικιακή πύλη.", "Connected to the home gateway."},
	"state EXIT_ACTIVE":   {"Υπάρχει σύνδεση με έξοδο VPN.", "Connected to a VPN exit."},
	"state DEGRADED":      {"Υπάρχει σύνδεση, αλλά κάτι δεν επιβεβαιώθηκε.", "Connected, but something could not be confirmed."},
	"state BLOCKED":       {"Η κίνηση είναι σταματημένη για προστασία.", "Traffic is stopped for protection."},
	"state ERROR":         {"Κάτι πήγε στραβά.", "Something went wrong."},

	"stopped":       {"Το Cave VPN σταματά την κίνηση που δεν περνά από το VPN.", "Cave VPN stops traffic that does not go through the VPN."},
	"not stopped":   {"Το Cave VPN δεν σταματά καμία κίνηση.", "Cave VPN does not stop any traffic."},
	"there":         {"Το Cave VPN έχει βάλει σε αυτόν τον υπολογιστή:", "Cave VPN put this on the computer:"},
	"nothing there": {"Το Cave VPN δεν έχει αλλάξει τίποτα σε αυτόν τον υπολογιστή.", "Cave VPN has changed nothing on this computer."},
	"changed":       {"Αυτά τα άλλαξε άλλο πρόγραμμα:", "Another program changed these:"},
	"cannot look":   {"Το σύστημα δεν απάντησε, οπότε δεν είναι γνωστό τι ισχύει.", "The system did not answer, so nobody can say what is in place."},
	"rights":        {"Χρειάζονται δικαιώματα διαχειριστή. Τρέξε: %s", "This needs administrator rights. Run: %s"},
	"held":          {"Η υπηρεσία κρατά το δίκτυο και δεν απαντά. Σταμάτησέ τη με: %s\nΜετά τρέξε ξανά: %s", "The service holds the network and does not answer. Stop it with: %s\nThen run again: %s"},

	"dns bundled": {"Πρόγραμμα DNS: Unbound %s, αυτό που συνοδεύει το Cave VPN.", "DNS program: Unbound %s, the one that comes with Cave VPN."},
	"dns system":  {"Πρόγραμμα DNS: Unbound %s, αυτό του συστήματος.", "DNS program: Unbound %s, the one of the system."},
	"dns running": {"Λειτουργεί τώρα.", "It is running now."},

	"next recover": {"Για να γυρίσει το δίκτυο όπως ήταν, τρέξε: %s", "To get the network back as it was, run: %s"},
	"next start":   {"Για να ξεκινήσει η υπηρεσία, τρέξε: %s", "To start the service, run: %s"},
	"next stop":    {"Σταμάτησε την υπηρεσία με: %s\nΜετά ξεκίνησέ τη με: %s", "Stop the service with: %s\nThen start it with: %s"},
	"next again":   {"Δοκίμασε ξανά με: %s", "Try again with: %s"},
	"next nothing": {"Δεν χρειάζεται να κάνεις κάτι. Αν το Internet δεν λειτουργεί, η αιτία δεν είναι το Cave VPN.", "There is nothing to do. If the Internet does not work, Cave VPN is not the cause."},

	"nothing to undo": {"Δεν υπάρχει κάτι για αναίρεση.", "There is nothing to undo."},
	"will undo":       {"Θα αναιρεθούν:", "This will be undone:"},
	"will leave":      {"Αυτά μένουν όπως είναι, γιατί τα άλλαξε άλλο πρόγραμμα:", "This stays as it is, because another program changed it:"},
	"will not start":  {"Η σύνδεση δεν θα ξεκινήσει ξανά μόνη της.", "The connection will not start again by itself."},
	"warning":         {"Μετά από αυτό η κίνησή σου βγαίνει στο Internet χωρίς το VPN.", "After this your traffic goes to the Internet without the VPN."},
	"question":        {"Να συνεχίσω; [ν/Ο]", "Continue? [y/N]"},
	"nothing changed": {"Δεν άλλαξε τίποτα.", "Nothing was changed."},
	"done":            {"Έγινε. Ό,τι είχε βάλει το Cave VPN αφαιρέθηκε. Η προστασία ξεκινά ξανά μόνο όταν συνδεθείς εσύ.", "Done. Everything Cave VPN had put in place is gone. Protection starts again only when you connect."},
	"left alone":      {"Αυτά έμειναν όπως τα άφησε το άλλο πρόγραμμα:", "This was left the way the other program set it:"},
	"failed":          {"Δεν αναιρέθηκαν όλα.", "Not everything was undone."},

	"id sysctl-src-valid-mark": {"Μια ρύθμιση του πυρήνα που χρειάζεται η σήραγγα", "A kernel setting that the tunnel needs"},

	"kind firewall":  {"Ο κανόνας που σταματά την κίνηση έξω από το VPN", "The rule that stops traffic outside the VPN"},
	"kind interface": {"Η σήραγγα του VPN", "The VPN tunnel"},
	"kind route":     {"Οι διαδρομές προς τη σήραγγα", "The routes into the tunnel"},
	"kind rule":      {"Οι κανόνες δρομολόγησης", "The routing rules"},
	"kind dns":       {"Η ρύθμιση DNS", "The DNS setting"},
	"kind process":   {"Ένα βοηθητικό πρόγραμμα", "A helper program"},
	"kind file":      {"Η σημείωση που επαναφέρει την προστασία μετά από επανεκκίνηση", "The note that brings protection back after a restart"},
}
