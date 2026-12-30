import { useDeferredValue, useEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import { ExternalLink, Search } from "lucide-react";
import type { HelpTopic } from "@cavevpn/contracts";
import { Button, EmptyState, TextField } from "@cavevpn/ui";
import { normalizeName } from "@cavevpn/atlas";
import { useApp, useLang, useText, useUi } from "../app";
import { EXIT_SERVER } from "../lib/commands";
import { COMMAND } from "../lib/keys";
import { HOW_TO_ADD, SPEED_NUMBERS } from "../lib/topics";
import { texts, type Texts } from "../lib/text";
import { FailureOf, Group } from "./parts";
import { RecoveryCommands } from "./RecoveryCommands";

const T = texts({
  search: ["Αναζήτηση στη βοήθεια", "Search help"],
  searchHint: ["Όλα τα κείμενα είναι μέσα στην εφαρμογή και ανοίγουν χωρίς Internet.", "All texts are inside the app and open without the Internet."],
  none: ["Κανένα θέμα για «{q}»", "No topic for “{q}”"],
  noneText: ["Δοκίμασε μια πιο απλή λέξη.", "Try a simpler word."],
  topics: ["Θέματα", "Topics"],
  keys: ["Πλήκτρα", "Keys"],
  guides: ["Οδηγοί στο Internet", "Guides on the Internet"],
  guidesText: ["Ανοίγουν στον browser σου, από τη δημόσια σελίδα του έργου.", "They open in your browser, from the public page of the project."],
  "k.search": ["Αναζήτηση τοποθεσίας ή εξόδου", "Search for a place or an exit"],
  "k.pages": ["Σελίδες με τη σειρά της πλοήγησης", "Pages in the order of the navigation"],
  "k.settings": ["Ρυθμίσεις", "Settings"],
  "k.size": ["Μεγαλύτερο, μικρότερο ή κανονικό κείμενο", "Larger, smaller or normal text"],
  "k.arrows": ["Μετακίνηση στη λίστα και περιστροφή του χάρτη", "Move in the list and turn the map"],
  "k.open": ["Άνοιγμα και κλείσιμο χώρας", "Open and close a country"],
  "k.enter": ["Προβολή στον χάρτη, χωρίς σύνδεση", "Show on the map, without connecting"],
  "k.escape": ["Κλείσιμο του πάνω επιπέδου", "Close the top layer"],
  "g.getting-started": ["Πρώτα βήματα", "Getting started"],
  "g.exit-server": ["Δικός μου server εξόδου", "My own exit server"],
  "g.gateway": ["Πύλη στο σπίτι", "Gateway at home"],
  "g.recovery": ["Ανάκτηση δικτύου", "Network recovery"],
  "g.privacy": ["Ιδιωτικότητα", "Privacy"],
  "g.wireguard-apps": ["Κινητά και τηλεοράσεις με WireGuard", "Phones and TVs with WireGuard"],
});

/** Title first, then paragraphs. Each one is complete without the others. */
const TOPICS: Texts[] = [
  {
    title: ["Τι προστατεύει και τι όχι", "What it protects and what it does not"],
    a: ["Τα τοπικά φίλτρα μπλοκάρουν ονόματα διαφημίσεων και ιχνηλατών. Για phishing και κακόβουλα domains πρέπει πρώτα να κατεβάσεις μια λίστα, στη σελίδα Φίλτρα. Δεν κρύβουν την IP σου και δεν κρυπτογραφούν την υπόλοιπη κίνηση.", "Local filters block the names of ads and trackers. For phishing and malicious domains you first have to download a list, on the Filters page. They do not hide your IP and they do not encrypt the rest of your traffic."],
    b: ["Με εξωτερική έξοδο η κίνηση πηγαίνει κρυπτογραφημένη μέχρι τον server σου. Από εκεί και πέρα βγαίνει στο Internet με τη δική του IP. Ο πάροχος του server βλέπει τις συνδέσεις που βγαίνουν από αυτόν: προς ποιες διευθύνσεις, συχνά με το όνομα της σελίδας, πότε και πόσα δεδομένα. Ξέρει και ποιος πληρώνει. Δεν διαβάζει ό,τι κρυπτογραφεί η ίδια η σελίδα (https).", "With an external exit, traffic goes encrypted as far as your server. From there it goes to the Internet with the server's IP. The provider of the server sees the connections that leave it: to which addresses, often with the name of the site, when, and how much data. It also knows who pays. It cannot read what the site itself encrypts (https)."],
    c: ["Στα Windows ο αποκλεισμός δεν κρατά όσα τρέχουν στο Hyper-V, και ίσως ούτε το WSL 2 και το Windows Sandbox. Μπορούν να βγουν στο Internet και όταν έχει κοπεί για τα υπόλοιπα προγράμματα.", "On Windows the block does not hold what runs in Hyper-V, and perhaps not WSL 2 and Windows Sandbox either. They can reach the Internet even while it is cut for every other program."],
    d: ["Κανένα VPN δεν σε κάνει ανώνυμο. Σελίδες όπου έχεις λογαριασμό σε αναγνωρίζουν.", "No VPN makes you anonymous. Sites where you have an account still recognise you."],
  },
  {
    title: ["Τι σημαίνει κάθε κατάσταση", "What each state means"],
    a: ["«Εξωτερική έξοδος ενεργή» εμφανίζεται μόνο αφού ελεγχθούν η διαδρομή, το DNS και ο αποκλεισμός διαρροών. Η δημόσια IP έχει χωριστό έλεγχο στις Λεπτομέρειες.", "“External exit active” shows only after the route, the DNS and the leak block have been checked. The public IP has its own check in Details."],
    b: ["«Περιορισμένη προστασία» σημαίνει ότι κάτι προαιρετικό έχει χαθεί ή ότι ένας έλεγχος έληξε. Το μήνυμα λέει ποιο.", "“Limited protection” means that something optional is lost or that a check has run out. The message says which."],
    c: ["«Το Internet έχει διακοπεί για προστασία» είναι επιβεβαιωμένος αποκλεισμός. «Δεν επιβεβαιώθηκε προστασία» σημαίνει ότι δεν ξέρουμε, άρα η κίνηση μπορεί να είναι εκτεθειμένη.", "“Internet is cut for protection” is a confirmed block. “Protection not confirmed” means that nobody knows, so traffic may be exposed."],
  },
  {
    title: [HOW_TO_ADD, "How do I add an exit"],
    a: ["Για να βλέπουν οι ιστοσελίδες άλλη IP χρειάζεσαι μια έξοδο σε άλλο δίκτυο. Ο χάρτης δείχνει όλες τις χώρες, αλλά έξοδος υπάρχει μόνο όπου έχεις προσθέσει εσύ. Υπάρχουν δύο δρόμοι.", "For websites to see another IP you need an exit on another network. The map shows every country, but there is an exit only where you have added one. There are two ways."],
    b: ["Δικός σου server: ένας υπολογιστής με Linux που νοικιάζεις ή που έχεις σε άλλο σπίτι. Εκεί τρέχει το cavectl, και η «Προσθήκη εξόδου» σου δίνει την ακριβή εντολή. Ο server μπορεί να έχει κόστος.", "A server of your own: a computer with Linux that you rent or that you have in another home. It runs cavectl, and “Add exit” gives you the exact command. The server may cost money."],
    c: ["Υπάρχουσα σύνδεση WireGuard: αν σου έχει δώσει κάποιος ένα αρχείο .conf, διάλεξέ το στην «Προσθήκη εξόδου». Βλέπεις τι περιέχει πριν αποθηκευτεί, και δεν συνδέεται τίποτα μόνο του.", "A WireGuard connection you already have: if somebody gave you a .conf file, choose it in “Add exit”. You see what it holds before it is saved, and nothing connects by itself."],
  },
  {
    title: ["Ο δικός μου server δεν απαντά", "My own server does not answer"],
    a: [`Αν δεν έχει απαντήσει ποτέ, έλεγξε πρώτα την επιβεβαίωση. Μετά την πρώτη εντολή πρέπει να τρέξεις «${EXIT_SERVER.confirm}» από δεύτερη σύνδεση SSH. Χωρίς αυτήν ο server γυρίζει μόνος του στην προηγούμενη κατάσταση και το αρχείο δεν ισχύει.`, `If it has never answered, check the confirmation first. After the first command you must run “${EXIT_SERVER.confirm}” from a second SSH connection. Without it the server goes back to its earlier state by itself and the file is not valid.`],
    b: ["Μπορείς να τρέξεις ξανά την πρώτη εντολή με το ίδιο κλειδί. Ο υπολογιστής σου κρατά τη θέση του.", "You can run the first command again with the same key. Your computer keeps its place."],
    c: ["Αν δούλευε και σταμάτησε, έλεγξε ότι ο server είναι ανοιχτός και ότι ο πάροχός του αφήνει ανοιχτή τη θύρα UDP που γράφει η πρώτη εντολή.", "If it worked and stopped, check that the server is on and that its provider keeps the UDP port open that the first command names."],
  },
  {
    title: ["Δεν έχω Internet", "I have no Internet"],
    a: ["Αν η κατάσταση γράφει ότι το Internet έχει διακοπεί για προστασία, η έξοδος δεν απαντά και το προφίλ σου ζητά αποκλεισμό. Πάτησε «Δοκιμή ξανά» ή «Αποσύνδεση».", "If the state says that the Internet is cut for protection, the exit does not answer and your profile asks for a block. Press “Try again” or “Disconnect”."],
    b: ["Στη σελίδα Ανάκτηση δικτύου βλέπεις τι άλλαξε το Cave VPN και το επαναφέρεις. Αν η εφαρμογή δεν ανοίγει, οι δύο εντολές για το τερματικό είναι παρακάτω.", "The Network recovery page shows what Cave VPN changed and restores it. If the app does not open, the two commands for the terminal are below."],
  },
  {
    title: ["Μια σελίδα δεν ανοίγει", "A page does not open"],
    a: ["Στα Φίλτρα, γράψε το domain στο «Γιατί μπλοκάρεται;». Αν το μπλοκάρει λίστα διαφημίσεων ή ιχνηλατών, μπορείς να βάλεις προσωρινή εξαίρεση.", "In Filters, type the domain under “Why is it blocked?”. If a list of ads or trackers blocks it, you can add a temporary exception."],
    b: ["Κάποιοι browser στέλνουν τα ερωτήματα DNS σε δικό τους πάροχο και παρακάμπτουν τα φίλτρα. Κλείσε το «Ασφαλές DNS» στις ρυθμίσεις του browser.", "Some browsers send DNS queries to a provider of their own and go around the filters. Turn off “Secure DNS” in the browser settings."],
  },
  {
    title: ["Ταινίες και υπηρεσίες streaming", "Movies and streaming services"],
    a: ["Το προφίλ Ταινία κρατά την έξοδο που χρησιμοποιείς. Αν έχεις ορίσει υπηρεσία ελέγχου της δημόσιας IP, τη ρωτά κάθε 30 λεπτά αντί για κάθε 5. Δεν χαλαρώνει κανέναν κανόνα ασφάλειας. Το τεστ ταχύτητας δεν το σταματά: αν το τρέξεις όσο βλέπεις, η ταινία μπορεί να κολλήσει.", "The Movie profile keeps the exit that is in use. If you have set a service that checks your public IP, it is asked every 30 minutes instead of every 5. It relaxes no safety rule. It does not stop a speed test: if you run one while you watch, the movie may freeze."],
    b: ["Μια υπηρεσία μπορεί να αρνείται συνδέσεις VPN ή να δείχνει άλλο κατάλογο. Το Cave VPN δεν παρακάμπτει τέτοιους περιορισμούς και δεν επιστρέφει κρυφά στην οικιακή IP.", "A service may refuse VPN connections or show another catalogue. Cave VPN does not go around such limits and never goes back to the home IP in secret."],
    c: ["Αν δεις τέτοιο μήνυμα, διάλεξε άλλη έξοδό σου ή αποσυνδέσου και δες την ταινία με την οικιακή IP. Το αποφασίζεις εσύ. Μέχρι τότε η έξοδος, η χώρα, το DNS και το προφίλ μένουν όπως είναι.", "If you see such a message, choose another exit of yours, or disconnect and watch with the home IP. That is your decision. Until then the exit, the country, the DNS and the profile stay as they are."],
  },
  {
    title: [SPEED_NUMBERS, "What the numbers of the speed test mean"],
    a: ["Τα Mbps είναι εκατομμύρια bit το δευτερόλεπτο. Οκτώ bit είναι ένα byte, άρα με 100 Mbps έρχονται περίπου 12 MB το δευτερόλεπτο. Λήψη είναι ό,τι έρχεται σε αυτόν τον υπολογιστή και αποστολή ό,τι φεύγει.", "Mbps are millions of bits in a second. Eight bits are one byte, so at 100 Mbps about 12 MB arrive in a second. Download is what comes to this computer, upload is what leaves it."],
    b: ["Τα ms είναι χιλιοστά του δευτερολέπτου. Ο χρόνος απόκρισης λέει πόσο αργεί να έρθει μια απάντηση από τον server όταν η γραμμή είναι ήσυχη. Μετριέται ξανά στη λήψη και στην αποστολή, γιατί τότε συνήθως μεγαλώνει. Η διακύμανση λέει πόσο διαφέρει μια απάντηση από την επόμενη.", "Ms are thousandths of a second. The response time says how long an answer of the server takes while the line is quiet. It is measured again during download and upload, because it usually grows then. Jitter says how much one answer differs from the next."],
    c: ["Με VPN τα δεδομένα περνούν πρώτα κρυπτογραφημένα από την έξοδο. Ο δρόμος είναι μακρύτερος, η έξοδος έχει τη δική της γραμμή και η κρυπτογράφηση θέλει λίγο χώρο. Γι' αυτό τα Mbps είναι συνήθως λιγότερα και τα ms περισσότερα, ιδίως όταν η έξοδος είναι μακριά.", "With a VPN the data passes through the exit first, encrypted. The way is longer, the exit has a line of its own, and encryption needs a little room. That is why there are usually fewer Mbps and more ms, above all when the exit is far away."],
    d: ["Ένα άλλο τεστ μπορεί να δείξει άλλους αριθμούς, γιατί έχει άλλον server, άλλη διάρκεια και άλλον τρόπο μέτρησης. Και το ίδιο τεστ αλλάζει με την ώρα, με το Wi-Fi και με ό,τι άλλο χρησιμοποιεί τη γραμμή. Συγκρίνονται μόνο αριθμοί από τον ίδιο server και το ίδιο δίκτυο, με μικρή απόσταση μεταξύ τους.", "Another test may show other numbers, because it has another server, another length and another way to measure. The same test changes too, with the hour, with the Wi-Fi and with whatever else uses the line. Only numbers from the same server and the same network, taken soon after each other, can be compared."],
    e: ["Η λήψη και η αποστολή κρατούν περίπου 10 δευτερόλεπτα η καθεμία και χρησιμοποιούν έως 500 MB η καθεμία. Σε γραμμή 100 Mbps η λήψη είναι περίπου 125 MB. Σκέψου το αν η σύνδεσή σου έχει όριο δεδομένων. Τίποτα δεν μετριέται χωρίς να το πατήσεις.", "Download and upload take about 10 seconds each and use up to 500 MB each. On a line of 100 Mbps the download is about 125 MB. Keep that in mind if your connection has a data limit. Nothing is measured unless you press the button."],
    f: ["Το τεστ πηγαίνει από τον ίδιο δρόμο με κάθε άλλο πρόγραμμα, άρα με ανοιχτό VPN μετρά το VPN. Αν βάλεις δικό σου server στο ίδιο μηχάνημα με την έξοδο, μετράς τον δρόμο μόνο μέχρι εκεί.", "The test goes the same way as every other program, so with the VPN on it measures the VPN. If you put a server of your own on the same machine as the exit, you measure the way only as far as there."],
  },
  {
    title: ["Τηλεόραση, εκτυπωτής και casting", "TV, printer and casting"],
    a: ["Με casting η τηλεόραση παίρνει συνήθως μόνη της το βίντεο, με τη δική της σύνδεση. Το VPN αυτού του υπολογιστή δεν την καλύπτει και η υπηρεσία βλέπει την οικιακή IP. Με αντιγραφή οθόνης το βίντεο έρχεται πρώτα σε αυτόν τον υπολογιστή, από την έξοδό του.", "With casting the TV usually fetches the video itself, over its own connection. The VPN of this computer does not cover it, and the service sees the home IP. With screen mirroring the video comes to this computer first, through its exit."],
    b: ["Για μία συσκευή πρόσθεσε κανόνα στο Firewall: τη διεύθυνσή της, μία υπηρεσία και διάρκεια. Το casting δεν χρειάζεται την «Πρόσβαση στο τοπικό δίκτυο» του προφίλ, που ανοίγει όλες τις συσκευές. Ο κανόνας δεν ανοίγει την αυτόματη αναζήτηση συσκευών, οπότε κάποιες εφαρμογές ίσως δεν δείχνουν την τηλεόραση.", "For one device, add a rule in Firewall: its address, one service and a duration. Casting does not need “Access to the local network” of the profile, which opens every device. The rule does not open the automatic search for devices, so some apps may not list the TV."],
    c: ["Μια τηλεόραση έχει την IP μιας εξόδου μόνο όταν συνδέεται η ίδια, με δικό της WireGuard. Αν χρησιμοποιεί μόνο το DNS της πύλης παίρνει φίλτρα, αλλά κρατά την οικιακή IP.", "A TV has the IP of an exit only when it connects itself, with a WireGuard of its own. One that uses only the DNS of the gateway gets the filters but keeps the home IP."],
  },
  {
    title: ["Εξηγήσεις και μοντέλο σε αυτόν τον υπολογιστή", "Explanations and a model on this computer"],
    a: ["Το «Εξήγησέ το» στις Λεπτομέρειες λέει τι σημαίνει η κατάσταση και το «Σύγκριση εξόδων» πώς διαφέρουν οι έξοδοι. Τα κείμενα βγαίνουν από σταθερούς κανόνες, χωρίς Internet και χωρίς μοντέλο.", "“Explain this” in Details says what the state means, and “Compare exits” how the exits differ. The texts come from fixed rules, without the Internet and without a model."],
    b: ["Αν τρέχεις ήδη δικό σου μοντέλο εδώ, μπορείς να δηλώσεις τη διεύθυνση και το όνομά του στις Ρυθμίσεις. Παίρνει μόνο κωδικούς και αριθμούς. Το κείμενό του εμφανίζεται χωριστά, μπορεί να κάνει λάθος και δεν αλλάζει ούτε επιλέγει τίποτα.", "If you already run a model of your own here, you can give its address and name in Settings. It gets only codes and numbers. Its text is shown apart, it may be wrong, and it changes and selects nothing."],
  },
  {
    title: ["Παύση και αυτόματη σύνδεση", "Pause and automatic connection"],
    a: ["Παύση για 5, 15 ή 30 λεπτά υπάρχει μόνο σε προφίλ όπου έχεις επιλέξει «Απόφαση δική μου». Όσο διαρκεί, η κίνηση βγαίνει χωρίς VPN.", "A pause of 5, 15 or 30 minutes exists only in profiles where you have chosen “I decide”. While it lasts, traffic leaves without the VPN."],
    b: ["Ο χρόνος της παύσης μετρά και όσο ο υπολογιστής κοιμάται. Αν ξυπνήσει νωρίτερα, η παύση συνεχίζεται και η κίνηση βγαίνει χωρίς VPN μέχρι την ώρα που γράφει η κατάσταση. Αν ξυπνήσει αργότερα, το VPN συνδέεται ξανά μόνο του.", "The time of a pause also counts while the computer sleeps. If it wakes up earlier, the pause goes on and traffic leaves without the VPN until the time that the state shows. If it wakes up later, the VPN connects again by itself."],
    c: ["Μετά από επανεκκίνηση του υπολογιστή δεν υπάρχει πια παύση, αλλά το VPN είναι κλειστό. Η κίνηση βγαίνει χωρίς αυτό μέχρι να συνδεθείς εσύ ή η αυτόματη σύνδεση.", "After a restart of the computer there is no pause any more, but the VPN is off. Traffic leaves without it until you connect, or until the automatic connection does."],
    d: ["Η αυτόματη σύνδεση σε άγνωστο Wi-Fi ρυθμίζεται σε κάθε προφίλ. Μέχρι να την ανοίξεις δεν γίνεται τίποτα μόνο του. Η σύνδεση μένει και όταν γυρίσεις σε δίκτυο που εμπιστεύεσαι, μέχρι να αποσυνδεθείς. Αν πριν είχες μόνο φίλτρα, μετά την αποσύνδεση τα ανοίγεις ξανά εσύ.", "Automatic connection on unknown Wi-Fi is set in each profile. Until you turn it on, nothing happens by itself. The connection stays when you are back on a network you trust, until you disconnect. If you had only filters before, you turn them on again yourself after that."],
  },
  {
    title: ["Τι αποθηκεύεται", "What is stored"],
    a: ["Προφίλ και ρυθμίσεις μένουν σε αυτόν τον υπολογιστή. Τα κλειδιά είναι κρυπτογραφημένα αρχεία, και αυτό που τα ανοίγει το φυλάει το λειτουργικό. Δεν υπάρχει καταγραφή των σελίδων που ανοίγεις.", "Profiles and settings stay on this computer. Keys are encrypted files, and what opens them is kept by the operating system. The pages you open are not recorded."],
    b: ["Το ιστορικό μετρήσεων είναι κλειστό μέχρι να το ανοίξεις και έχει μόνο αριθμούς. Τα αποτελέσματα του τεστ ταχύτητας κρατούν και ποιος server και ποια έξοδος μετρήθηκε.", "The history of measurements is off until you turn it on, and it holds numbers only. The results of the speed test also keep which server and which exit was measured."],
  },
  {
    title: ["Κλείσιμο παραθύρου και έξοδος", "Closing the window and quitting"],
    a: ["Το κλείσιμο του παραθύρου δεν αποσυνδέει. Η προστασία ανήκει στην υπηρεσία και συνεχίζει. Για να σταματήσει πάτησε «Αποσύνδεση».", "Closing the window does not disconnect. Protection belongs to the service and goes on. To stop it, press “Disconnect”."],
  },
];

const GUIDES: readonly HelpTopic[] = ["getting-started", "exit-server", "gateway", "recovery", "privacy", "wireguard-apps"];

export default function Help(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const [text, setText] = useState("");
  const wanted = useUi((s) => s.topic);
  const sentTo = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    const topic = sentTo.current;
    if (!topic) return;
    app.ui.set({ topic: null });
    topic.open = true;
    topic.scrollIntoView({ block: "center" });
    topic.querySelector("summary")?.focus();
  }, [app, wanted]);
  const query = normalizeName(useDeferredValue(text));
  const at = lang === "el" ? 0 : 1;
  const found = TOPICS.filter((topic) => !query || query.split(" ").every((word) => Object.values(topic).some((both) => normalizeName(both.join(" ")).includes(word))));
  const keys: [keyof typeof T & `k.${string}`, ReactNode][] = [
    ["k.search", <Keys key="1" all={[COMMAND, "K"]} />],
    ["k.pages", <Keys key="2" all={[COMMAND, "1–6"]} />],
    ["k.settings", <Keys key="3" all={[COMMAND, ","]} />],
    ["k.size", <Keys key="8" all={[COMMAND, "+", "−", "0"]} />],
    ["k.arrows", <Keys key="4" all={["↑", "↓", "←", "→"]} />],
    ["k.open", <Keys key="5" all={["→", "←"]} />],
    ["k.enter", <Keys key="6" all={["Enter"]} />],
    ["k.escape", <Keys key="7" all={["Esc"]} />],
  ];
  return (
    <>
      <div className="help-search">
        <Search size={18} aria-hidden="true" />
        <TextField label={t("search")} hint={t("searchHint")} inputMode="search" value={text} onChange={(e) => setText(e.target.value)} />
      </div>
      <Group title={t("topics")}>
        {found.length ? (
          <div className="help">
            <div>
              {found.map((topic) => {
                const { title, ...rest } = topic;
                return (
                  <details key={title![1]} ref={wanted === title![0] ? sentTo : undefined} open={query !== "" && found.length <= 2}>
                    <summary>{title![at]}</summary>
                    <div>
                      {Object.values(rest).map((both) => (
                        <p key={both[1]}>{both[at]}</p>
                      ))}
                    </div>
                  </details>
                );
              })}
            </div>
          </div>
        ) : (
          <EmptyState compact title={t("none", { q: text })}>
            {t("noneText")}
          </EmptyState>
        )}
      </Group>
      <RecoveryCommands />
      <Group title={t("keys")}>
        <dl className="box pairs">
          {keys.map(([key, combination]) => (
            <div key={key}>
              <dt>{combination}</dt>
              <dd>{t(key)}</dd>
            </div>
          ))}
        </dl>
      </Group>
      <Group title={t("guides")} text={t("guidesText")}>
        <div className="row">
          {GUIDES.map((topic) => (
            <Button key={topic} icon={<ExternalLink size={16} aria-hidden="true" />} onClick={() => void app.actions.run("help", () => app.agent.bridge.openHelp(topic))}>
              {t(`g.${topic}`)}
            </Button>
          ))}
        </div>
        <FailureOf name="help" />
      </Group>
    </>
  );
}

function Keys({ all }: { all: string[] }): ReactElement {
  return (
    <span className="keys">
      {all.map((key) => (
        <kbd key={key}>{key}</kbd>
      ))}
    </span>
  );
}
