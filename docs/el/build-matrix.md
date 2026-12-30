# Τι χτίζεται, πού και με ποια εργαλεία

English: [docs/build-matrix.md](../build-matrix.md)

Τελευταίος έλεγχος: 2026-12-29, σε macOS 26.6 arm64 με OrbStack (πυρήνας Linux 7.2.9).

Ένα επιτυχημένο build δεν σημαίνει ότι το πρόγραμμα δουλεύει σε εκείνο το λειτουργικό. Τι έχει τρέξει στην πράξη γράφεται στο [adapter-conformance.md](adapter-conformance.md).

## Στόχοι

Ο πίνακας αφορά την εφαρμογή desktop και την υπηρεσία της. Τι χρειάζεται μια πύλη ή ένας server εξόδου γράφουν ο [οδηγός της πύλης](gateway.md) και ο [οδηγός της εξόδου](exit.md).

| Στόχος | Εκδόσεις | Χτίζεται από εδώ | Έχει τρέξει | Τι χρειάζεται ακόμη |
|---|---|---|---|---|
| Linux x86_64 | Ubuntu 22.04 και νεότερο, Debian 12 και νεότερο, Fedora 44 | Όλα, με εξομοίωση. Τα χτίζει και τα δοκιμάζει και ένα μηχάνημα του GitHub | Τα εργαστήρια του δικτύου, της υπηρεσίας και της πύλης του σπιτιού, και τα πακέτα σε Ubuntu 24.04 και Fedora 44: εγκατάσταση, σύνδεση, ενημέρωση, επιστροφή, αφαίρεση | Υπολογιστής με πραγματική οθόνη, Wi-Fi και αναστολή |
| Linux arm64 | Ubuntu 22.04 και νεότερο, Debian 12 και νεότερο, Fedora 44 | Όλα | Τα πακέτα σε Ubuntu 24.04 και Fedora 44, στο εργαστήριο: εγκατάσταση, σύνδεση από το παράθυρο, ενημέρωση, επιστροφή, αφαίρεση | Υπολογιστής με πραγματική οθόνη, Wi-Fi και αναστολή |
| macOS arm64 | 14 και νεότερο | Όλα, χωρίς υπογραφή | Η εγκατάσταση, η υπηρεσία και η σήραγγά της, σε εικονικά Mac του GitHub με macOS 26 και macOS 15. Το macOS 14 δεν έχει δοκιμαστεί ποτέ. [Τι δεν έχει δοκιμαστεί εκεί](verify.md#τι-δεν-δείχνουν-αυτοί-οι-έλεγχοι) | Mac για δοκιμές, λογαριασμός Apple Developer για υπογραφή |
| macOS x86_64 | 14 και νεότερο | Όλα, χωρίς υπογραφή | Η εγκατάσταση, η υπηρεσία και η σήραγγά της, σε Mac του GitHub με Intel | Mac με Intel για δοκιμές, λογαριασμός Apple Developer για υπογραφή |
| Windows x64 | 11 | Τα προγράμματα Go. Το παράθυρο και το πρόγραμμα εγκατάστασης χρειάζονται Windows και τα χτίζει ένα μηχάνημα του GitHub. | Η εγκατάσταση μαζί με το παράθυρο, η φραγή και η σήραγγα, σε Windows Server 2025 του GitHub. Τίποτα σε Windows 11 | Windows 11 x64, πιστοποιητικό υπογραφής, το `wireguard.dll` |

Εικονική μηχανή με Windows ARM64 βοηθά στην ανάπτυξη, αλλά δεν αποδεικνύει τίποτα για το x64. Android και iOS δεν ανήκουν στην πρώτη έκδοση.

Έλεγχος του κώδικα Go για όλους τους στόχους:

```sh
for os in linux darwin windows; do GOOS=$os CGO_ENABLED=0 go vet ./...; done
```

## Ελάχιστες απαιτήσεις στον υπολογιστή του χρήστη

| Λειτουργικό | Απαίτηση | Αν λείπει |
|---|---|---|
| Linux | Πυρήνας με WireGuard και nftables | Η σύνδεση δεν ξεκινά και εμφανίζεται η αιτία |
| Linux | systemd-resolved, ή NetworkManager που διαχειρίζεται το DNS | Το DNS εμφανίζεται μη διαθέσιμο. Το Cave VPN δεν αλλάζει ποτέ το `/etc/resolv.conf`. |
| Linux | Ο λογαριασμός `cavevpn-dns` | Χωρίς κράτηση μέχρι τον έλεγχο και χωρίς τοπικά φίλτρα |
| Linux | Η υπηρεσία `cavevpn-guard` ενεργή | Χωρίς αυστηρή λειτουργία |
| macOS | Το τυπικό `/etc/pf.conf` | Η σύνδεση δεν ξεκινά |
| macOS | Ο λογαριασμός `_cavevpndns`, που τον φτιάχνει η εγκατάσταση | Χωρίς κράτηση μέχρι τον έλεγχο και χωρίς τοπικά φίλτρα |
| Windows | Το υπογεγραμμένο `wireguard.dll` δίπλα στην υπηρεσία | Η σύνδεση δεν ξεκινά |
| Windows | Κανένας κανόνας ονομάτων από τη Group Policy | Η σύνδεση δεν ξεκινά |

## Εργαλεία

Οι ακριβείς εκδόσεις και τα hashes βρίσκονται στα `go.sum`, `Cargo.lock` και `pnpm-lock.yaml`.

| Εργαλείο | Έκδοση | Άδεια |
|---|---|---|
| Go | 1.27.2 | BSD-3-Clause |
| Rust | 1.100.1 | MIT ή Apache-2.0 |
| Node.js, pnpm | 26.14 (22 στο CI), 12.14 | MIT |
| TypeScript, React, Vite, Three.js | 5.8, 19.3, 6.4, 0.172 | Apache-2.0 η TypeScript, MIT οι άλλες |

Βιβλιοθήκες των adapters:

| Βιβλιοθήκη | Χρήση | Άδεια |
|---|---|---|
| `golang.zx2c4.com/wireguard` και `wgctrl` | WireGuard στο macOS, ρύθμισή του στο Linux | MIT |
| `golang.zx2c4.com/wireguard/windows` | Οδηγός WireGuard και ρυθμίσεις δικτύου στα Windows | MIT |
| `github.com/google/nftables` | Φραγή στο Linux | Apache-2.0 |
| `github.com/vishvananda/netlink`, `github.com/mdlayher/netlink`, `genetlink` | Διαδρομές και συμβάντα στο Linux | Apache-2.0, MIT |
| `github.com/godbus/dbus` | systemd-resolved και NetworkManager | BSD-2-Clause |
| `github.com/tailscale/wf` | Φραγή στα Windows | BSD-3-Clause |
| `github.com/Microsoft/go-winio` | Named pipe στα Windows | MIT |
| `go4.org/netipx` | Σύνολα διευθύνσεων | BSD-3-Clause |
