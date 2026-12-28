# Τηλεμετρία, Ιδιωτικότητα και Συμβόλαιο Μετρικών (`docs/telemetry.md` · Ενότητα 7)

Το Cave VPN λειτουργεί 100% χωρίς κεντρικό συλλέκτη, SaaS analytics, crash uploads ή κλήσεις προς τον δημιουργό.

## 1. Τρία ανεξάρτητα επίπεδα

| Επίπεδο | Προεπιλογή | Αποθήκευση & Διατήρηση |
|---|---|---|
| Τρέχουσα κατάσταση | **Ενεργό** | Μόνο στη RAM· μηδενίζεται στη λήξη συνεδρίας. |
| Τοπικό ιστορικό | **Ανενεργό (opt-in)** | Ξεχωριστή βάση `history.db` (όριο 32 MiB)· ανά λεπτό για 24 ώρες, ανά ώρα για 7 ημέρες, αυτόματη διαγραφή. |
| Διαγνωστικά | **Μόνο με ενέργεια χρήστη** | Επιτρεπόμενοι κωδικοί στη RAM για έως 10 λεπτά, προεπισκόπηση πριν από τοπική αποθήκευση, μηδέν αυτόματη αποστολή. |

Ξεχωριστό από αυτά είναι το ελάχιστο διοικητικό audit (ώρα UTC, τύπος ενέργειας, ρόλος, αποτέλεσμα, αναθεώρηση· ≤7 ημέρες· χωρίς diff, κλειδιά, domains ή στοιχεία περιήγησης).

## 2. Κλειστό λεξικό 16 μετρικών & allowlist ετικετών

Επιτρεπόμενα ονόματα (`internal/metrics/metrics.go` & `packages/contracts/v1/metric.schema.json`):
`vpn_tunnel_up`, `vpn_handshake_age_seconds`, `vpn_transfer_bytes_total`, `vpn_connect_duration_seconds`, `vpn_reconnects_total`, `vpn_probe_duration_seconds`, `vpn_probe_failures_total`, `vpn_dns_queries_total`, `vpn_dns_blocked_total`, `vpn_dns_lookup_duration_seconds`, `vpn_firewall_drops_total`, `vpn_protection_check`, `vpn_policy_rollbacks_total`, `vpn_filter_age_seconds`, `vpn_process_cpu_seconds_total`, `vpn_memory_bytes`.

Επιτρεπόμενες ετικέτες (κλειστά σύνολα μόνο):
- `direction`: `rx` | `tx`
- `leg`: `local` | `exit`
- `family`: `v4` | `v6`
- `outcome`: `ok` | `error` | `timeout`

**Απαγορεύονται αυστηρά** σε labels, logs και exports: peer ID, IP, URL, domain name, SSID, BSSID, MAC, hostname, όνομα εφαρμογής, file paths, public/private keys, raw error strings.

## 3. Υπολογισμοί και όρια

- **Mbps**: `8 × Δbytes / Δseconds / 1_000_000` με μονοτονικό ρολόι. Reset counter (`cur < prev`) παράγει κενό δείγμα (E10-02).
- **Ποσοστό DNS αποκλεισμών**: μόνο με συμβατούς μετρητές, ίδια περίοδο και `queries > 0` (E10-04).
- **Histograms**: συγχώνευση buckets πριν τον υπολογισμό p50/p95, με εμφάνιση πλήθους δειγμάτων.
- **Χρόνος**: αποθήκευση σε UTC, προβολή στην τοπική ζώνη (E10-03).

## 4. Συνθετικό παράδειγμα ασφαλούς export

```json
{
  "schemaVersion": 1,
  "historyOptIn": false,
  "sampleCount": 1,
  "samples": [
    {
      "name": "vpn_transfer_bytes_total",
      "value": 1048576,
      "unit": "bytes",
      "labels": {"direction": "rx", "leg": "exit", "family": "v4"},
      "atUtc": "2026-12-28T12:00:00Z"
    }
  ]
}
```

## 5. Επαλήθευση ιδιωτικότητας (T10 / E10-05)

Η δοκιμή `internal/metrics/metrics_test.go::TestPrivacyAllowlistCanariesResetGapAndHistogramMerge` εισάγει συνθετικά canaries (`CANARY_PEER_9981`, `canary-secret-site.test`, `203.0.113.77`, `CANARY_HOME_WIFI`, `CANARY_RAW_ERR`) και αποδεικνύει απόρριψη πριν την αποθήκευση και πλήρη απουσία από κάθε export.

## 6. Πλήρης κατάλογος επιτρεπόμενων outbound προορισμών (T10 / P10-06)

Χωρίς ρητή ενέργεια χρήστη, το desktop και η πύλη κάνουν **μηδέν** εξωτερικές κλήσεις.

| Προορισμός | Πότε ενεργοποιείται | Τι στέλνεται | Αιτιολόγηση |
|---|---|---|---|
| `127.0.0.1` / `::1` (IPC, `gatewayd`, Unbound) | Πάντα τοπικά | Εντολές ελέγχου & snapshots | Τοπική λειτουργία εφαρμογής/πύλης |
| Επιλεγμένο WireGuard endpoint (`UDP`) | Μόνο όταν ο χρήστης συνδέεται | Κρυπτογραφημένα WireGuard πακέτα | Μεταφορά σήραγγας VPN |
| Επιλεγμένος DoT resolver (`dns.quad9.net:853`, `dns.mullvad.net:853`, `1.1.1.1:853`) | Μόνο όταν ενεργοποιηθούν τοπικά φίλτρα ή επιλεγεί πάροχος | Κρυπτογραφημένα DNS-over-TLS ερωτήματα | Επίλυση DNS με επικύρωση TLS |
| Επιτρεπόμενες πηγές λιστών φίλτρων (`HTTPS`) | Μόνο σε ρητή/προγραμματισμένη ενημέρωση λιστών | HTTP GET χωρίς αναγνωριστικά/cookies | Ανανέωση λιστών αποκλεισμού (`E06-05`) |
| Προαιρετικός Verifier (`HTTPS`) | **Μόνο με ρητό opt-in χρήστη** (`verify.run`) | Ελάχιστο HTTPS GET χωρίς redirects (`E12-06`) | Επαλήθευση παρατηρούμενης εξόδου IPv4/IPv6 |
| Προαιρετικός Updater (`HTTPS`) | Μόνο με ρητή επιλογή ελέγχου ενημερώσεων | Ελάχιστο GET signed manifest (`E10-07`) | Έλεγχος υπογεγραμμένης νέας έκδοσης |
| Τηλεμετρία / Crash uploads / Maps CDN / Google Fonts | **ΠΟΤΕ (0 κλήσεις)** | Τίποτα | Πλήρης offline-first ιδιωτικότητα (`E00-04`) |
