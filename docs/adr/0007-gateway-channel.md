# ADR-0007 · Κανάλι διαχείρισης πύλης, πιστοποιητικά και ταυτοποίηση (P00-08 / Ενότητα 3)

Κατάσταση: αποδεκτή. Ημερομηνία: 2026-12-28.

## Απόφαση

1. **Loopback-only Admin Listener**: Το `gatewayd` admin API ακούει **αποκλειστικά** σε `127.0.0.1:7879` (και προαιρετικά `[::1]:7879`). Ποτέ bind σε `0.0.0.0`, `::`, LAN ή WAN interfaces.
2. **Ξεχωριστός Self-Health Listener**: Το `GET /v1/self/health` ακούει σε **διακριτό** listener δεσμευμένο αποκλειστικά στην εσωτερική IP της σήραγγας WireGuard (π.χ. `10.77.100.1:7880`) και ταυτοποιεί τον πελάτη αποκλειστικά από την αυθεντικοποιημένη IP προέλευσης της σήραγγας — ποτέ από client-supplied headers και χωρίς καμία πρόσβαση σε admin διαδρομές (E08-06).
3. **Τρεις τρόποι διαχείρισης**:
   - `cavectl` τοπικά στην κονσόλα της πύλης (λειτουργεί και με κλειστό δίκτυο/σήραγγα).
   - Παράθυρο διαχείρισης στο desktop (`gatewayAdmin.*` μέσω `desktop-core`): επικοινωνεί με την πύλη με TLS certificate pinning (SHA-256 fingerprint που επιβεβαίωσε ο χρήστης στην κονσόλα), **χωρίς** εγκατάσταση root CA στο OS trust store. Αν αλλάξει το fingerprint (E08-08), η σύνδεση απορρίπτεται άμεσα χωρίς κουμπί «συνέχεια ούτως ή άλλως».
   - Browser σε `http://localhost:7879` τοπικά ή μέσω SSH port-forward (`ssh -L 7879:127.0.0.1:7879 ...`) με επιβεβαιωμένο SSH host key. Το `localhost` αποτελεί Secure Context (MDN) για passkeys (WebAuthn RP ID = `localhost`) και Secure cookies χωρίς self-signed CA. Όπου browser απορρίπτει Secure cookies σε localhost, χρησιμοποιείται το παράθυρο διαχείρισης του desktop.
4. **Ταυτοποίηση & προστασία CSRF/session**:
   - Πρώτη ρύθμιση (`POST /v1/setup`): κωδικός μίας χρήσης (OTP) από την κονσόλα `cavectl` με λήξη 10 λεπτών· το endpoint κλείνει οριστικά (HTTP 409) μετά την επιτυχία.
   - Κωδικός διαχειριστή: **Argon2id** (`golang.org/x/crypto/argon2`, time=3, memory=64 MiB, threads=4, 16-byte CSPRNG salt).
   - Συνεδρίες: σύντομη διάρκεια (15 λεπτά αδράνεια, rotation σε κρίσιμες ενέργειες), cookies `HttpOnly; SameSite=Strict; Path=/` (+ `Secure` όπου υποστηρίζεται), υποχρεωτικό `X-CSRF-Token` σε όλες τις μεταβολές, αυστηρός έλεγχος `Host` και `Origin`, περιοριστική `Content-Security-Policy` (χωρίς remote scripts/inline eval), rate limiting login, και `If-Match` revision locking.
   - Ανάκτηση από κονσόλα (`cavectl recover`) ακυρώνει όλες τις ενεργές συνεδρίες.

## Απορριπτόμενες εναλλακτικές

- Εγκατάσταση τοπικού root CA στο trust store του OS (απαγορεύεται ρητά — αυξάνει δραματικά την επιφάνεια επίθεσης).
- Εκτεθειμένο LAN/WAN HTTPS admin panel με «αγνόηση προειδοποίησης πιστοποιητικού».
