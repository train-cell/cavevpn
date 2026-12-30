# DNS and local filters

[Ελληνικά](../el/dns.md)

Every program asks for a name before it opens a page. With local filters on, Cave VPN answers these questions on your computer. Names on a list you turned on get no address. All others go encrypted to the DNS provider you chose.

This works on Linux, macOS and Windows. On macOS and Windows it has run only on hosted machines, and only without a VPN. Filters together with an exit have been tried on Linux only.

## What you decide

- **The provider.** Quad9, Mullvad DNS or Cloudflare. Nothing changes before you choose one. The provider sees the names you look up and the address they come from: your own without a VPN, the one of the exit with it.
- **The lists.** Ads, trackers, phishing, malware and your own names. Small starter lists for ads and trackers come with the app. The files for phishing and malware are only placeholders, so download a list for these two. Nothing is downloaded by itself. After 30 days a list counts as old, one for phishing or malware after 7, and the app says so. It filters as before until you press "Update".
- **Exceptions.** A name on a list for ads or trackers can be allowed for up to 24 hours. Names on a list for phishing or malware cannot. An exception ends on time also when the clock is set back or the computer starts with an old one. After a sudden loss of power it can last up to a minute longer.

"Why is it blocked?" shows which list and which rule stopped a name. It looks at the lists on your computer and asks nobody.

## What you can rely on

- Questions leave only encrypted, and only to the provider you chose. When it does not answer, names stop working. Nobody else is asked instead.
- Answers are checked with DNSSEC.
- The app says that filters work only after it looked up an allowed name, a blocked name and a random one, over the same address your programs use.
- No name is written to a log or to the measurements. Only totals are counted.

## What filters do not do

- They do not hide your address. Only a VPN exit does.
- They stop whole names, not parts of a page.
- A browser that uses its own encrypted DNS does not ask your computer, so its questions pass the filters. Turn that off in the settings of the browser.

## Another DNS program on the same computer

| System | Address of Cave VPN |
|---|---|
| Linux | `127.0.77.1`, which no other program normally uses |
| macOS, Windows | `127.0.0.1` and, when it is free, `::1` |

When another program already holds the first address, Cave VPN says that the DNS port is in use and changes nothing. The other program keeps working. When only `::1` is taken, Cave VPN works without it, and the system is never sent there.

## Docker on Linux

With local filters on, a container gets names only when it is in a Docker network of its own. Your filters then apply to it too. Compose creates such a network by itself. By hand:

```sh
docker network create mynet
docker run --network mynet ...
```

Containers of the default network, which is what `docker run` uses without `--network`, reach the Internet but find no names. They ask your router directly, and Cave VPN stops that question. The resolver of Cave VPN answers only programs of this computer, so it cannot take over for them. Joining a running container to another network did not help in our test. Start it again in the new one.

Without local filters, names work in both kinds of network while the VPN is on.

## When something does not work

| What the app says | What it means |
|---|---|
| The DNS port is in use | Another DNS program holds the address. Stop one of the two. |
| Unbound is missing, or does not work | Local filters need the program Unbound. It comes with the packages, so install Cave VPN again. A package that somebody built without Docker does not contain it. |
| Protected DNS could not be confirmed | The provider does not answer from this network. Some networks block encrypted DNS. Try another provider or another network. |
| No answer to a DNS question came in time, or the DNS provider does not answer, while the VPN is on | Pages may not open, because names are answered late or not at all. The VPN itself works and stays on. It goes back to normal by itself when names are answered again. If that takes long, choose another provider. |

`sudo cavevpn doctor` shows which Unbound is used, its version and whether it runs. On Windows, run `& "$env:ProgramFiles\Cave VPN\cavevpn.exe" doctor` in a terminal with administrator rights.

How it is built, with measurements: [ADR-0005](../adr/0005-desktop-resolver.md). Where the lists come from, and their licences: [ADR-0006](../adr/0006-filter-lists.md).
