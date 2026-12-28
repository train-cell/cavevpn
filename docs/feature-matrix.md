# Feature Matrix · Αντιστοίχιση 31 υπηρεσιών και 10 εργαλείων υποδομής (P00-05)

Ημερομηνία ελέγχου: 2026-12-28. Μηχαναγνώσιμο αντίστοιχο: `features.json`.
Κάθε τεκμηριωμένο παράδειγμα της ενότητας 17 αντιστοιχίζεται σε feature ID, πλατφόρμες, προαπαιτούμενα υποδομής/κόστους, επίπτωση ιδιωτικότητας, δοκιμή, στάδιο και γνωστή απόκλιση. Όπου λείπουν στοιχεία γράφεται «άγνωστο». Καμία λειτουργία δεν εμφανίζεται ως ολοκληρωμένη χωρίς δοκιμή.

## 1. Τριάντα μία υπηρεσίες VPN (Ενότητα 17.2)

| # | Πηγή | Feature ID | Πλατφόρμες | Προαπαιτούμενα / Κόστος | Επίπτωση ιδιωτικότητας | Δοκιμές | Στάδιο | Γνωστή απόκλιση / Όριο |
|---|---|---|---|---|---|---|---|---|
| 01 | NordVPN | `F-GLOBE-SEARCH` | Win/Mac/Linux | 0€ τοπικά· εξωτερική έξοδος με κόστος χρήστη | Μηδέν εξωτερικό map/geo traffic | T13, T14, E03 | M3 | Τοπική πύλη + μία εξωτερική έξοδος ≠ δύο ανεξάρτητοι απομακρυσμένοι κόμβοι |
| 02 | McAfee Secure VPN | `F-ONECLICK-AUTO` | Win/Mac/Linux | 0€ τοπικά | Χωρίς κεντρικό λογαριασμό/τηλεμετρία | T18, E11-03 | M5 | Αυτόματη ενεργοποίηση μόνο με ρητή συναίνεση· lockdown χωριστή ρύθμιση OS |
| 03 | Surfshark | `F-PAUSE-PREVIEW` | Win/Mac/Linux | 0€ τοπικά | Καμία σιωπηρή άρση αυστηρού αποκλεισμού | T18, E11-01 | M5 | Παύση 5/15/30 λεπτών μόνο σε συμβατή χειροκίνητη λειτουργία· split-app μόνο όπου υποστηρίζεται |
| 04 | ExpressVPN | `F-GROUPS-RAM` | Linux GW + Desktop | Linux host/VM για πύλη | RAM-first μετρητές συνεδρίας· ιστορικό opt-in | T10, P11-03 | M4/M5 | Δεν ισοδυναμεί με diskless/RAM-only server υλικού |
| 05 | Proton VPN | `F-PROFILES-OPEN` | Win/Mac/Linux | 0€ τοπικά | Ανοικτός κώδικας, ελεγχόμενα tests | T04, T05, T07 | M1/M3 | Ανεξάρτητος έλεγχος ασφάλειας: «άγνωστο» (δεν έχει γίνει τρίτος έλεγχος) |
| 06 | Mullvad | `F-TRUTHFUL-STATE` | Win/Mac/Linux | 0€ τοπικά | Διαχωρισμός τοπικών τεκμηρίων vs εξωτερικής IP | T05, T11, E05 | M1/M2 | Η δηλωμένη χώρα δεν αποδεικνύει φυσική παρουσία |
| 07 | IVPN | `F-ANTITRACKER-PAUSE` | Win/Mac/Linux | 0€ τοπικά | Τοπικό RPZ χωρίς query logs | T07, E06, E11-01 | M1/M5 | Multi-hop μόνο ως οικιακή πύλη + εξωτερική έξοδος |
| 08 | Windscribe | `F-DNS-EXPLAIN-MTU` | Win/Mac/Linux | 0€ τοπικά | Τοπική διάγνωση χωρίς εξωτερικό lookup | T07, E06, E09-05 | M1/M3 | Δεν υποστηρίζει αυθαίρετα user hooks |
| 09 | Private Internet Access | `F-KILLSWITCH-MODES` | Win/Mac/Linux | 0€ τοπικά | Διακριτό χειροκίνητο vs αυστηρό | T05, T06, T20 | M1/M4 | Εισερχόμενο port forwarding εκτός προεπιλογής |
| 10 | CyberGhost (macOS) | `F-NET-RULES-PREVIEW` | Win/Mac/Linux | 0€ τοπικά | Προεπισκόπηση ασυμβατοτήτων πριν εφαρμογή | T18, E11-02 | M5 | Χωρίς σιωπηλή παράκαμψη captive portal |
| 11 | TunnelBear | `F-SMART-RECOMMEND` | Win/Mac/Linux | 0€ τοπικά | Κατάταξη μόνο από εξουσιοδοτημένους κόμβους | T15, P09-05 | M4 | Χωρίς μετρήσεις εμφανίζει «Χωρίς μέτρηση», ποτέ 0 ms |
| 12 | hide.me (Windows) | `F-ONBOARD-COMPAT` | Win/Mac/Linux | 0€ τοπικά | Χωρίς λογαριασμό/συνδρομή | P02-04, E02 | M3 | Windows runtime επαλήθευση εκκρεμεί (D-04) |
| 13 | Mozilla VPN | `F-SCOPE-AWARENESS` | Win/Mac/Linux | 0€ τοπικά | Δηλώνει όρια browser DoH χωρίς TLS MITM | E06-06 | M1/M3 | Per-site browser extension μένει στο `ROADMAP.md` |
| 14 | Norton VPN | `F-SCOPED-LAN-LEASE` | Win/Mac/Linux + GW | 0€ τοπικά | Εξαιρέσεις LAN μόνο RFC1918 με λήξη | T08, E06-04 | M1/M4 | DNS filtering ≠ αφαίρεση στοιχείων σελίδας |
| 15 | Bitdefender VPN | `F-EXCEPTION-IMPACT` | Win/Mac/Linux | 0€ τοπικά | Ορατή προειδοποίηση μείωσης κάλυψης | UI-09, E06-04 | M3 | Εξαίρεση ads δεν παρακάμπτει ποτέ malware |
| 16 | AdGuard VPN | `F-DOT-CATALOG` | Win/Mac/Linux | 0€ τοπικά | Ρητή επιλογή παρόχου DoT πριν ενεργοποίηση | T07, E06-02 | M1/M3 | Γράφει ποιος βλέπει τα ερωτήματα DNS |
| 17 | Brave Firewall + VPN | `F-DEVICE-COVERAGE` | Win/Mac/Linux | 0€ τοπικά | Διακρίνει κάλυψη συσκευής vs browser | E06-06, UI-06 | M3 | Χωρίς υποσχέσεις προστασίας εφαρμογών εκτός tunnel |
| 18 | Cloudflare WARP | `F-LOCAL-FILTERS-ONLY` | Win/Mac/Linux | 0€ τοπικά | Μόνιμη ένδειξη «Φίλτρα ενεργά · VPN κλειστό» | UI-06, T07 | M1/M3 | Δεν αλλάζει δημόσια IP και δεν κρυπτογραφεί γενική κίνηση |
| 19 | PureVPN | `F-BROWSER-DIAG` | Win/Mac/Linux | 0€ τοπικά | Καμία κλήση σε τρίτες υπηρεσίες χωρίς συναίνεση | E06-06, P12-01 | M6 | WebRTC fixture έλεγχος μένει στο `ROADMAP.md` για UI πρώτης έκδοσης |
| 20 | Kaspersky VPN | `F-MOVIE-STABILITY` | Win/Mac/Linux | 0€ τοπικά | Σταθερή έξοδος χωρίς χαλάρωση ασφάλειας | T12, E11-04, E12-01 | M5 | Δεν παρακάμπτει DRM ή γεωγραφικούς περιορισμούς streaming |
| 21 | Hotspot Shield | `F-PREFERRED-EXIT` | Win/Mac/Linux | 0€ τοπικά | Ρητή επιλογή, όχι υποχρεωτικό ιστορικό | E04-06, T15 | M3/M4 | Ασφαλής αποτυχία αντί σιωπηλής αλλαγής χώρας |
| 22 | IPVanish | `F-ENROLL-PUBLIC-PACK` | Desktop + GW | 0€ τοπικά | Μόνο δημόσια στοιχεία + fingerprint· ποτέ ιδιωτικό κλειδί | T02, E08-02 | M2/M3 | Δεν ανοίγει αυτόματα εξωτερικά URLs |
| 23 | Astrill | `F-PLATFORM-MATRIX` | Win/Mac/Linux | 0€ τοπικά | Διαφανής δήλωση ανά OS | P00-04, P07-01 | M0/M4 | Αποφεύγει παραπλανητικό domain-to-CDN-IP split |
| 24 | PrivateVPN | `F-OS-RECOVERY-DOCS` | Win/Mac/Linux | 0€ τοπικά | Οδηγίες ανά OS & offline recovery | P13-05, E13-03 | M6 | Τεκμηριώνει τι μένει μπλοκαρισμένο στη σκόπιμη αποσύνδεση |
| 25 | VyprVPN | `F-ADAPTER-CONTRACT` | Win/Mac/Linux | 0€ τοπικά | Ενιαίο συμβόλαιο DNS/IPv6 για όλους τους adapters | P07-01, T04 | M1/M4 | OpenVPN adapter στο `ROADMAP.md` |
| 26 | AirVPN | `F-USER-EXITS-HEALTH` | Win/Mac/Linux | Εξωτερική έξοδος χρήστη | Ζωντανή κατάσταση μόνο για δικούς του κόμβους | T11, E03-06 | M3/M4 | Δεν προβάλλει server load χωρίς πραγματική πηγή |
| 27 | RiseupVPN | `F-NO-ACCOUNT` | Win/Mac/Linux | 0€ τοπικά | Μηδέν λογαριασμοί, μηδέν κεντρικός server | T16, E00-05 | M0/M6 | Ο χρήστης ελέγχει τις δικές του εγγραφές |
| 28 | PrivadoVPN Control Tower | `F-ISOLATED-DNS-CACHE` | Linux GW | Linux host/VM για πύλη | Χωριστές DNS caches & Unbound instances ανά πολιτική | T03, E06-03 | M1/M4 | Δεν εξάγονται query logs |
| 29 | Avast SecureLine | `F-UNTRUSTED-WIFI` | Win/Mac/Linux | 0€ τοπικά | Δεν εμπιστεύεται μόνο το SSID | T18, E11-03 | M5 | Αυτόματη ενεργοποίηση μόνο opt-in |
| 30 | VPN Unlimited | `F-LOCAL-FAVORITES` | Win/Mac/Linux | 0€ τοπικά | Τοπική αποθήκευση μόνο· μηδέν cloud sync | UI-04, P03-05 | M3 | Πρόσφατες επιλογές μόνο στη RAM της συνεδρίας |
| 31 | F-Secure VPN | `F-LOCAL-REVOKE` | Desktop + GW | 0€ τοπικά | Άμεση ανάκληση που επιβιώνει reboot/rollback | T02, E08-03 | M2 | Χωρίς απομακρυσμένο λογαριασμό |

## 2. Δέκα τεχνικά σημεία αναφοράς (Ενότητα 17.3)

| # | Εργαλείο | Feature ID | Ρόλος στο Cave VPN | Προαπαιτούμενα / Κόστος | Δοκιμές | Στάδιο | Γνωστή απόκλιση |
|---|---|---|---|---|---|---|---|
| 01 | WireGuard | `T-WIREGUARD` | Πρώτο και κύριο πρωτόκολλο (kernel Linux, wireguard-go, wireguard-nt) | 0€ | T01–T06, T19, T20 | M1 | Χωρίς αυτοσχέδια κρυπτογραφία· PSK μόνο αν υπάρχει ήδη στο εισαγόμενο προφίλ |
| 02 | OpenVPN CE | `T-OPENVPN` | Μελλοντικός δεύτερος adapter πάνω στη σύμβαση BE-06 | 0€ (άδεια GPL-2.0 να ελεγχθεί) | — | ROADMAP | Εκτός πρώτης έκδοσης |
| 03 | PiVPN | `T-GW-SETUP` | Έμπνευση για γρήγορο `cavectl setup` από καθαρό Linux host | Linux host/VM | T01, T16 | M2/M4 | Χωρίς διαδραστικά shell scripts που τροποποιούν ξένους κανόνες |
| 04 | wg-easy | `T-ENROLL-EXPIRY` | Εγγραφή με δημόσιο κλειδί πελάτη, λήξη 5 λ. και ανάκληση | Linux GW | T02, E08-01..03 | M2 | Ποτέ επιστροφή ιδιωτικού κλειδιού από πύλη |
| 05 | Amnezia Self-hosted | `T-EXIT-ROLE-IMPORT` | Ρόλος `exit` σε VPS χρήστη + ασφαλής εισαγωγή προφίλ | VPS χρήστη (ενοικίαση τρίτου) | T19, E04-01..02 | M2/M3 | Το UI δεν διαχειρίζεται SSH/cloud credentials |
| 06 | Tailscale | `T-EXIT-PERF-BASE` | Μέτρο σύγκρισης απόδοσης εξόδου (80% baseline στόχος) | 0€ τοπικά | P12-04 | M6 | Μηδέν εξάρτηση από εξωτερικό control plane |
| 07 | Headscale | `T-MESH-HEADSCALE` | Προαιρετικός μελλοντικός mesh συντονισμός | Αυτοφιλοξενούμενος server | — | ROADMAP | Εκτός πρώτης έκδοσης· δεν παρέχει εξόδους άλλων χωρών |
| 08 | NetBird | `T-ROLE-BOUNDARIES` | Αυστηρός διαχωρισμός δικαιωμάτων Internet/admin/LAN/DNS | Linux GW | T08, E08-06 | M2/M4 | Χωριστός listener για `/v1/self/health` |
| 09 | Pi-hole | `T-DNS-PRIVACY-LEVELS` | Συγκεντρωτικά DNS stats χωρίς query logs + ομάδες | 0€ | T07, T10 | M1/M5 | Κανένα log επισκεπτόμενων domains |
| 10 | AdGuard Home | `T-RESOLVER-CONFLICT` | Ανίχνευση κατειλημμένης θύρας 53 χωρίς διακοπή υφιστάμενης υπηρεσίας | 0€ | E06-01 | M1 | Δεν επιβάλλει δεύτερο resolver στην ίδια θύρα |
