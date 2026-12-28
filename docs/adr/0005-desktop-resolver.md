# ADR-0005 · Ενιαίος resolver του desktop και της πύλης (P00-08 / Ενότητα 5 / BE-07)

Κατάσταση: αποδεκτή. Ημερομηνία: 2026-12-28.

## Απόφαση

Χρησιμοποιούμε **Unbound** (NLnet Labs, άδεια BSD-3-Clause) ως ενιαία μηχανή DNS σε desktop (`platform-agent` μη προνομιούχα θυγατρική διεργασία), οικιακή πύλη (`gatewayd`) και server εξόδου (`exit`), με:
- **Loopback-only** bind στο desktop (`127.0.0.1` + `::1`, ελεγχόμενη θύρα χωρίς σύγκρουση με υπάρχουσα υπηρεσία — E06-01) και **tunnel-IP-only** bind σε πύλη/έξοδο.
- **DNSSEC validation** (`auto-trust-anchor-file` / root trust anchor, `val-permissive-mode: no`).
- **RPZ (Response Policy Zones)** μέσω `module-config: "respip validator iterator"` και ξεχωριστών `rpz:` zones ανά ενεργή κατηγορία (`malware`, `phishing`, `trackers`, `ads`, `personal`), ώστε το `malware` να μην παρακάμπτεται ποτέ από προσωρινή εξαίρεση `ads`.
- **DNS-over-TLS (DoT)** (`forward-tls-upstream: yes`, `tls-cert-bundle`, ρητό `#hostname` για επαλήθευση SNI/πιστοποιητικού). **Μηδέν plaintext UDP/TCP 53 fallback**.
- **Απομόνωση cache**: ξεχωριστό instance/runtime directory ανά πολιτική εξόδου (`local-filter`, `home-gateway`, `gateway-exit`) ώστε να μην διαρρέει cache μεταξύ προφίλ (E06-03).
- **Ιδιωτικότητα**: `log-queries: no`, `log-replies: no`, `verbosity: 0`, `statistics-cumulative: yes` (μόνο συγκεντρωτικοί μετρητές).

## Απορριπτόμενες εναλλακτικές

- **System resolver (systemd-resolved / Windows DNS Client / mDNSResponder) χωρίς Unbound**: δεν υποστηρίζει ομοιόμορφα RPZ + deterministic category precedence + αυστηρό DoT χωρίς plaintext fallback και στα 3 OS.
- **dnsmasq**: δεν παρέχει πλήρες native DNS-over-TLS upstream validation και RPZ semantics ισοδύναμες του Unbound.

## Αξιολόγηση συσκευασίας ανά OS

- **Linux**: Πακέτο συστήματος `unbound` ή bundled binary — επαληθευμένο στο εργαστήριο (Alpine/Debian/Fedora).
- **macOS / Windows**: Συσκευασία επίσημου Unbound binary (BSD-3-Clause) ως sidecar υπό το `platform-agent` με verified SHA-256· Windows runtime εκκρεμεί `D-04`.
