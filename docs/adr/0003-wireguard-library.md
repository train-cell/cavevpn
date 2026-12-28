# ADR-0003 · Βιβλιοθήκες WireGuard ανά πλατφόρμα (P00-08 / BE-06)

Κατάσταση: αποδεκτή. Ημερομηνία: 2026-12-28.

## Απόφαση ανά OS

| Πλατφόρμα | Επιλεγμένη υλοποίηση | Άδεια | Επίσημη πηγή | Απορριπτόμενη εναλλακτική |
|---|---|---|---|---|
| **Linux (desktop & πύλη/exit)** | Εγγενές `wireguard` kernel module (μέσω Netlink / `wg` / NetworkManager) με fallback `wireguard-go` μόνο όπου λείπει kernel support | GPL-2.0 (Linux kernel) / MIT (`wireguard-go`) | `wireguard.com/embedding/`, `networkmanager.dev` | Custom userspace crypto implementation (απαγορεύεται ρητά) |
| **Windows 11 x64** | Επίσημο `wireguard.dll` (`wireguard-nt`) μέσα από το system service `cavevpn-agent`, με αποκλειστικό ιδιοκτήτη kill switch τους WFP κανόνες του project (ADR-0004) | GPL-2.0 (ξεχωριστό DLL, δυναμική φόρτωση — έλεγχος συμβατότητας σε `THIRD_PARTY_NOTICES.md`) | `wireguard.com/embedding/`, `WireGuard/wireguard-windows` | `tunnel.dll` με `/0`: το `tunnel.dll` εγκαθιστά δυναμικό WFP blocker (`tunnel/firewall/blocker.go`) που χάνεται σε crash/stop και διαβάζει plaintext config αρχείο· αν ποτέ χρησιμοποιηθεί `tunnel.dll`, επιβάλλονται `/1` routes και απόδειξη μη αποθήκευσης plaintext κλειδιού |
| **macOS** | `wireguard-go` (v0.0.20230710+) μέσω `utun` μέσα στον τοπικό daemon (ADR-0002) | MIT | `github.com/WireGuard/wireguard-go` | `WireGuardKit` (unmaintained από Φεβ 2023, απαιτεί Xcode + Developer ID) |

## Επαλήθευση και ανοικτά σημεία

- **Πείραμα στο εργαστήριο (2026-12-28)**: Επιβεβαιώθηκε `KERNEL_WG=YES` στον OrbStack Linux 7.2.9 kernel (`ip link add wgtest type wireguard` επιτυχές).
- **Κρυπτογραφικά όρια**: Καμία τροποποίηση του WireGuard handshake (`Noise_IKpsk2`). Το preshared key (PSK) υποστηρίζεται μόνο όταν περιέχεται ήδη σε εισαγόμενο προφίλ. Καμία αναφορά σε «πλήρη μετακβαντική ασφάλεια».
- **Ανοικτό**: Πραγματική φόρτωση και runtime δοκιμή `wireguard.dll` σε Windows 11 x64 εκκρεμεί λόγω `D-04`.
