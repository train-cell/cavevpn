# ADR-0002 · Διαδρομή macOS (P00-08 / BE-06)

Κατάσταση: αποδεκτή για την παρούσα εκτέλεση, ανοικτή απόφαση. Ημερομηνία: 2026-12-28.

## Πλαίσιο και έλεγχος περιβάλλοντος

Η προδιαγραφή (BE-06) ορίζει δύο επιτρεπόμενες διαδρομές στο macOS:
1. **Με Apple Developer Program**: `NEPacketTunnelProvider` ως System Extension, Developer ID signing & notarization (Apple TN3134). Το `WireGuardKit` (`github.com/WireGuard/wireguard-apple`, τελευταίο mirror commit Φεβρουάριος 2023) θα απαιτούσε έλεγχο build στο τρέχον Xcode ή απευθείας ενσωμάτωση `wireguard-go`.
2. **Χωρίς Apple Developer Program**: προνομιούχος τοπικός daemon με `utun`, `wireguard-go` και κανόνες PF σε ιδιόκτητο anchor (`cavevpn`).

Κατά τον έλεγχο P00-01 στο μηχάνημα αναφοράς (macOS 26.6 arm64): υπάρχει μόνο Apple CommandLineTools, χωρίς `Xcode.app` και χωρίς πιστοποιητικό Developer ID.

## Απόφαση

Υλοποιούμε τη **δεύτερη διαδρομή (daemon + `utun` + `wireguard-go` + PF anchor `cavevpn`)** πίσω από την κοινή σύμβαση adapter (`BE-06`), ώστε μελλοντική μετάβαση σε Network Extension να μην τροποποιεί `desktop-core` ή UI.

- **Απορριπτόμενη εναλλακτική για τώρα**: `NEPacketTunnelProvider` System Extension — αδύνατο build/sign/runtime χωρίς Apple Developer Program και Xcode. Μένει ρητά **ανοικτή και μη δοκιμασμένη**.
- **Αναφορά δυνατοτήτων**: Το `MacAdapter` δηλώνει `Protection = Partial` μέχρι πραγματική επαλήθευση σε αναλώσιμο macOS test περιβάλλον (sleep/wake, ανάκληση, τερματισμός daemon).
- **Όριο διανομής**: Καμία δημόσια διανομή macOS DMG/app χωρίς Developer ID & notarization.
- **Ανοικτό πείραμα**: Εκτέλεση πραγματικού `utun`+`pfctl` σε αναλώσιμη macOS VM ή ξεχωριστό δοκιμαστικό Mac (απαγορεύεται αλλαγή στον host ανάπτυξης).
