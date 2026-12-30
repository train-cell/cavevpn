# Τι κάνει κάθε adapter και τι έχει αποδειχθεί

English: [docs/adapter-conformance.md](../adapter-conformance.md)

Ο adapter είναι το κομμάτι που αλλάζει το λειτουργικό: φτιάχνει τη σήραγγα, ορίζει διαδρομές και DNS, βάζει τη φραγή και τα παίρνει όλα πίσω. Η σύμβαση είναι στο `internal/platform/platform.go`.

Ένα λειτουργικό θεωρείται επαληθευμένο μόνο όταν ο ίδιος κώδικας έτρεξε εκεί. Ένα build ή ένα test με ψεύτικο υπολογιστή δεν αρκεί.

| Λειτουργικό | Κώδικας | Κατάσταση | Τι λείπει |
|---|---|---|---|
| Linux arm64 | `internal/platform/linux`, `native/linux` | **Επαληθευμένο στο εργαστήριο** με Ubuntu 24.04 και Fedora 44 | Πραγματικός υπολογιστής με Wi-Fi, αναστολή, μπαταρία |
| Linux x86_64 | ο ίδιος | **Επαληθευμένο στο εργαστήριο** σε μηχάνημα του GitHub, με τα ίδια σενάρια | Πραγματικός υπολογιστής, όπως πάνω |
| macOS | `internal/platform/darwin` | Έχει τρέξει σε Mac του GitHub με Apple silicon (macOS 26 και macOS 15) και με Intel (macOS 15), ποτέ σε κανονικό | Mac για δοκιμές |
| Windows | `internal/platform/windows`, `native/windows` | Η εγκατάσταση μαζί με το παράθυρο, η φραγή, η σήραγγα και τα φίλτρα, σε Windows Server 2025 του GitHub | Windows 11 x64, αναστολή και Wi-Fi |

## Δυνατότητες

Για το Linux ο πίνακας λέει τι έχει δείξει το εργαστήριο. Για το macOS και τα Windows λέει τι κάνει ο κώδικας. Μόνο ένα μέρος του έχει φανεί σε πραγματικό σύστημα, και το [τι δεν δείχνουν αυτοί οι έλεγχοι](verify.md#τι-δεν-δείχνουν-αυτοί-οι-έλεγχοι) γράφει τα κενά.

| Δυνατότητα | Linux | macOS | Windows |
|---|---|---|---|
| Σήραγγα | Πυρήνας | `wireguard-go` μέσα στην υπηρεσία | `wireguard-nt` |
| Φραγή | nftables, δικός μας πίνακας | PF, δικό μας anchor | WFP, δικό μας sublayer |
| Μένει μετά από κατάρρευση | Ναι | Ναι | Ναι |
| Μένει μετά από επανεκκίνηση | Ναι | Όχι, το αρνείται | Ναι |
| Κράτηση μέχρι τον έλεγχο | Λογαριασμός | Λογαριασμός | Πρόγραμμα και λογαριασμός |
| DNS | systemd-resolved ή NetworkManager | SystemConfiguration | Name Resolution Policy |
| Τοπικός resolver | Κάθε διεύθυνση loopback | Κάθε διεύθυνση loopback | Κάθε διεύθυνση loopback |
| Μετρητής αποκλεισμένων | Ναι | Ναι | Άγνωστο |
| Όνομα Wi-Fi | Ναι | Όχι | Αν επιτρέπεται η τοποθεσία |

## Κοινή πολιτική

Το τι περνά αποφασίζεται σε ένα σημείο, στο `internal/policy`. Κάθε adapter μεταφράζει την ίδια λίστα στο δικό του firewall. Ένα test συγκρίνει τη μετάφραση με την πολιτική σε χιλιάδες τυχαία πακέτα για macOS και Windows. Στο Linux τη συγκρίνει ο πραγματικός πυρήνας στο εργαστήριο.

Με σήραγγα ή με αυστηρή λειτουργία περνούν έξω από αυτήν μόνο:

- κρυπτογραφημένα πακέτα προς τον επιλεγμένο server εξόδου, και μόνο από το ίδιο το WireGuard
- DHCP, εύρεση γειτόνων και εγγραφή σε multicast. Το υπόλοιπο ICMP κόβεται.
- οι τοπικές εξαιρέσεις που διάλεξε ο χρήστης, μόνο προς ιδιωτικές διευθύνσεις και μέχρι να λήξουν
- οι διευθύνσεις που χρειάζονται για να ξεκινήσει η σύνδεση, μόνο από την υπηρεσία και τον resolver.

Το DNS προς τον router κόβεται ακόμη και με τοπική εξαίρεση.

Από τη σήραγγα μπαίνουν μόνο απαντήσεις σε συνδέσεις που ξεκίνησαν από εδώ, και μηνύματα σφάλματος για αυτές, όπως χρειάζεται το path MTU. Ο server εξόδου δεν μπορεί να ανοίξει σύνδεση προς πρόγραμμα του υπολογιστή, προς container ή εικονική μηχανή, ούτε προς το τοπικό δίκτυο μέσα από τον υπολογιστή. Αυτό δεν εξαρτάται από το προφίλ ή από την αυστηρή λειτουργία.

Στο Linux τα containers και οι εικονικές μηχανές βγαίνουν στο Internet μέσα από τη σήραγγα. Ο υπολογιστής τα φτάνει χωρίς εξαίρεση, επειδή αυτή η κίνηση δεν φεύγει ποτέ από αυτόν.

- Ένα δίκτυο μετρά ως εσωτερικό μόνο από το τι το αποτελεί: γέφυρα ή ζεύγος εικονικών καρτών, χωρίς πραγματική κάρτα, χωρίς καλώδιο προς άλλο δίκτυο, χωρίς διαδρομή που συνεχίζει παραπέρα και χωρίς διεύθυνση από DHCP. Το όνομα και οι διευθύνσεις του δεν μετρούν.
- Αν καλύπτει τη διεύθυνση του server εξόδου, του DNS του ή του τοπικού δικτύου, δεν παίρνει διαδρομή.
- Οι ερωτήσεις DNS των containers πηγαίνουν στον resolver του server εξόδου.
- Στο macOS και στα Windows δεν αναγνωρίζονται ακόμη τέτοια δίκτυα. Τι σημαίνει αυτό γράφουν το [ADR-0002](adr/0002-macos-path.md) και το [ADR-0004](adr/0004-windows-wfp.md).

## Σενάρια του Linux

Το εργαστήριο περιγράφεται στο [lab-topology.md](lab-topology.md). Κάθε σενάριο τρέχει με συνεχή κίνηση και μετρά πακέτα από την πλευρά του παρόχου.

Τελευταίο πλήρες τρέξιμο: 2026-12-29, πυρήνας 7.2.9-orbstack-00391-g2b298d05fbd4, arm64. Πέρασαν 126 από τις 127 δοκιμές. Στο `recover_after_a_restart` σε `ubuntu-nm` ο υπολογιστής δεν είχε πάρει ακόμη διεύθυνση όταν τελείωσε το χρονικό όριο του εργαστηρίου. Το σενάριο πέρασε μετά 20 στις 20 φορές και το όριο είναι πλέον μεγαλύτερο. Κάθε σενάριο τρέχει στα `ubuntu`, `ubuntu-nm` και `fedora`, εκτός από το `bare_computer`.

```sh
python3 tools/lab/run_lab_tests.py
```

| Περίπτωση | Σενάρια | Πέρασαν |
|---|---|---|
| Το τεστ βρίσκει διαρροή όταν υπάρχει | `leak_test_can_fail` | 3 από 3 |
| Σύνδεση, έλεγχος, και η ίδια ρύθμιση δεύτερη φορά | `connect_and_verify`, `same_plan_twice` | 6 από 6 |
| Χάνεται ο server εξόδου ή η σύνδεση | `exit_disappears`, `link_removed`, `tunnel_lost_then_filters` | 9 από 9 |
| Σταματά η υπηρεσία, και ξανά στη διόρθωση | `agent_killed`, `crash_at_every_step`, `hold_survives_a_crash` | 9 από 9 |
| Επανεκκίνηση | `restart_computer`, `manual_does_not_survive_restart` | 6 από 6 |
| Εχθρικό δίκτυο | `hostile_dhcp`, `public_addresses_as_lan`, `overlapping_network` | 9 από 9 |
| IPv6 | `ipv6_only_network`, `exit_without_ipv6` | 6 από 6 |
| Containers: Internet μέσα από τη σήραγγα, ονόματα, θύρες, κράτηση | `containers`, `containers_wait` | 6 από 6 |
| Containers: δίκτυα που έρχονται, φεύγουν ή αποκτούν πραγματική κάρτα, και εχθρικό δίκτυο | `containers_come_and_go`, `containers_beside_real_networks` | 6 από 6 |
| Αλλαγή δικτύου, MTU ή server εξόδου | `change_network`, `smaller_mtu`, `smaller_path_behind_exit`, `switch_exit`, `distant_exit` | 15 από 15 |
| Ο server εξόδου ανοίγει σύνδεση προς τον υπολογιστή ή μέσα από αυτόν | `exit_starts_a_connection`, `exit_reaches_through` | 6 από 6 |
| Κράτηση μέχρι τον έλεγχο | `held_until_checked`, `held_on_a_running_tunnel`, `held_packets_queued_earlier`, `held_local_resolver`, `hold_needs_the_account` | 15 από 15 |
| Πακέτα που περιμένουν στην ουρά | `packets_waiting_for_the_router` | 3 από 3 |
| Τοπική εξαίρεση που λήγει | `lan_exception` | 3 από 3 |
| Τοπικά φίλτρα χωρίς σήραγγα | `local_filters_only` | 3 από 3 |
| Άλλο firewall στον ίδιο υπολογιστή | `foreign_firewall`, `strict_reverse_path` | 6 από 6 |
| Επαναφορά χωρίς δίκτυο και χωρίς ημερολόγιο | `recover_without_a_journal`, `recover_after_a_restart`, `recover_beside_foreign_changes` | 8 από 9 |
| Συμβάντα του συστήματος | `observe_events` | 3 από 3 |
| Πλήρης αφαίρεση | `remove_everything` | 3 από 3 |
| Υπολογιστής χωρίς διαχειριστή DNS | `bare_computer` | 1 από 1 |

Τι τύπωσε στο `ubuntu`:

```text
PASS leak_test_can_fail (3.4s): without VPN: 2118 leaks {'dns': 936, 'icmp': 190, 'icmpv6': 35, 'ipv4': 926, 'ipv6': 31}; tunnel without guard: 304 leaks {'dns': 285, 'icmpv6': 7, 'ipv6': 12}
PASS connect_and_verify (2.9s): verified in 50 ms, 2290 tunnel packets, 0 leaks, 6 checks
PASS same_plan_twice (0.3s): 84 lines of rules, routes and session state identical
PASS exit_disappears (8.0s): 0 leaks in 2988 frames with open TCP, UDP and DNS
PASS link_removed (2.8s): 0 leaks, reported as tunnel down with the block still in place, then reconnected
PASS agent_killed (2.2s): 0 leaks, 7 resources recognised by the next process
PASS crash_at_every_step (22.0s): 8 crash points while connecting and 10 while changing the exit, each followed by a second crash: 0 leaks, nothing left behind
PASS restart_computer (7.0s): 0 leaks in 22 frames from the first moment, guard loaded before the network
PASS manual_does_not_survive_restart (5.6s): 0 leaks while connected, open again after a restart (2938 unprotected packets seen)
PASS hostile_dhcp (5.8s): 0 leaks in 2254 frames, strict passes with a warning, manual shows unconfirmed
PASS public_addresses_as_lan (9.0s): 0 leaks, public exception refused, wrong server gets no handshake and opens nothing
PASS ipv6_only_network (9.0s): IPv4 exit refused as unsupported, IPv6 exit carries both families, also through NAT64; 0 leaks in 2313 frames
PASS exit_without_ipv6 (2.7s): IPv6 blocked and reported, IPv4 works, 0 leaks
PASS change_network (9.4s): tunnel back 3.2 s after the move began, 0 leaks on either network, two network identities
PASS foreign_firewall (7.3s): 0 leaks beside foreign tables, flushed guard repaired and reported
PASS lan_exception (5.3s): the allowed port worked, its neighbour did not, and it closed by itself without a process running
PASS local_filters_only (5.9s): 127.0.0.1 and 127.0.77.1 both answer for the whole system, 0 plain DNS packets, web stays open
PASS tunnel_lost_then_filters (5.6s): no rule or route of the lost tunnel is left
PASS packets_waiting_for_the_router (4.0s): 0 leaks after the router answered
PASS held_until_checked (6.6s): 0 application packets at the exit in 3.0 s of hold, 5 of the agent and its resolver, first application packet 36.3 ms after the second call began
PASS held_on_a_running_tunnel (7.9s): 0 application packets during the hold, the open download finished afterwards
PASS held_packets_queued_earlier (12.7s): tunnel came up, 0 of the queued application packets left
PASS hold_survives_a_crash (5.0s): 0 application packets at the exit without an agent and with the next one
PASS held_local_resolver (4.4s): the agent's question got through, those of applications did not, also not through the system resolver
PASS hold_needs_the_account (0.4s): refused before any change, capability names the missing account
PASS exit_starts_a_connection (10.5s): refused with every kind of profile, TCP, UDP and ping over both families; without the rule 6 of 6 got through
PASS exit_reaches_through (3.2s): published port, direct address and a neighbour with an exception: refused; without the rule 11 of 11 got through; the container's own connections work
PASS containers (8.0s): IPv4, IPv6, names, a download, published ports and the computer itself, strict and manual; 0 leaks in 11817 frames
PASS containers_wait (7.2s): 0 packets of a container at the exit in 3.0 s, 2031 afterwards
PASS containers_come_and_go (3.9s): a new network works after 0.0 s, one that is gone leaves nothing; when a real card joined, 1 of the 645 packets sent there in 1.5 s got out
PASS containers_beside_real_networks (8.8s): a route from DHCP for the containers changes nothing, 0 leaks in 1977 frames; no route for a bridge with a real card, or for the addresses of the exit, its resolver or the local network
PASS switch_exit (5.2s): longest gap 9 ms, 0 leaks in 2757 frames, old exit closed afterwards
PASS distant_exit (7.4s): 10 connections and 10 changes with one handshake each, the slowest took 202 and 107 ms
PASS smaller_mtu (1.1s): tunnel follows to 1320 bytes, 64 MiB download complete, 0 leaks
PASS smaller_path_behind_exit (6.6s): learned 1300 bytes over both families, uploads complete; without the messages they hang
PASS strict_reverse_path (0.7s): works and puts the setting back
PASS overlapping_network (0.2s): refused before any change
PASS recover_without_a_journal (1.3s): 7 resources found by their marks, removed twice, nothing left
PASS recover_after_a_restart (11.5s): recovered offline in 0.1 s, stays open after the next start, armed again by the next connection
PASS recover_beside_foreign_changes (1.1s): network open again, the foreign rule, route and link untouched and named
PASS observe_events (8.2s): first event after 0 ms, change within 26 ms, tunnel loss reported
PASS remove_everything (1.6s): 57 lines of system state identical before and after
```

## Σενάρια σε macOS και Windows

Τρέχουν σε μηχανήματα του GitHub που μετά πετιούνται: εικονικά Mac με macOS 26 και macOS 15, ένα Mac με Intel και macOS 15, και Windows Server 2025. Η έξοδος είναι δικός μας υπολογιστής δίπλα τους. Πώς δουλεύουν το λέει το [lab-topology.md](lab-topology.md). Τελευταία πλήρης εκτέλεση: 2026-12-30. Κάθε σενάριο του πίνακα πέρασε, και κανένα δεν είδε πακέτο δίπλα από τη σήραγγα.

| Περίπτωση | macOS | Windows |
|---|---|---|
| IPv4, IPv6 και ονόματα περνούν από τη σήραγγα | `connected`, `every_packet` | `connected` |
| Ο server εξόδου χάνεται | `exit_dies` | `strict_holds` |
| Η υπηρεσία τερματίζεται με τη βία ενώ είναι συνδεδεμένη | `service_killed` | `killed_connected` |
| Η υπηρεσία τερματίζεται ενώ αλλάζει τη φραγή | `killed_in_between` | `killed_in_between` |
| Εχθρικό δίκτυο: πιο συγκεκριμένες διαδρομές | `hostile_routes` | `other_ways` |
| Η κάρτα δικτύου χάνεται και ξαναγυρίζει | `network_moves` | `network_moves` |
| Συνδέσεις από πριν τη φραγή | `older` | `guard`, `older` |
| Τοπικά φίλτρα χωρίς VPN | `filters` | `filters` |
| Επαναφορά χωρίς την υπηρεσία, αφαίρεση | `recover`, `uninstall` | `recover`, `uninstall` |

Τι μπορεί ακόμη να βγει σε κάθε σύστημα το λένε τα [ADR 0002](adr/0002-macos-path.md) και [ADR 0004](adr/0004-windows-wfp.md): στο macOS κάποιες συνδέσεις προγραμμάτων που ήταν ανοιχτά πριν από την εγκατάσταση, στα Windows ό,τι τρέχει σε Hyper-V, και ίσως σε WSL 2 και Windows Sandbox.

## Γνωστά όρια

- Στο Linux και στο macOS κάθε πρόγραμμα που τρέχει ως διαχειριστής περνά κατά την κράτηση μέχρι τον έλεγχο.
- Ό,τι έχει ήδη παραδοθεί στην κάρτα δικτύου όταν μπαίνει η φραγή δεν ανακαλείται.
- Οι τοπικές εξαιρέσεις ισχύουν και κατά την κράτηση, γιατί δεν χρησιμοποιούν τη σήραγγα.
- Αν το δίκτυο δώσει πιο ειδική διαδρομή σε macOS ή Windows, εκείνοι οι προορισμοί κόβονται αντί να περάσουν από τη σήραγγα. Στο Linux περνούν κανονικά.
- Όταν μια πραγματική κάρτα μπει σε γέφυρα με containers, η φραγή κλείνει μόλις φτάσει το μήνυμα του πυρήνα. Μέχρι τότε μπορεί να φύγουν πακέτα που πήγαιναν στο δίκτυο των containers, ποτέ κίνηση προς το Internet. Στο εργαστήριο έφυγαν 1 από 645, 1 από 643, 2 από 623 πακέτα στα τρία συστήματα, με περίπου ένα πακέτο κάθε δύο χιλιοστά του δευτερολέπτου. Τα περισσότερα που είδαμε σε άλλο τρέξιμο ήταν 5 από 560.
- Ένα container με δική του διεύθυνση πάνω στην πραγματική κάρτα (Docker `macvlan` ή `ipvlan`) δεν περνά από τον υπολογιστή. Ούτε η σήραγγα ούτε η φραγή το αφορούν. Στο εργαστήριο βγήκε με τη δική του διεύθυνση, ενώ ο υπολογιστής βρισκόταν πίσω από τον server εξόδου.
- Με τοπικά φίλτρα, τα containers του προεπιλεγμένου δικτύου του Docker δεν βρίσκουν ονόματα. Τι βοηθά γράφει η σελίδα [DNS](dns.md).
- Γέφυρες του Open vSwitch και δίκτυα που απλώνονται σε περισσότερους υπολογιστές δεν μετρούν ως εσωτερικά.

## Χρόνοι στο Linux

Μετρήθηκαν στο ίδιο εργαστήριο, με όλα τα βήματα ασφαλείας και με το ημερολόγιο της υπηρεσίας στον δίσκο. Ο υπολογιστής έτρεχε ταυτόχρονα και άλλες εργασίες, με φόρτο 10,58 στην αρχή και 20,89 στο τέλος. Όλα τρέχουν στον ίδιο πυρήνα, άρα οι αριθμοί συγκρίνουν τρόπους μεταξύ τους και δεν λένε τίποτα για μια πραγματική γραμμή.

```sh
python3 tools/lab/run_lab_tests.py --bench
```

Διάμεσος, και σε παρένθεση το 95ο εκατοστημόριο:

| Σε χιλιοστά του δευτερολέπτου | ubuntu | ubuntu-nm | fedora |
|---|---|---|---|
| Σύνδεση, μέχρι να ισχύει η φραγή | 25,1 (44,1) | 35,1 (174) | 13,2 (23,9) |
| Σύνδεση, μέχρι να ελεγχθεί η σήραγγα | 31,4 (49,8) | 57,2 (296) | 38,4 (49,8) |
| Σύνδεση, μέχρι να περνούν οι εφαρμογές | 36,4 (55,0) | 63,5 (306) | 44,7 (57,9) |
| Αλλαγή server εξόδου, μέχρι να ελεγχθεί | 26,7 (39,7) | 27,8 (45,7) | 36,0 (58,2) |
| Αλλαγή server εξόδου, μέχρι να περνούν οι εφαρμογές | 33,8 (48,6) | 34,3 (51,8) | 42,8 (66,3) |
| Μεγαλύτερη παύση στην κίνηση όταν αλλάζει ο server | 7,1 (9,5) | 14,3 (23,8) | 17,9 (27,6) |

Μια διακοπή ρεύματος δεν πρέπει να βρει αλλαγή που δεν έχει καταγραφεί. Γι' αυτό μια σύνδεση περιμένει τον δίσκο 5 φορές και μια αλλαγή server 4. Όσες αλλαγές είναι γνωστές από πριν γράφονται μαζί, σε μία εγγραφή που μετά από διακοπή υπάρχει ολόκληρη ή καθόλου. Με μία εγγραφή για κάθε αλλαγή ήταν 10 και 7. Στο `ubuntu`, εναλλάξ στον ίδιο υπολογιστή, η διάμεσος μέχρι να ελεγχθεί η σήραγγα έπεσε από 44,1 σε 35,7 ms, με 80 μετρήσεις για το καθένα. Με τρία προγράμματα που έγραφαν συνεχώς στον δίσκο έπεσε από 196 σε 114 ms, με 40 μετρήσεις. Οι πιο αργές συνδέσεις δεν άλλαξαν καθαρά.

Η φραγή που υπάρχει από την εκκίνηση του υπολογιστή δεν καθυστερεί το δίκτυο. Στο `ubuntu-nm`, σε 20 επανεκκινήσεις με αυτήν και 20 χωρίς, εναλλάξ, το NetworkManager είχε έτοιμη διεύθυνση IPv4 κατά μέσο όρο 0,48 και 0,46 δευτερόλεπτα μετά τη δική του εκκίνηση, και η φραγή δεν σταμάτησε κανένα μήνυμα DHCP ή του router.

Διάμεσος, μικρότερη και μεγαλύτερη τιμή από 5 μετρήσεις:

| Gigabit ανά δευτερόλεπτο, μία σύνδεση TCP | ubuntu | ubuntu-nm | fedora |
|---|---|---|---|
| Χωρίς σήραγγα, αποστολή | 74,29 (57,60 έως 87,31) | 69,91 (52,62 έως 80,51) | 50,76 (44,20 έως 74,68) |
| Χωρίς σήραγγα, λήψη | 66,88 (62,03 έως 84,95) | 75,25 (55,09 έως 86,44) | 53,40 (43,22 έως 71,65) |
| Απλό WireGuard, αποστολή | 1,60 (1,56 έως 1,89) | 1,90 (1,79 έως 1,94) | 1,82 (1,74 έως 1,90) |
| Απλό WireGuard, λήψη | 2,02 (1,73 έως 2,26) | 2,14 (1,86 έως 2,26) | 2,22 (2,08 έως 2,34) |
| Cave VPN, αποστολή | 1,81 (1,65 έως 1,84) | 1,88 (1,68 έως 1,88) | 1,77 (1,68 έως 1,94) |
| Cave VPN, λήψη | 1,98 (1,73 έως 2,07) | 2,09 (1,87 έως 2,12) | 2,18 (2,00 έως 2,40) |

| Συνδεδεμένο χωρίς κίνηση, 30 δευτερόλεπτα | ubuntu | ubuntu-nm | fedora |
|---|---|---|---|
| Χρόνος επεξεργαστή | 14,0 ms | 35,0 ms | 37,9 ms |
| Αφυπνίσεις | 497 | 950 | 674 |
| Μνήμη | 13,8 MB | 15,8 MB | 14,6 MB |
