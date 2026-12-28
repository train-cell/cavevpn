# P00-01 · Baseline χώρου εργασίας, toolchains και ορίων εγκατάστασης

Ημερομηνία καταγραφής: 2026-12-28.

## Απομόνωση φακέλου έργου

- Ρίζα έργου: ο τρέχων φάκελος αποθετηρίου (`cave-vpn`), πλήρως διαχωρισμένος από τον γενικό φάκελο χρήστη.
- Αμετάβλητη προδιαγραφή: `PLAN.md` (SHA-256 ελέγχεται στο `verify`).
- Αρχείο αναφοράς: `COMPETITOR_RESEARCH.el.md` (μόνο ανάγνωση).
- Καμία ενέργεια ανάπτυξης, build, δοκιμής ή συσκευασίας δεν εγγράφει εκτός του φακέλου έργου ή των ρητών προσωρινών καταλόγων δοκιμών και δεν περιλαμβάνει άλλα projects ή προσωπικά αρχεία.
- Κανένα απόλυτο path προσωπικού χρήστη δεν αποθηκεύεται σε δημόσια έγγραφα ή στο μητρώο (E00-02).

## Διαθέσιμα toolchains (μετρήσεις 2026-12-28)

| Συστατικό | Ανιχνευμένη έκδοση | Ρόλος στο project | Κατάσταση |
|---|---|---|---|
| Host OS | macOS 26.6 (build 25G72), arm64 (Apple Silicon) | Ανάπτυξη και τοπικά builds | Διαθέσιμο (δίκτυο host ανέπαφο) |
| Command Line Tools | Apple CLT SDK (χωρίς Xcode.app, χωρίς Developer ID) | Native compile Rust/Tauri/C | Διαθέσιμο· signing/notarization λείπει (D-02) |
| Rust / Cargo | `rustc 1.100.1`, `cargo 1.100.1` | `desktop-core`, `contracts`, Tauri 2 shell | Διαθέσιμο |
| Go | `go 1.27.2` (`darwin/arm64`, cross-compile `linux/amd64`, `linux/arm64`, `windows/amd64`) | `gatewayd`, `net-helper`, `cavectl`, adapters | Διαθέσιμο |
| Node.js / pnpm | `node 26.14.0`, `npm 11.21.3`, `pnpm 12.14.0` | `apps/desktop`, `apps/admin-web`, `packages/ui`, `packages/atlas` | Διαθέσιμο |
| Python | `python3 3.9.6` | `tools/task.py`, contract/registry validators, atlas builder | Διαθέσιμο (όχι runtime απαίτηση τελικού χρήστη) |
| Git | `git 2.50.1` | Τοπικό εργαλείο· κανένα commit/push χωρίς εντολή (D-03) | Διαθέσιμο |
| Container / Linux Lab | Docker CLI 29.8.2 + OrbStack Linux kernel `7.2.9` (`aarch64`) | Απομονωμένο εργαστήριο δικτύου (WireGuard πυρήνα `YES`, `nftables YES`, `IPv6=enabled`) | Διαθέσιμο |
| Headless browsers | Playwright Chromium + WebKit (τοπική cache) | Visual goldens, WCAG 2.2 AA, keyboard/zoom tests | Διαθέσιμο |
| Windows 11 x64 host/VM | Δεν υπάρχει runner (D-04 εκκρεμεί) | Πραγματική δοκιμή WFP, UAC, service lifecycle | Λείπει (`implemented_unverified`) |
| Linux x86_64 physical/VM host | Δεν υπάρχει x86_64 host runner (D-04 εκκρεμεί) | Πραγματική δοκιμή NetworkManager/systemd-resolved σε Ubuntu/Fedora | Λείπει (`implemented_unverified` για host· Docker lab διαθέσιμο) |
| macOS disposable test Mac / signed NE | Δεν υπάρχει Apple Developer Program (D-02 εκκρεμεί) | Πραγματική δοκιμή NE / PF σε αναλώσιμη macOS συσκευή | Λείπει (τοπική διαδρομή daemon+PF, χωρίς αλλαγή host) |

## Όρια εγκατάστασης και ασφάλειας

1. **Καμία μεταβολή στο δίκτυο του host**: δεν εκτελούνται `pfctl`, `networksetup`, `scutil`, `wg-quick`, αλλαγές DNS, routes, firewall ή VPN στον υπολογιστή ανάπτυξης.
2. **Απομονωμένο εργαστήριο**: όλες οι πραγματικές δικτυακές δοκιμές (WireGuard, Unbound, nftables, IPv4/IPv6, DHCP, NAT, verifier) εκτελούνται αποκλειστικά μέσα στα αναλώσιμα containers του εργαστηρίου (`tools/lab/`) αφού περάσει ο αυτόματος έλεγχος `tests/lab/host_guard.py`.
3. **Καμία μη εγκεκριμένη ενέργεια**: κανένα `git commit`, `git push`, GitHub release, αγορά ή εγκατάσταση σε προσωπική συσκευή χωρίς ρητή εντολή του ιδιοκτήτη.
