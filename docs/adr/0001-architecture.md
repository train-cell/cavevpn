# ADR-0001 · Αρχιτεκτονική, όρια εμπιστοσύνης, ροές δεδομένων και Threat Model

Κατάσταση: αποδεκτή (P00-03). Ημερομηνία: 2026-12-28.

## 1. Αρχιτεκτονική απόφαση και τέσσερα όρια εμπιστοσύνης (BE-01)

Το Cave VPN διαχωρίζει αυστηρά τέσσερα όρια εκτέλεσης ώστε αποτυχία ή παραβίαση ενός επιπέδου να μην καταργεί εγγυήσεις δικτύου ή να εκθέτει μυστικά:

| Όριο | Υλοποίηση | Δικαιώματα | Επιτρεπόμενη επικοινωνία |
|---|---|---|---|
| **Renderer (WebView / Browser)** | React + TypeScript strict + Three.js (`apps/desktop`, `apps/admin-web`) | Μη προνομιούχο, αυστηρή CSP, καμία πρόσβαση shell/sockets/secrets | Μόνο τυποποιημένα μηνύματα IPC προς `desktop-core` ή `http://localhost` για admin browser |
| **Desktop Core** | Rust (`crates/core`, Tauri 2 host) | Μη προνομιούχος χρήστης συνεδρίας | Renderer (Tauri IPC), τοπική SQLite (`profiles`/`settings`), OS secret store, `platform-agent` (named pipe / Unix socket / XPC) |
| **Platform Agent** | Rust/Go native service (`native/linux`, `native/macos`, `native/windows`) | Μόνο το ελάχιστο εγκεκριμένο δικαίωμα δικτύου ανά OS (nftables+NM / PF+utun / WFP) | `desktop-core` (ταυτοποιημένο τοπικό IPC), τοπικός Unbound resolver, OS network stack |
| **Self-hosted Gateway & Exit** | Go (`cmd/gatewayd`, `cmd/net-helper`, `cmd/cavectl`) | `gatewayd`: μη προνομιούχος χρήστης· `net-helper`: Unix socket με `SO_PEERCRED` και κλειστή λίστα ενεργειών | `gatewayd` ακούει μόνο `127.0.0.1` (admin) και tunnel IP (`/v1/self/health`). Ποτέ bind σε public/WAN. |

### Όρια αποδεκτής χρήσης (ενότητα 1)

- Το Cave VPN είναι εργαλείο ιδιωτικότητας και προστασίας οικιακού δικτύου, **όχι** πλατφόρμα επιθέσεων, απόκρυψης προέλευσης δοκιμών ή παράκαμψης πολιτικών τρίτων.
- Εξουσιοδοτημένα penetration tests ανήκουν σε ξεχωριστό απομονωμένο εργαστήριο ή VM με δικά του credentials, εγκεκριμένη διεύθυνση προέλευσης, γραπτό scope και μηδέν κοινά μυστικά με το οικιακό VPN ή τη διαχείρισή του.
- Καμία λειτουργία της βασικής έκδοσης δεν απαιτεί κεντρικό backend δημιουργού, λογαριασμό cloud, συνδρομή ή τηλεμετρία.

## 2. Διάγραμμα ροής δεδομένων (DFD)

```mermaid
flowchart LR
    subgraph Desktop["Συσκευή Πελάτη (Desktop)"]
        UI["Renderer UI (WebView / React / Three.js)\n[Μηδενικά δικαιώματα]"]
        Core["desktop-core (Rust / Tauri 2)\n[Κατάσταση, SQLite, Secret Refs]"]
        Sec["OS Secret Store\n(DPAPI / Keychain / Secret Service)"]
        Agent["platform-agent\n[Guard, WireGuard, Routes, Journal]"]
        LocalDNS["Unbound Resolver (loopback)\n[DNSSEC + RPZ + DoT]"]
    end

    subgraph HomeGW["Προαιρετική Οικιακή Πύλη (Linux)"]
        GWApi["gatewayd (127.0.0.1 admin)\n[Argon2id + CSRF + Sessions]"]
        NetH["net-helper (Unix socket + SO_PEERCRED)\n[nftables + wg + netns]"]
        GWDNS["Unbound RPZ (tunnel IP only)"]
        SelfH["/v1/self/health (tunnel IP only)"]
    end

    subgraph ExitSrv["Δικός σου Server Εξόδου (ρόλος exit / VPS)"]
        ExitWG["WireGuard UDP (μόνο ανοικτή θύρα WAN)"]
        ExitDNS["Unbound Resolver (tunnel IP only)"]
        ExitNAT["nftables NAT IPv4 + IPv6"]
    end

    UI -->|"Plaintext Typed IPC (χωρίς secrets)"| Core
    Core <-->|"Opaque Secret Handles"| Sec
    Core -->|"Authenticated Local IPC"| Agent
    Agent -->|"DNS queries (loopback)"| LocalDNS
    Agent ==>|"Κρυπτογραφημένο WireGuard UDP"| ExitWG
    Agent ==>|"Κρυπτογραφημένο WireGuard LAN UDP"| HomeGW
    GWApi -->|"Peer-cred Unix Socket"| NetH
    HomeGW ==>|"Κρυπτογραφημένο WireGuard (strict netns)"| ExitWG
    ExitWG --> ExitDNS
    ExitWG --> ExitNAT
    ExitNAT -->|"Internet (με IP εξόδου)"| Net["Internet / HTTPS Verifier (opt-in)"]
```

### Ταξινόμηση δεδομένων

1. **Plaintext λειτουργικά δεδομένα**: προφίλ, δημόσια metadata εξόδων, γεωγραφικός άτλας, προτιμήσεις, ελάχιστο διοικητικό audit (≤7 ημέρες), opt-in συγκεντρωτικά metrics (χωριστό `history.db`, κλειστό εξ ορισμού).
2. **Μυστικά (ποτέ σε SQLite/DOM/logs/QR/backups)**: ιδιωτικά κλειδιά WireGuard, preshared keys, session tokens, admin password hashes (Argon2id στον host πύλης).
3. **Κρυπτογραφημένη κίνηση δικτύου**: πακέτα WireGuard (Noise_IKpsk2, ChaCha20-Poly1305, Curve25519), upstream DNS-over-TLS (θύρα 853 με πιστοποίηση CA + hostname).
4. **Απαγορευμένα δεδομένα**: πακέτα χρηστών, SNI, DNS query logs, ιστορικό περιήγησης, hashes επισκεπτόμενων domains, peer/IP/SSID/hostname labels σε metrics.

## 3. Threat Model (Ενότητα 2)

| # | Απειλή | Επιφάνεια | Έλεγχος / Μετριασμός | Υπολειπόμενος κίνδυνος (Residual Risk) |
|---|---|---|---|---|
| T-01 | Κακόβουλο τοπικό δίκτυο με ειδικές διαδρομές DHCP (**TunnelVision**, CVE-2024-3661) | Φυσικό interface πελάτη | Αποκλεισμός βάσει interface + διεργασίας (`nftables`/`WFP`/`PF`), επιτρέπεται μόνο UDP προς το endpoint + DHCP/NDP· ανίχνευση bypass διαδρομών στο χειροκίνητο προφίλ | Στο χειροκίνητο προφίλ χωρίς strict firewall εμφανίζεται «Δεν επιβεβαιώθηκε προστασία» (όχι σιωπηλή αποδοχή). |
| T-02 | Ψεύτικο LAN με δημόσιες IP (**TunnelCrack**) | Τοπικό δίκτυο / LAN allow | Η πρόσβαση LAN περιορίζεται αυστηρά σε RFC1918/ULA ιδιωτικά εύρη και παραμένει κλειστή σε άγνωστα δίκτυα | Καμία αυτόματη εξαίρεση δημόσιων CIDR ακόμη κι αν δηλώνονται ως on-link. |
| T-03 | Κλεμμένος υπολογιστής / δεύτερος τοπικός χρήστης | Συσκευή πελάτη | Κλειδιά σε OS secret store με per-user ACL, έλεγχος peer credentials στο IPC, άμεση ανάκληση peer από πύλη που επιβιώνει rollback/reboot | Πλήρης κατάληψη OS ή φυσική πρόσβαση σε ξεκλείδωτη συνεδρία χρήστη μένει εκτός μοντέλου εμπιστοσύνης. |
| T-04 | Παραβιασμένο peer / επανάχρηση κλειδιού | Οικιακή πύλη / server εξόδου | Μοναδικά `AllowedIPs` ανά peer, peer-to-peer isolation στο `nftables`, επιβεβαίωση fingerprint και στις δύο πλευρές, 5-λεπτη λήξη εκκρεμούς εγγραφής | Παραβιασμένο ενεργό peer έχει πρόσβαση μόνο στη δική του επιτρεπόμενη πολιτική μέχρι την ανάκλησή του. |
| T-05 | Μη έμπιστη εξωτερική έξοδος | VPS / πάροχος εξόδου | Ρητή δήλωση εμπιστοσύνης στο UI, HTTPS παραμένει απαραίτητο, opt-in HTTPS IP verifier με ανίχνευση `EXIT_MISMATCH` | Ο πάροχος της εξόδου βλέπει εξερχόμενη κίνηση/IP μετά τη σήραγγα και συσχετίζει την IP με τον λογαριασμό του χρήστη. |
| T-06 | Βλάβη DNS / DNSSEC / DoT / παράκαμψη από app DoH | Resolver & εφαρμογές | Unbound με DNSSEC + DoT (επαλήθευση hostname/CA), απαγόρευση plaintext fallback, μπλοκάρισμα εξωτερικών 53/853, χωριστές caches ανά προφίλ | Ιδιωτικό DoH μέσα από HTTPS εφαρμογής (browser) μπορεί να παρακάμψει DNS φίλτρο· δηλώνεται ρητά χωρίς TLS MITM. |
| T-07 | Διακοπή σήραγγας / απώλεια ρεύματος σε αλλαγή πολιτικής | Πελάτης & πύλη | Σειρά ασφαλείας `GUARDED -> TUNNELING -> VERIFYING -> COMMITTING`, durable journal, ανεξάρτητος watchdog 60 s, `BLOCKED` μόνο με τεκμήριο, αυστηρό Linux netns χωρίς WAN route | Σε OS χωρίς επαληθευμένο strict guard (π.χ. macOS χωρίς δοκιμασμένο host), η δυνατότητα δηλώνεται μερική. |
| T-08 | Κακόβουλη ενημέρωση / downgrade | Updater & λίστες φίλτρων | Χωριστό Ed25519 signing key, έλεγχος μονοτονικής έκδοσης, διατήρηση προηγούμενης έγκυρης λίστας/πακέτου, ποτέ διακοπή ενεργής σύνδεσης | Μέχρι να οριστεί αυτό το κλειδί, ο online updater μένει κλειστός στο τελικό πακέτο. |
| T-09 | Διαρροή δεδομένων από logs / metrics / backups / crash dumps | Παρατηρησιμότητα | Allowlist πεδίων και κλειστών labels, απαγόρευση query logs, αποκλεισμός secrets από backups/exports, αυτοματοποιημένος έλεγχος canary (T10/E10-05) | Φυσική ασφαλής διαγραφή blocks σε SSD δεν υπόσχεται. |
| T-10 | Εκμετάλλευση admin API / CSRF / SSRF / command injection | `gatewayd` & `net-helper` | Loopback-only bind, Host/Origin check, CSRF token, Argon2id, HttpOnly/SameSite/Secure cookies, `If-Match` revision locking, μηδέν raw shell/nft scripts | Απομακρυσμένη διαχείριση απαιτεί SSH tunnel με επιβεβαιωμένο host key. |

## 4. Εκτός μοντέλου εμπιστοσύνης

- Πλήρης κατάληψη του λειτουργικού συστήματος ή του kernel στον πελάτη ή στην πύλη.
- Παρατήρηση από τον οικιακό ISP του άκρου της σήραγγας, της ώρας και του συνολικού όγκου κίνησης.
- Ταυτοποίηση χρηστών μέσω λογαριασμών ιστοσελίδων, cookies, browser fingerprinting ή GPS εφαρμογών.
- Ανωνυμία υψηλού κινδύνου ή προστασία έναντι κρατικών αντιπάλων.
