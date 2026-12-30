# ADR-0005 · DNS and filters on the computer

Ελληνικά: [docs/el/adr/0005-desktop-resolver.md](../el/adr/0005-desktop-resolver.md)

Status: accepted. First version 2026-12-28, new decision about filtering on the desktop 2026-12-29.

## Decision

1. **Unbound (BSD-3-Clause) encrypts and validates.** It sends every question with DNS over TLS to the provider that the person chose, checks the certificate with its name, and does DNSSEC validation. There is no way out without encryption, and no fallback to another resolver.
2. **On the desktop a small relay in front of Unbound applies the filters.** Applications ask the relay on port 53 of this computer. The relay answers "blocked", or passes the question and the answer on unchanged.
3. **On the gateway and the exit server the filters stay in Unbound** as response policy zones (RPZ). There, memory and start time bother nobody.

## Why the desktop changed

The lists that a person downloads have between 10,000 and 870,000 names. With the filters inside Unbound, every change of a rule stops DNS for seconds.

Measured with Unbound 1.26.3 in a container (Debian trixie, Apple M5 Max, arm64). Each rule covers the name and everything below it. A: filters in Unbound. B: relay in front of Unbound.

| Rules | Design | File from list | Start from disk | Memory | Pause on a change | p50 | p99 | Questions/s |
|---:|---|---:|---:|---:|---:|---:|---:|---:|
| 0 | A | | 13 ms | 21 MB | 5 ms | 4 µs | 5 µs | 412,000 |
| 0 | B | | 16 ms | 30 MB | 5 ms | 8 µs | 75 µs | 153,000 |
| 100,000 | A | 58 ms | 695 ms | 143 MB | 785 ms | 5 µs | 10 µs | 359,000 |
| 100,000 | B | 38 ms | 13 ms | 32 MB | 5 ms | 8 µs | 59 µs | 148,000 |
| 300,000 | A | 176 ms | 2.36 s | 387 MB | 2.64 s | 4 µs | 11 µs | 339,000 |
| 300,000 | B | 122 ms | 25 ms | 38 MB | 5 ms | 8 µs | 70 µs | 153,000 |
| 1,000,000 | A | 559 ms | 8.37 s | 1,243 MB | 8.97 s | 5 µs | 40 µs | 266,000 |
| 1,000,000 | B | 615 ms | 48 ms | 56 MB | 5 ms | 11 µs | 124 µs | 128,000 |

What the columns mean:

- **File from list.** From the downloaded text to the finished file on the disk. This happens once per download.
- **Start from disk.** From the finished file (a zone for A, an index for B) to the first correct answer to a blocked and to an allowed name. For B this includes the check that the whole file is intact.
- **Pause.** The longest time without an answer. Below about 5 ms the measurement tells nothing apart, because the test questions are that far from each other. "5 ms" means "no pause was seen".
- **p50, p99.** Names that are already in the cache, so only the way inside the computer.

**What B costs.** Every question goes through one more process. That adds 3 to 6 µs to the median and up to 85 µs to p99, and the highest rate drops to half or less. A computer asks a few dozen questions per second, so nobody notices it.

An earlier measurement of A with Unbound 1.20 (Alpine), before the relay existed:

| Rules | Start | Memory | Pause |
|---:|---:|---:|---:|
| 100,000 | 1.06 s | 139 MB | 1.24 s |
| 300,000 | 3.52 s | 391 MB | 3.09 s |
| 1,000,000 | 9.6 s | 1,270 MB | 8.93 s |
| 1,000,000, two threads | 9.16 s | 1,280 MB | 5.02 s |

To measure again:

```sh
CAVEVPN_BENCH=1 tools/lab-engine/run.sh go test -v -timeout 20m -run CompareFilterDesigns ./internal/resolver
```

## How the relay stays safe

- **Without rights.** The agent takes port 53 and hands the sockets to a separate process with an account of its own (`cavevpn-dns` on Linux, `_cavevpndns` on macOS, Local Service on Windows). That process has no capabilities, no core dumps, no environment of the agent, no secrets, and no access to the channel of the agent. It gets the rules through a pipe and ends when the pipe closes. On Linux and macOS it stops at once if it is started as root.
- **Windows.** Handing sockets to a process of another account is not simply supported there. So the relay takes port 53 by itself, which needs no special right. The price is that the port is free for a moment when the relay restarts. The relay has run this way on a hosted Windows Server 2025. Nobody has tried yet what happens when another program takes the port in that moment.
- **A maintained parser.** `golang.org/x/net/dns/dnsmessage` (BSD-3-Clause), with fuzz tests for messages, the control channel and lists.
- **It invents no answers.** What it cannot read, it neither passes on nor answers. Without Unbound behind it, it stays silent.
- **It checks where an answer leads.** CNAME, DNAME, HTTPS and SVCB.
- **It closes, it does not open.** A damaged index does not replace the one before. If the relay dies, names stop working until it is back and has been checked. Except on Windows, the agent holds the port, so nobody else can answer in its place.
- **It counts totals only.** No name goes into a log or a metric.

## The same result as RPZ

A test sends 3,750 questions to both designs and compares every decision. It uses random lists, exceptions, capital letters, punycode, subdomains and redirects. All decisions agree.

```sh
tools/lab-engine/run.sh go test -v -run 'PolicyZones|ServiceRecords' ./internal/resolver
```

| Intended difference | Reason |
|---|---|
| The relay also blocks an HTTPS or SVCB record that leads to a blocked name. | RPZ looks only at CNAME and DNAME. A browser follows the other two as well. |
| An exception ends inside the relay at the right time. | With RPZ a new zone has to be written when it ends. |

## Other rules

- Every change of the provider, the profile or the exit starts a new Unbound with an empty cache. The relay moves to it when it answers, and the old one closes afterwards. No question is lost, and no cache passes to another profile.
- The order of the categories: malware, phishing, personal rules, trackers, ads. Exceptions exist only for trackers and ads.
- The check uses the address that applications use. It asks for an allowed name, a blocked one, and a random one that no cache knows. The reason of a failure is exact: the port is taken, the program is missing, the filter does not block, the provider cannot be reached, no answer came in time, the certificate is wrong, or DNSSEC failed.
- When no answer comes, a process with the account of the resolver connects to the provider and sees who answers. The agent itself cannot do this behind an exit, because the guard lets only that account reach a DNS provider. In earlier versions a wrong certificate looked there like a provider that does not answer.
- After false signatures Unbound refuses names for a minute, even when the provider or the clock is right again. A refusal counts only when a new Unbound confirms it.
- On Linux the relay listens only on `127.0.77.1`. If it listened on `::1` too, another program could take that address while the service is stopped, and the system would send its questions there. On macOS and Windows `::1` is used as well, if it is free. The system is told only about addresses that we hold.
- The ports are taken before the guard is planned. So the guard knows the DNS address, and a port that is taken shows before anything changes.
- Unbound prefers IPv4 to the provider. In the lab, with IPv6 that leads nowhere, the first names took 0.3 to 8.6 s. With IPv4 first they take 0.3 to 0.5 s. Without IPv4, IPv6 is used at once.
- On Linux, Unbound trusts the certificate authorities of the system, so the package needs `ca-certificates`.

## Alternatives we rejected

- **Filters inside Unbound on the desktop too.** See the table.
- **Only the resolver of the system.** It does not behave the same on the three systems.
- **dnsmasq.** It does not speak DNS over TLS to the provider.
- **A resolver inside the relay.** It would put network access and validation into a second program.

## Packaging

The package needs Unbound and the account without rights. `scripts/desktop/unbound` builds the program for all three systems from the same sources of Debian, with their security fixes. The one for Windows is built on Linux. The one for macOS needs the compiler of Apple, so it is built on a Mac from an archive with those sources. Both contain OpenSSL and need nothing else beside the system. On macOS and Windows the service uses only the program of the package. On Linux it first uses `/usr/libexec/cavevpn/unbound` of the package and then `/usr/sbin/unbound` of the system, and only if nobody but the administrator can change it. The status of the service and `cavevpn doctor` say which of the two it is, and its version. If Unbound or the account is missing, local filters show as unavailable with the reason.

## What is still open

| System | What has run | What has not run |
|---|---|---|
| Linux arm64 | The package with its own Unbound on Ubuntu and Fedora, with port 53, the filters of the relay, DNSSEC and DNS over TLS | |
| Linux x86_64 | The package with its own Unbound on Ubuntu and Fedora, on a hosted computer | |
| macOS arm64 | The package with its own Unbound on hosted virtual Macs with macOS 26 and macOS 15: filters without a VPN, port 53, a violent end of Unbound | Filters together with an exit |
| Windows x64 | The package with its own Unbound on a hosted Windows Server 2025: filters without a VPN, port 53, a violent end of Unbound | Filters together with an exit, Windows 11 |

Each of these runs looks up a name on the list for ads and one that is on no list, and captures at the network card what leaves. No question may leave without encryption, and everything has to be as before when the filters are off again.
