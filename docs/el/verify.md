# Πώς ελέγχεις το Cave VPN

[English](../en/verify.md)

Η σελίδα είναι για κάποιον που δεν ξέρει το έργο και θέλει να δει μόνος του. Τίποτα εδώ δεν αλλάζει το δίκτυο του υπολογιστή σου: κάθε πραγματική σήραγγα, κάθε αλλαγή firewall και DNS γίνεται μέσα σε προσωρινά containers.

## Πριν ξεκινήσεις

Χρειάζεσαι Go, Rust, Node.js με pnpm, Python 3.9 ή νεότερη, και Docker για το εργαστήριο. Το `doctor` λέει τι λείπει και πώς το βάζεις.

```bash
python3 tools/task.py doctor
pnpm install --frozen-lockfile
```

## 1. Όσα δεν χρειάζονται εργαστήριο

```bash
python3 tools/task.py verify
```

Τρέχει τα τεστ κάθε μέρους, τις έτοιμες σελίδες σε δύο browsers, τα κοινά μηνύματα ανάμεσα στα μέρη, τις άδειες όλων των εξαρτήσεων και μια αναζήτηση για μυστικά. Το αποτέλεσμα γράφεται στο `reports/verification.md`, μαζί με το commit που αφορά.

## 2. Διαρρέει κάτι;

Το εργαστήριο στήνει έναν υπολογιστή, έναν router, έναν πάροχο και εξόδους. Ο πάροχος καταγράφει κάθε πακέτο και το τεστ μετρά όσα δεν έπρεπε να είναι εκεί.

```bash
python3 tools/task.py lab-up
python3 tools/task.py lab-test
python3 tools/task.py lab-down
```

Ένα τεστ που δεν βρίσκει διαρροή δεν αποδεικνύει τίποτα αν δεν μπορεί να βρει μία. Το `leak_test_can_fail` αφαιρεί τον αποκλεισμό και πρέπει να δει τα πακέτα. Το `tests/lab/agent_scenarios.py` κάνει το ίδιο με ολόκληρη την υπηρεσία: τη σταματά, αφαιρεί τον αποκλεισμό και μετρά.

## 3. Η υπηρεσία με πραγματικό resolver

```bash
python3 tools/lab-engine/agent_lab.py up
python3 tools/lab-engine/agent_lab.py test
python3 tools/lab-engine/agent_lab.py down
```

Η υπηρεσία τρέχει όπως σε έναν υπολογιστή: συνδέεται, χάνει την έξοδο, τερματίζεται απότομα, αλλάζει δίκτυα και βρίσκει άλλο πρόγραμμα DNS στη θύρα της.

## 4. Η πύλη και ο server εξόδου

```bash
scripts/package.sh linux-arm64
python3 tools/lab-gateway/run.py --deb dist/cavevpn-gateway_*_arm64.deb
```

Εγκαθιστά το πακέτο σε καθαρά συστήματα, βάζει και βγάζει συσκευές, το αναβαθμίζει και το αφαιρεί.

## 5. Τι έχει μέσα ένα πακέτο

```bash
scripts/package.sh linux-desktop-arm64
python3 tools/secret_scan.py --packages dist
python3 tools/gen_sbom.py --check
```

Ο κατάλογος των εξαρτήσεων με τις άδειές τους είναι στο `reports/sbom.cdx.json` και τα κείμενα στο [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md).

## Τι δεν δείχνουν αυτοί οι έλεγχοι

- Έτρεξαν σε υπολογιστές ARM. Τα πακέτα για Intel και AMD 64 bit έχουν τον ίδιο κώδικα και δεν έτρεξαν.
- macOS και Windows: ο κώδικας έχει τεστ, αλλά η υπηρεσία δεν έχει αλλάξει ποτέ το δίκτυο πραγματικού υπολογιστή.
- Κανείς έξω από το έργο δεν έχει ελέγξει τον κώδικα.
- Αν ένας ιστότοπος δέχεται την έξοδό σου.

Τι έχει αποδειχθεί για κάθε λειτουργία, με το όνομα του τεστ, γράφεται στον [πίνακα λειτουργιών](feature-matrix.md). Τα όρια κάθε συστήματος είναι στο [adapter-conformance.md](../adapter-conformance.md). Βρήκες κάτι; Το [SECURITY.md](../../SECURITY.md) λέει πώς μας το λες.
