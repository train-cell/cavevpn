package rescue

// Greek first, English second.
var words = map[string][2]string{
	"agent running": {"Η υπηρεσία του Cave VPN λειτουργεί.", "The Cave VPN service is running."},
	"agent silent":  {"Η υπηρεσία του Cave VPN υπάρχει, αλλά δεν απαντά.", "The Cave VPN service is there, but it does not answer."},
	"agent absent":  {"Η υπηρεσία του Cave VPN δεν λειτουργεί.", "The Cave VPN service is not running."},

	"not confirmed": {"Δεν μπορώ να επιβεβαιώσω την τρέχουσα προστασία.", "I cannot confirm the current protection."},
	"exit active":   {"Έξοδος: %s", "Exit: %s"},
	"exit wanted":   {"Έξοδος που ζητήθηκε: %s", "Requested exit: %s"},
	"operation":     {"Ενέργεια: %s · %s · %s (%s)", "Operation: %s · %s · %s (%s)"},

	"stopped":       {"Το Cave VPN σταματά την κίνηση που δεν περνά από το VPN.", "Cave VPN stops traffic that does not go through the VPN."},
	"not stopped":   {"Το Cave VPN δεν σταματά καμία κίνηση.", "Cave VPN does not stop any traffic."},
	"there":         {"Το Cave VPN έχει βάλει σε αυτόν τον υπολογιστή:", "Cave VPN put this on the computer:"},
	"nothing there": {"Το Cave VPN δεν έχει αλλάξει τίποτα σε αυτόν τον υπολογιστή.", "Cave VPN has changed nothing on this computer."},
	"changed":       {"Αυτά τα άλλαξε άλλο πρόγραμμα:", "Another program changed these:"},
	"cannot look":   {"Το σύστημα δεν απάντησε, οπότε δεν είναι γνωστό τι ισχύει.", "The system did not answer, so nobody can say what is in place."},
	"rights":        {"Χρειάζονται δικαιώματα διαχειριστή. Τρέξε: %s", "This needs administrator rights. Run: %s"},
	"held":          {"Η υπηρεσία κρατά το δίκτυο και δεν απαντά. Σταμάτησέ τη με: %s\nΜετά τρέξε ξανά: %s", "The service holds the network and does not answer. Stop it with: %s\nThen run again: %s"},

	"dns version":  {"Πρόγραμμα DNS: Unbound %s.", "DNS program: Unbound %s."},
	"dns bundled":  {"Χρησιμοποιείται το Unbound που συνοδεύει το Cave VPN.", "The Unbound that comes with Cave VPN is used."},
	"dns system":   {"Χρησιμοποιείται το Unbound του συστήματος.", "The Unbound of the system is used."},
	"dns checking": {"Δεν έχει απαντήσει ακόμη ποια έκδοση είναι.", "It has not said yet which version it is."},
	"dns broken":   {"Δεν λειτουργεί, οπότε δεν λειτουργούν ούτε τα τοπικά φίλτρα. Εγκατάστησέ το ξανά.", "It does not work, so local filters do not work either. Install it again."},
	"dns none":     {"Λείπει το πρόγραμμα DNS Unbound, οπότε δεν λειτουργούν τα τοπικά φίλτρα.", "The DNS program Unbound is missing, so local filters do not work."},
	"dns running":  {"Λειτουργεί τώρα.", "It is running now."},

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
