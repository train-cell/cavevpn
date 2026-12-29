# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- `cavectl doctor` says when another network of the machine has the addresses of the tunnel.
- Desktop app with a real window, a tray icon that shows the state at a glance, and one notification per problem. It opens with the last known state marked as not confirmed, survives a restart of the service, and never changes the VPN when it closes.
- A new interface in Greek and English, in dark, light and high contrast colours. The main window says in words and signs what is protected right now, and it shows nothing green that the service has not confirmed. When the service does not answer, it says that it cannot confirm the protection.
- Connecting to the last or preferred exit takes one press from the start of the app. Choosing another exit first shows both, the active one and the chosen one.
- A globe with 250 countries and territories and 5,508 cities that works without the Internet, with a flat map and a list that offer the same. Places are found in Greek and English, with or without accents. It draws only when something changes.
- Pages for profiles, filters, firewall, devices and gateway, measurements, recovery, settings and help. A change of protection shows its effect before it is applied and goes back by itself when nobody confirms it.
- Joining a home gateway and managing its devices from the app. The gateway asks for the password again before a critical action, and the app never stores it.
- Everything works by keyboard and screen reader, at 400% zoom, with reduced motion and with the colours of the system.
- A demo build that plays every state without touching the network. It always says that it is a simulation, and its code cannot get into a release.
- A benchmark that measures any build of the interface from the outside, and a budget that fails when starting, searching, dragging, resting or memory get worse.
- Strict and combined protection are offered only on a computer that can keep them. Elsewhere the app says why, also before connecting with a profile that asks for them, and never chooses something weaker by itself.
- Libraries for WireGuard profile parsing, policy rendering, DNS rules, SQLite storage, recovery journal and gateway enrollment, with unit tests.
- Versioned JSON Schema contracts shared by Rust, Go and TypeScript.
- Linux: real tunnels, routes, resolver settings and a firewall guard, with NetworkManager or systemd-resolved. The guard survives a crash and loads before the network after a restart.
- Linux: a new tunnel is checked before applications may use it, and no packet of theirs leaves in the meantime.
- macOS: WireGuard inside the agent and a guard in a firewall anchor of its own. It has not been tested on a real Mac yet.
- Windows: a service, a tunnel through the signed WireGuard driver, and a guard in the Windows Filtering Platform that also holds while Windows starts. It has not been tested on a real computer yet.
- macOS and Windows: only the person who installs Cave VPN may use the app at first, not everybody on the computer. When it is not clear who that is, nobody is let in and the installer prints the command.
- Keys are stored encrypted with a key of the operating system. A locked store is reported, and keys are never written in the clear.
- A lab that runs the real Linux adapter on Ubuntu and Fedora and captures packets on the provider's side.
- A background service that owns the connection. It writes down every change before making it, so after a crash at any step it knows what to undo or go on with. It says "protected" only after it checked the tunnel, the routes, DNS and the guard, and goes back to "checking" when a check gets old.
- `cavevpn status` says in the terminal what the window and the tray show at that moment.
- `cavevpn doctor` shows what is in place, and `cavevpn recover` gives the network back. Both work without the app, without the service and without the Internet, in Greek and English.
- Local filters for ads, trackers, phishing, malware and your own names, answered on this computer. Other questions go encrypted to the DNS provider you choose. "Why blocked?" names the list and the rule without asking anybody.
- Filter lists you can download, with their source, licence and date. A damaged or shrunken list never replaces the one that works.
- Local filters work beside another DNS program on the same computer. If the port is taken, the app says so and changes nothing.
- WireGuard files can be checked before they are saved. Commands inside them are refused.
- Exits can be compared by the time of a real WireGuard handshake, measured only when you ask.
- Rules per network, exceptions for devices next to you that end by themselves, and changes that are taken back when you do not confirm them within 60 seconds.
- The privacy page lists every call to the outside, with its reason, its time and how to stop it. A test compares the list with the code of the service.
- An administrator can put a profile in place with `cavevpn-agent manage`. Everybody on the computer may use it, and nobody can save or connect one with less protection.
- An explanation of the current state and a comparison of the exits that a profile accepts, written by fixed rules. If you run a language model on this computer yourself, it can add its own words beside them. This is off at first, the model gets no names or addresses, and its answer changes nothing.
- Every reason and every missing requirement has a text in both languages that says what is wrong and what helps.
- Disposable container lab for WireGuard, nftables and Unbound tests.
- Measurements of the running connection that never leave the computer: traffic, latency, DNS questions, health checks and the agent's own use. History is off until you turn it on and stays under 32 MiB. You can stop it and delete it separately. A diagnostics report is shown in full before you save it.
- Updates that are signed, installed next to the running version and taken back when they do not work. They stay off until the project has a signing key.
- Third-party notices now carry the full licence texts and copyright lines, read from the locked sources. A check fails when a dependency brings a licence that is not allowed, and another one searches the finished packages for build tools that must stay behind.
- Home gateway for Ubuntu and Debian. Each group of devices gets a path of its own, through the house or through an exit, with its own name service and filters. A path that fails stays closed and never falls back to the house. Installing the package changes nothing on the network of the machine.
- Your own exit server from the same package. The app shows the command, both sides compare a fingerprint, and the private key never leaves your computer.
- `cavectl` in Greek and English for both roles. Setup shows every change first and goes back by itself when it is not confirmed from a new SSH connection. `cavectl doctor` works without a network and says what to do.
- Devices join a gateway only after both sides compared their codes. A revoked key stops at once and is not accepted again.
- Join and manage a gateway from the app, over your own SSH. Tried on Linux, not yet on macOS. On Windows the app cannot open the panel.
- The name service of a gateway runs under an AppArmor profile of its own, and `cavectl doctor` says when the profile is missing.
- Guides for a gateway and an exit server, in Greek and English.
- Admin panel of the gateway in Greek and English: where each group goes out, devices and invitations, paths and exits, filters and exceptions, local access, activity, settings and backups. Every change shows its effect first and waits for a confirmation with the gateway's own countdown. It works by keyboard and screen reader, in light, dark and high contrast colours.
- Linux: one package for Ubuntu and Debian and one for Fedora, with the app, its service, the guard and the resolver. An update keeps the connection, and a removal gives the network back first, or stops and says why.
- Linux: a resolver of our own, Unbound 1.26.3 with OpenSSL 3.5.10, built from Debian's sources. The packages do not touch the DNS service of the system. Its security updates come with Cave VPN.
- The details show the last action with its step and its ID. The command `cavevpn status` shows the same one, so both can be compared.
- The profile of the administrator shows who set it and has a lock on every part. When another profile protects less, the app names the setting that is in the way and what is asked for.
- "Explain this" opens the explanation from where a state shows its reason, and "Compare exits" from the list of places. The words of a model stand below the ones of the rules, with its name and a warning, and nothing in them can be pressed.
- Measuring, comparing and adding exits is possible in small windows too, from the list of places.
- Somebody who may not use the service yet sees the line an administrator has to run, and gets in by itself afterwards.
- `packages.json` says for every package which system and processor it is for, what it needs there, and that it is not signed.
- `tools/release_check.py` refuses to call packages a release while a proof is missing, and names it. `RELEASING.md` describes the steps.

### Changed
- The gateway gives the memory of a password check back at once. Before, it kept up to 130 MiB for minutes.
- Approving, revoking and moving a device ask the kernel for its connections once for each way out instead of twice, and for all ways out at the same time.
- The admin panel of a gateway stays open when one of its pages cannot be loaded, for example right after an update, and shows that page as soon as it can.
- The project is now called Cave VPN.
- An exit that carries only one address family no longer looks as if it carried both. The check names the family that has not answered yet.
- An exit with two DNS servers works when one of them is silent.
- An exit that stops answering is noticed after about 15 seconds instead of up to a minute. This adds no traffic, and an idle tunnel is left alone.
- Local filters start in about half a second also where IPv6 leads nowhere.
- A profile that is changed during a pause applies when the pause ends, also after a restart. Before, the pause ended with the old profile, so "strict" was shown and not in force.
- When a change is not confirmed in time and the connection is lost meanwhile, the connection goes back to the old profile too, not only the stored settings.
- An exit, a blocked name or an exception that you remove is gone from the copies of the database too, not only from the database. The administrative record is never copied.
- Behind an exit, a DNS provider with a wrong certificate is named as such. Before, the guard stopped the question that tells the reasons apart, and the app said that the provider does not answer.
- While the connection is tried again, the exact reason stays visible next to the general one. It is forgotten when you choose another exit.
- With strict protection, an exit that is known by its name and does not answer is no longer called a missing network after the first attempt.
- "Check again" starts the next attempt at once when the connection is waiting for it.
- Names work again at once when a DNS provider with false signatures is replaced by the true one, or when the clock of the computer is right again. Before, they were refused for up to a minute more.
- Local filters notice at every check when the DNS provider is gone. Before, the resolver could conclude the answer from earlier ones, and the check passed.
- "Protect me on unknown Wi-Fi" also starts on a network that has no router to recognise it by. It waits five seconds for one.
- Linux: a device you allow on the local network is reachable at once. Before, it only was after the next connection.
- A rule for the local network counts only on the network it was given for, because the same address belongs to another device elsewhere. Rules from before name no network, so they open nothing any more. The list says so, and you can add them again.
- When an exit is refused or a change is taken back, the end is told only after the state and the settings are right again. Before, a window could show the refused exit for a moment, or its next request was turned away as outdated.
- Disconnecting while the record for the recovery is damaged no longer shows "disconnecting" for ever.
- The main button stays inside the country or city you picked. When no exit there meets the profile, the app says what is missing. Before, it still offered the preferred exit, which could be in another country.
- A preferred exit that is turned off or has expired is named with the reason. Before, the app offered the recommended exit instead, wherever it was.
- When another window or program removes the exit you selected or are editing, the app says so and selects nothing in its place.
- Two exits that share a name get the end of their ID behind it. A new exit whose name was taken says under which name it was saved.
- An exception or a firewall rule that ends leaves its open page at that second, and the answer under "Why is it blocked?" turns with it. Before, the list of rules kept it until you opened the page again.
- The list of rules follows at once when the computer changes network, also with the VPN off. Before, a rule from home was still shown as in force elsewhere until you opened the window again.
- Access to the local network can be taken back at any time and ends at once, also while the connection is stopped or being made. It needs no new connection. What was open at home is closed on another network, with or without a connection.
- In strict mode the guard is set before anything else when the service starts, and it is watched and put back also while no connection can be made. Before, a guard that was lost stayed lost until the first attempt had come far enough.
- macOS and Windows: a trusted network is recognised also when its router answers late. Neither system announces that answer, so the service looks again.
- macOS: the service no longer takes the answers to its own questions about routes for changes of the network, which kept it busy without end.
- Linux: a connection waits for the disk 5 times instead of 10, a change of the exit 4 times instead of 7. Changes that are known from the start are recorded together, and still before the first of them happens. In the lab the median until the tunnel is checked fell from 44 to 36 ms, and with a busy disk from 196 to 114 ms. macOS and Windows record the same way, not measured there.
- The guard no longer lets all ICMP and ICMPv6 through. Only what finding neighbours needs may pass.
- Text for a reason code comes from one table, so the app, the recovery program and the documentation say the same.

### Fixed
- The ring around the chosen exit is there also when exits stand together under one sign on the map. Only a colour told it before.
- Keyboard and screen reader: the focus no longer falls back to the top of the page after cancelling, pausing, clearing the selection, closing the card of a place or a message, or when a row of the list goes away. It goes to the next useful control.
- Keyboard: the down arrow right after typing enters the list that belongs to the text, not the one before.
- Close up, the map ends softly above the panel, and the legend and the coordinates stay readable over land.
- While a connection opens, the panel names the exit it goes to and the map marks it with a dashed line. Before, neither said where it was going.
- No text of the state or of the connection panel is cut any more, also in the smallest window. The advice for the first exit ended in dots.
- The gateway at home stands once in the list, under "Home", and no longer again under the exits without a location.
- When somebody sets the clock of the computer back, the window no longer shows more time for an exception, a rule or a pause than the service gives it. The service always ended them in time.
- Times in the app and in the gateway panel follow the computer to another time zone while the window is open. They kept the zone of the start.
- In the hour that comes twice when the clock goes back, a time says which of the two it is, for example "03:30 (UTC+3)". The history had two rows with the same time.
- macOS and Linux: the map is sharp again as soon as the window goes to a screen with another density. It stayed blurred, or drew more than needed, until something on it changed.
- A block because the exit does not answer says that it ends by itself when the exit answers.
- Turning movement off, in the app or in the system, also ends a flight of the map that is under way. It went on to its end before.
- A word of a newer service that this app has no text for no longer empties the window. A plain sentence stands in its place.
- Full protection on a gateway no longer closes because one answer of the encrypted name service was late or lost. It asks again at once. When the name service is down for longer, open connections go on and only new names do not open. The path still closes when the exit itself does not answer.
- The overview of a gateway says when the encrypted name service does not answer. Before, it said that everything is in order.
- After "Disconnect" and after "Cancel" the window and the tray offer the exit that was used last again. With several exits and a profile that prefers none, the app asked for the exit before every connection. The app remembers it only while it runs, and drops it when the exit is gone or the profile does not allow it.
- The help on casting advised opening the whole local network first. It now names the rule for one TV, and says that a TV usually fetches the video itself, outside the VPN of this computer. The movie help says what you can do when a service refuses VPN connections.
- Gateway panel: when the gateway is updated while the panel is open and speaks a version that the panel does not know, the panel stops and says so. A change that was on its way then is no longer sent a second time by itself.
- A working connection is not cut any more because names are answered late or the DNS provider is silent. The app says that names are late, and the VPN stays on. Only wrong answers or a silent tunnel end it.
- When an exit dies, the app says that the tunnel brings no answer. After 15 seconds it used to blame DNS.
- Local filters: when a fast line suddenly gets slow, names keep working. They could stop for 10 seconds and more. A DNS provider that is only slow is no longer accused of false signatures.
- With local filters the measurements showed a latency of a few milliseconds on any line. That was the time this computer needed. Now there is no number where none was measured.
- When the background service breaks, its log names the place and no longer the values it worked with. The first bytes of a key could be among them.
- When an exit never answers, the app says so. It used to say that the connection was lost and comes back by itself, although there had never been one.
- Deleting a profile, an exit or a rule also removes its name and addresses from the record of earlier changes and from every copy of the database. The same happens when an exception ends by itself.
- The first seconds of traffic after connecting are counted when no window is open. The number of DNS questions no longer takes a minute to appear.
- Linux: a change of the exit no longer stops for five seconds. The service threw away the handshake it had just begun with the new exit, and WireGuard asks again only after that time. In the lab, with an exit 40 ms away, it happened at the first or second change. Now every change took less than a quarter of a second there.
- The tray no longer shows words that were written for the state before. A window that froze at that moment could have left "External exit active" next to the sign for a block.
- Linux: containers and virtual machines keep their connection while the VPN is on. They go out through the tunnel, the computer reaches them, and published ports work, without an exception. Before, not even two containers of the same Docker network reached each other. A bridge with a real card in it still counts as the local network.
- A hidden window whose screen was unplugged opens on a screen that is still there. Linux did this by itself; on Windows and macOS it has not been tried on a real computer.
- With the contrast themes of Windows, small icons such as the one of the search follow the colour of the text beside them. Two of them were hard to see.

### Security
- With several people on one computer, only the person who made a change can keep it or take it back, or the administrator. Before, somebody else could lower a protection that you had just raised. Others are told only that a change waits and until when.
- The place you call home, and the language model on this computer with its answers, belong to your account. Other people on the same computer do not see them.
- The admin panel of a gateway needs a second secret with every request. Before, a program on another port of `localhost` could get the session cookie from your browser when you opened a page of it, and manage the gateway with it.
- Restoring a backup names the devices the gateway does not know and lets them in only when you say so. Before, somebody who could change the file could add a device of their own. For scripts there is `--accept-unknown-devices`.
- Restoring a backup also shows each known device that would come back with another name, group or address, and asks about it. Before, somebody who could change the file could give a guest's device the place of yours without a word.
- Password guesses that reach a gateway at the same moment count one by one. Before, all of them were tried before the first wait.
- The package of the gateway now names the desktop app's package correctly as one it cannot share a machine with.
- An exit can no longer open a connection to this computer. Before, it reached every program that listens on all addresses, such as a development server or a shared folder, also when the local network could not. This holds in every profile, for IPv4 and IPv6, and covers containers, virtual machines and the local network behind the computer. Answers still come in, and so do the messages that find the right packet size.
- Windows: the setup copies the programs to the program folder of Windows and the service runs only from there. Before, a service with every right ran from the folder it was unpacked in, where any program of the person could exchange it.
- Windows: `cavevpn status`, `doctor` and `recover` believe only a service that the system owns. Before, another program could take its name while it was not running and answer in its place. The app already checked this.

### Removed
- `install-gateway.sh` and `install-exit.sh`. `cavectl setup` and `cavectl exit init` replace them.
- The first interface, whose states, exits and measurements were fixed examples.
- `cavevpn-linux-agent` and the old adapters, which ran `wg`, `ip`, `nft`, `pfctl` and a Windows helper as separate programs.
- The Windows helper that reported a guard without adding a single filter.
