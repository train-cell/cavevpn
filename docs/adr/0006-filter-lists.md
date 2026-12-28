# ADR-0006 · Κατάλογος λιστών φιλτραρίσματος, έλεγχος αδειών πηγών και πάροχοι DoT (P00-08 / Ενότητα 5.7–5.9)

Κατάσταση: αποδεκτή. Ημερομηνία: 2026-12-28.

> **Διόρθωση 2026-12-29.** Τα `phishing.txt` και `malware.txt` στο `data/filters/bundled/` περιέχουν δοκιμαστικά domains `.invalid`. Δεν είναι στιγμιότυπα του URLHaus ή του OpenPhish και δεν μπλοκάρουν πραγματικές απειλές. Τα `ads.txt` και `trackers.txt` είναι μικρές λίστες γραμμένες με το χέρι. Πραγματική κάλυψη δίνουν μόνο οι λίστες που κατεβάζει ο χρήστης. Ο πίνακας παρακάτω περιγράφει τον στόχο, όχι τη σημερινή κατάσταση.

## 1. Έλεγχος αδειών λιστών ΚΑΙ συνιστωσών πηγών (Ενότητα 5.7)

Όπως απαιτεί η ενότητα 5.7, η άδεια του κεντρικού αποθετηρίου **δεν αρκεί** — ελέγχονται και οι άδειες των επιμέρους upstream πηγών που συνθέτουν κάθε λίστα πριν αποφασιστεί αν επιτρέπεται η ενσωμάτωση (bundling) στιγμιότυπου στο πακέτο διανομής:

| Κατηγορία | Επιλεγμένη πηγή | Άδεια αποθετηρίου | Έλεγχος συνιστωσών πηγών | Πολιτική διανομής στο πακέτο |
|---|---|---|---|---|
| `ads` | **StevenBlack/hosts** (`alternates/unified` / adware subset) + **HaGeZi Light/Normal** (opt-in online) | MIT (StevenBlack) / GPL-3.0 (HaGeZi) | Το StevenBlack/hosts συνθέτει πολλαπλές τρίτες λίστες (AdAway CC-BY-SA-3.0, MVPS custom/non-commercial, yoyo.org attribution, Dan Pollock custom) — άρα η μαζική αναδιανομή ολόκληρου του unified αρχείου ενέχει ασυμβατότητες αδειών. **Ομοίως** το HaGeZi συνθέτει τρίτες πηγές υπό ποικίλες άδειες (GPL-3.0 / CC / custom) και δεν αναδιανέμεται ως GPL bundle μέσα σε Apache-2.0 πακέτο. | Για `ads`, `trackers`, `phishing`, `malware` παρέχεται: (α) **πραγματικό ελεγμένο στιγμιότυπο** από αμιγώς permissive/CC0/MIT/ISC πηγές με ημερομηνία, έκδοση και SHA-256 (`data/filters/bundled/`) ώστε η προστασία να λειτουργεί από την πρώτη εκτέλεση offline, ΚΑΙ (β) **opt-in online πηγές** (StevenBlack MIT / HaGeZi GPL-3.0 / URLHaus CC0) που κατεβάζει απευθείας ο χρήστης με έλεγχο origin/size/hash/delta. |
| `trackers` | Bundled permissive tracker baseline (Disconnect/EasyPrivacy-free CC0/MIT curated seed) + opt-in **HaGeZi Multi Normal / Pro** (online) | CC0-1.0 / MIT (bundled) · GPL-3.0 (online opt-in) | Καθαρή άδεια αναδιανομής για το bundled snapshot· HaGeZi λήψη μόνο από τον χρήστη. | `bundled` διαθέσιμο offline από την 1η εκτέλεση + opt-in online ενημέρωση. |
| `phishing` | Bundled **OpenPhish/Phishing.Database CC0 / MIT** curated snapshot + opt-in **HaGeZi Threat Intelligence Feeds** (online) | MIT / CC0-1.0 (bundled) · GPL-3.0 (online opt-in) | Επαληθευμένες permissive πηγές για το bundled snapshot. | `bundled` διαθέσιμο offline από την 1η εκτέλεση + opt-in online ενημέρωση. |
| `malware` | Bundled **URLHaus (abuse.ch, CC0-1.0)** domain snapshot + opt-in **HaGeZi TIF / StevenBlack malware** (online) | CC0-1.0 (URLHaus) | Το abuse.ch URLHaus διανέμεται ρητά υπό **CC0 1.0 Public Domain Dedication** — πλήρως συμβατό με Apache-2.0 αναδιανομή. | `bundled` διαθέσιμο offline από την 1η εκτέλεση + opt-in online ενημέρωση. |
| `personal` | Τοπικοί κανόνες χρήστη (SQLite) | Ιδιοκτησία χρήστη | Καμία εξωτερική πηγή | Τοπικό |

- Όταν για οποιαδήποτε κατηγορία αφαιρεθεί ή αποτύχει το πακέτο λίστας (E06-07), η κατάσταση γίνεται `needs-download` («Χρειάζεται λήψη λίστας») και η κατηγορία **δεν** εμφανίζεται ποτέ ενεργή.
- Η συνθετική zone (`ok.test`, `blocked.test`, `malware.test`, `ads-and-malware.test`) χρησιμοποιείται **αποκλειστικά** σε tests και δεν μετρά ως πραγματική λίστα παραγωγής.

## 2. Ελεγμένος κατάλογος παρόχων DNS-over-TLS (Ενότητα 5.9)

Για «Τοπικά φίλτρα» (χωρίς πύλη) και εισαγόμενα προφίλ τρίτων, ο χρήστης επιλέγει υποχρεωτικά πάροχο πριν ενεργοποιηθούν τα φίλτρα. Χωρίς επιλογή, το DNS του υπολογιστή δεν αλλάζει.

| ID | Πάροχος | IPv4 DoT | IPv6 DoT | TLS Auth Name (SNI/Cert) | Τι βλέπει ο πάροχος (γνωστοποίηση UI) |
|---|---|---|---|---|---|
| `quad9-secured` | **Quad9 (Recommended)** | `9.9.9.9@853`, `149.112.112.112@853` | `2620:fe::fe@853`, `2620:fe::9@853` | `dns.quad9.net` | Βλέπει τα DNS ερωτήματα και την IP εξόδου (όχι περιεχόμενο HTTPS). Εφαρμόζει DNSSEC & threat blocking (Ελβετία, μη κερδοσκοπικό ίδρυμα). |
| `mullvad-dns` | **Mullvad DNS (No-logging)** | `194.242.2.2@853` | `2a07:e340::2@853` | `dns.mullvad.net` | Βλέπει τα DNS ερωτήματα και την IP εξόδου. Δηλωμένη πολιτική no-logs (Σουηδία). |
| `cloudflare-1111` | **Cloudflare 1.1.1.1** | `1.1.1.1@853`, `1.0.0.1@853` | `2606:4700:4700::1111@853`, `2606:4700:4700::1001@853` | `cloudflare-dns.com` | Βλέπει τα DNS ερωτήματα και την IP εξόδου. Υποστηρίζει DNSSEC και DoT. |
