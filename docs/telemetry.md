# Measurements and privacy

Ελληνικά: [docs/el/telemetry.md](el/telemetry.md)

Cave VPN measures the connection for the person who uses it. The numbers stay on the computer. There is no collector, no analytics, no crash upload and no call to the authors.

Most of this page is about the app on a computer. A home gateway counts for itself: [the gateway](#the-home-gateway).

## What is kept, and for how long

| Level | Default | Content | Ends |
|---|---|---|---|
| Current session | on | Numbers of the running connection, in memory | When the connection ends |
| History | off | The same numbers per minute and per hour, in `history.db` | Minutes after 24 hours, hours after 7 days |
| Speed tests | only when you press "Measure" | The last result of each way. With history also in `history.db`, encrypted | In memory: when the service ends. In the file: after 7 days, or with "Delete history" |
| Action log | **on** | The time, kind, role, result and reason of each change, in the database of the service. No name, no address | After 7 days, or at once when you clear it or switch it off |
| Report | only on request | A short list of settings and codes, shown first | The preview expires after 10 minutes |
| Last operations | on | Kind, start, end and reason of the last 200 connections, pauses and changes, so that the app can say after a restart how they ended | When 200 newer ones came, after 7 days, or when you clear the action log |

- `history.db` lives in the private folder of the service and only the service can read it. Together with SQLite's journal it never grows beyond 32 MiB. A full history is about a tenth of that.
- Stopping and deleting are two separate actions. When history is turned off, nothing more is written from that moment. What is already stored stays readable and keeps expiring after 24 hours and 7 days, also when the service was not running in between: expired rows are removed at the next start, before anything can read them.
- "Delete history" removes the file at once and leaves the switch as it is. SQLite's extra files are deleted with it, and the service checks that none is left. The file is written with a plain journal, so there is no write-ahead log that could keep deleted rows. On an SSD the drive itself may keep old blocks for a while; disk encryption covers that.
- Everything counts from the moment in which a tunnel comes into use. The service reads the counters then, before it says that it is connected. When not even that works within a second, it counts from the first reading that does. What passes between the last reading and the end of a tunnel is not counted: up to 5 seconds with a window, up to 30 without.
- A reading looks back at the time since the one before it, up to 30 seconds. When readings fail or come late, for example because the computer is very busy, the next one covers their time as well. So the amount stays right, and only its spread over that time is an average. After you turn history on or delete it, only the part from that moment on is stored.
- When an exit was seen at a wrong address, that address is kept in the recovery journal until the right one is seen or you accept it. Otherwise a restart would open a connection that has to stay closed. It is the address of the exit and not yours. It is encrypted with a key from the database of the service, and only the service can read either file.
- The action log is separate and has its own switch. Clearing it or switching it off also removes the times of finished connections from the list of operations and from the recovery journal. The daily copy of the settings never holds any of this. The answers to requests are remembered for up to two days, so that a repeated request does not run twice. Clearing the log removes them too.
- When something goes wrong with a measurement, the value is missing. The connection does not notice.

## Why no name or address can get in

Every measurement of a connection belongs to one of the series below and is a number. The code has no field for text, so a server name, a domain or an address has nowhere to go. Reports are lists of fixed codes and numbers, and each field accepts only the values it knows. Anything else becomes `other`. A test feeds made-up names into every input and then looks for them in every output, including the raw bytes of the history file.

The results of speed tests are the one exception. They name the server you chose, the exit and the network. So the service encrypts them before they are written, with a key from its own database, and only the account that measured gets to see them. Logs and reports hold none of this.

## Dictionary

`total` is the amount added during a point's time. `last` is the latest reading. `lowest` is the worst one, so a short failure stays visible. `spread` is a histogram; a point shows its median.

| Name | Unit | Kind | Labels | Source | Reading, with a window / without |
|---|---|---|---|---|---|
| `vpn_tunnel_up` | ratio | lowest | `leg` | tunnel interface | 5 s / 30 s |
| `vpn_handshake_age_seconds` | seconds | last | `leg` | WireGuard | 15 s / 30 s |
| `vpn_transfer_bytes_total` | bytes | total | `direction`, `leg` | WireGuard | 5 s / 30 s |
| `vpn_connect_duration_seconds` | seconds | spread | `outcome` | connection attempts | each attempt |
| `vpn_reconnects_total` | count | total | `cause` | connection state | each reconnect |
| `vpn_probe_duration_seconds` | seconds | spread | `family`, `outcome` | health checks | each check |
| `vpn_probe_failures_total` | count | total | `family`, `outcome` | health checks | each check |
| `vpn_dns_queries_total` | count | total | | resolver statistics | 30 s / 30 s |
| `vpn_dns_blocked_total` | count | total | | resolver statistics | 30 s / 30 s |
| `vpn_dns_lookup_duration_seconds` | seconds | spread | `outcome` | DNS health check | each check |
| `vpn_firewall_drops_total` | count | total | | firewall counters | 30 s / 30 s |
| `vpn_protection_check` | ratio | lowest | `check`, `family` | connection state | each change, and with every reading |
| `vpn_policy_rollbacks_total` | count | total | | policy changes | each rollback |
| `vpn_filter_age_seconds` | seconds | last | | filter lists | 1 h / 1 h |
| `vpn_process_cpu_seconds_total` | seconds | total | `process` | agent process | 30 s / 30 s |
| `vpn_memory_bytes` | bytes | last | `process` | agent process | 30 s / 30 s |

Labels have fixed values: `leg` is `local` for the way to a home gateway and `exit` for the way to an exit server, `direction` is `rx` or `tx`, `family` is `v4` or `v6`, `outcome` is `ok`, `error` or `timeout`, `cause` is `dns`, `exit` or `other`, `check` is `tunnel`, `route`, `dns`, `egress`, `block` or `exit-address`, `process` is `agent`. Together they make 36 series, and there can never be more.

### Failures and missing numbers

A number that is missing is a gap (`null`) and never a zero. Nothing is measured without a connection or filters, and with only the filters on, everything about the tunnel is missing.

| Name | What counts as a failure | The value is missing when | Do this |
|---|---|---|---|
| `vpn_tunnel_up` | 0: the interface of the tunnel is gone | A reading failed, or only the local filters run | Wait, the service makes it again |
| `vpn_handshake_age_seconds` | None. A tunnel without traffic has an old handshake too | There was no handshake yet, or a reading failed | More than about 180 seconds while data flows: see whether the exit is on |
| `vpn_transfer_bytes_total` | None | A reading failed. The next one that works covers its time | Nothing |
| `vpn_connect_duration_seconds` | `outcome` is `error`: the attempt ended with an error or with a block. A cancelled one is not counted | Nobody tried to connect | Read the reason in **Details** |
| `vpn_reconnects_total` | None. It counts how often a lost connection came back, and not one that stayed away | Readings failed. 0 means that they worked and nothing was lost | When it grows, `cause` says what gets lost. Often `exit`: look at the server or the line |
| `vpn_probe_duration_seconds` | None. Failed checks are in the next row | No check got an answer from the exit. With local filters nobody there is asked | Nothing |
| `vpn_probe_failures_total` | `timeout`: no answer in time. `error`: every other failure | Readings failed. 0 means that no check failed | One alone is nothing. Many in a row are a silent exit |
| `vpn_dns_queries_total` | None | The resolver of this computer does not run, for example because the exit or the gateway answers | Nothing |
| `vpn_dns_blocked_total` | None. A name that does not exist is not a blocked one | The same | Nothing |
| `vpn_dns_lookup_duration_seconds` | `timeout`: no answer in time. `error`: every other failure | No check of the DNS ran | [Names that fail](en/dns.md#when-something-does-not-work) |
| `vpn_firewall_drops_total` | None. A dropped packet is no attack | The counters of the firewall cannot be read. **On Windows it is always missing**, because the filters of Windows do not count | Nothing. A drop is the block at work |
| `vpn_protection_check` | 0: the check failed. For `exit-address` only when a wrong address was seen | The check is running, its result is unknown or too old, or the system cannot do it. For `exit-address` also when no service is set, when it does not answer, or when you did not confirm the address yet | Read the reason in **Details** |
| `vpn_policy_rollbacks_total` | None. It counts changes that were taken back | Readings failed. 0 means that no change was taken back | Make the change again and confirm it |
| `vpn_filter_age_seconds` | None. A list counts as old after 30 days, one for phishing or malware after 7. It filters all the same | No list is in use | Update the lists |
| `vpn_process_cpu_seconds_total` | None | The system did not say it. The app and its window are not counted | Nothing |
| `vpn_memory_bytes` | None | The same | Nothing |

What the numbers do not say:

- `vpn_tunnel_up` means the interface exists. It says nothing about the Internet.
- A failed check is not packet loss.
- Dropped packets are not attacks.
- Blocked DNS questions are counted only when the resolver counts them itself. Names that do not exist are never counted as blocked.
- Traffic is counted on this computer's own tunnel. The gateway's way to the exit is not added to it.
- On macOS and Windows the memory of the agent is what its Go runtime holds, because the exact figure needs system libraries.

## How `metrics.summary` answers

| Window | A point covers | Comes from |
|---|---|---|
| `session` | 5 s at first. Long sessions use wider points, so there are never more than 360 | memory |
| `24h` | 5 minutes | minutes |
| `7d` | 1 hour | hours |

- Points start at UTC times. The app shows local time. A change to summer time leaves no hole and no double hour.
- The speed of a point is `8 × value / resolutionSeconds / 1 000 000` Mbps.
- A pause or a restarted counter is a point with the value `null`. So is a failed reading, until the next one that works covers its time. It is never zero and never a spike.
- When somebody sets the clock back, points that would lie in the future are removed. Sleep is a pause.
- `latency` is the round trip of the IPv4 and IPv6 checks, to the DNS server of the exit and back. With local filters nobody there is asked, so there is no latency and no number is shown. The histograms of all points are added before the percentiles are taken, so p95 is a real p95 and off by at most an eighth. `enough` is true from 20 samples.
- `dns.blockedRatio` goes from 0 to 1. It is missing when one of the two counters is missing or nobody asked anything.
- `24h` and `7d` show what is stored even while history is off. `historyEnabled` tells whether more is being added.
- A series without values has `available: false` and a reason: `NO_SESSION`, `NOT_MEASURED`, `HISTORY_OFF` (history is off and nothing is stored) or `HISTORY_UNUSABLE`.
- `events` is the timeline of the session: `CONNECTED`, `CONNECT_FAILED`, `RECONNECTED`, `PROTECTION_LIMITED`, `PROTECTION_RESTORED`, `PROTECTION_UNCONFIRMED`, `TRAFFIC_BLOCKED`, `PAUSED`, `SETTINGS_ROLLED_BACK`. An event may carry `seconds` and a `reasonCode`, nothing else.

While a window is open, `metrics.tick` carries the totals of the session. They keep growing through a restarted counter. Without a window nothing is sent, and without a connection nothing is read.

## The speed test

The test measures the way that every other program takes at that moment: through the exit while the VPN is on, directly while it is off or paused. It never goes around the tunnel.

1. **Response.** 20 small requests on one open connection. The result is the median, and the jitter is the mean difference between neighbours. When the server says how long it needed itself, that time is taken off.
2. **Download, then upload.** 6 connections with HTTP/1.1, for 10 seconds in each direction. The first 2 seconds do not count, because a connection starts slowly. Meanwhile the response is measured on a connection of its own.
3. **Speed** is `8 × bytes / seconds / 1 000 000`, in Mbps. Data of an upload that still waits inside this computer does not count.

What the numbers do not say:

- They hold for this server, this moment and this way. A server that is far away or busy gives lower numbers than your line has.
- What is counted is the data of the requests. The headers of TCP, TLS and WireGuard come on top, so the numbers are below what your provider sells. On lines of a known rate in the lab they were 5 to 8 per cent below it without the VPN and 9 to 12 per cent through an exit.
- Each direction ends after 500 MB at the latest. On a line of more than about 400 Mbps that is before the 10 seconds are over. When too little is left after the first 2 seconds, there is no number, and the result says so.
- With a very long response time an upload can read up to a tenth too low.

There is no result when the way changes during the test: another state, another exit, another network, sleep, or a pause that ends. With the VPN on, the counters of the tunnel must also have grown by at least what was measured. A number that is missing has a reason and is never zero.

You can choose Cloudflare's service or a server with [LibreSpeed](https://github.com/librespeed/speedtest), also one of your own on the Internet. One in your home network is refused, because the result would be the speed of that network and not of your line. For Cloudflare the test uses the two addresses that its [open source test](https://github.com/cloudflare/speedtest) uses, `/__down` and `/__up`. Both kinds have only been tried with a stand-in for the server so far, not with a real one. Whoever runs the server sees the address you come from, the time and the amount of data. The comparison with and without the VPN shows the same server your own address and that of the exit within a minute, so it can tell that they belong to the same person. Cave VPN sends no result to anybody.

## The report

`diagnostics.preview` shows every field before anything is saved, and `diagnostics.save` returns exactly the text that was shown. The person chooses where the file goes. Nothing is sent.

```json
{
  "schemaVersion": 1,
  "fields": [
    { "name": "system", "value": "linux" },
    { "name": "state", "value": "DEGRADED" },
    { "name": "checkDns", "value": "fail" },
    { "name": "sessionMinutes", "value": "42.5" },
    { "name": "recentCode", "value": "95s PROTECTION_LIMITED DNS_UNAVAILABLE" }
  ],
  "excluded": ["ip-addresses", "domains", "keys", "network-names", "file-paths", "server-names", "locations"]
}
```

[This schema](../packages/contracts/files/diagnostics-report.schema.json) names every field and what it may say. Tests compare real reports with it.

`recentCode` appears only when asked for. It says how many seconds ago something happened, not at what time.

## Calls to the outside

This is the complete list for the service and the app on a computer. The gateway has [its own](#who-the-gateway-calls). Every line needs something that a person chose first: an exit, a gateway, a provider, a switch or a button. No line leads to the authors, apart from the pages of the documentation.

| Who | Why | When | What is sent | How to stop it |
|---|---|---|---|---|
| The server of the exit or home gateway in use | It is the VPN | While connected, and while the service tries to connect again | Encrypted WireGuard packets | Disconnect |
| Your other exits | To compare how fast they answer | Only when you press "Measure exits" | One WireGuard handshake for each exit, outside a tunnel | Do not measure |
| A home gateway you join | To prove that the invitation is real and that its owner let you in | Only while you join it | WireGuard handshakes, and the code that you compare | Cancel, or leave the gateway |
| The DNS of the network you are on | To find an exit whose file gives a name and not a number | Before a connection. While a tunnel works, the question goes through it | The name of the exit's server, readable for that network | Use a file with a number, or ask the provider for one |
| The DNS provider you chose | To look up the names that your programs ask for | While local filters are on. The checks add a question for a made-up name every 30 to 60 seconds | DNS questions, encrypted with TLS | Turn local filters off, or choose another provider |
| The DNS of the exit or home gateway | The same, with a profile that uses its DNS | While connected. The checks add a question for a made-up name below `example.com` | DNS questions, inside the tunnel | Choose a profile with local filters |
| The exit itself, inside the tunnel | To find the largest packet that gets through | Only when you press "Check the size" | An echo to its address in the tunnel | Do not check |
| `192.0.2.1` and `2001:db8::1` | To start the tunnel and to test that nothing gets around it. These addresses are reserved for examples and belong to nobody | With every connection and every check | One byte. It goes into the tunnel, or the guard stops it | Disconnect |
| The service that checks the exit's address | To see whether your traffic leaves where it should | Only if you entered one. After connecting, then every 5 minutes, or every 30 in the "movie" profile | A plain HTTPS request. The service sees the address of the exit | Clear the address in the settings |
| The server that measures your line | To measure how much data your line carries and how long an answer takes | Only when you press "Measure" and have chosen a server. None is chosen at first | Requests over HTTPS and random data, up to 500 MB in each direction. The server sees the address you come from: that of the exit with the VPN, your own without it | Stop the test, or choose no server |
| The sources of the filter lists | To get a newer list | Only when you press "Update" | A plain HTTPS request, with the mark of the version you have | Do not update. The lists that came with the app stay |
| The source of updates | To see whether there is a new version, and to download it when you say so | Once a day, only if you turned update checks on. Off at first | A plain HTTPS request without identifiers | Turn update checks off |
| A gateway you manage | To show and change its settings | Only after you open its page and sign in | What you do there, over TLS, and over SSH when it is another computer | Sign out, or do not open its page |
| A language model on this computer | To explain the state in other words | Only if you set one, and only when you ask. Off at first | Codes and totals to a loopback address. What that program does with them is up to it | Clear its address in the settings |
| Help pages | To read more | Only when you open one | Your browser opens a page on github.com or wireguard.com | Do not open them |

Signing in to a hotel or café network is not in the list, because Cave VPN calls no test page for that. It takes the answer from the system, which may ask a server of its own.

`go test ./cmd/cavevpn-agent -run Outside` goes through the code of the service for all systems and fails when a file can open a connection that no line covers.

## The home gateway

The gateway counts for all devices together. It never notes which device, website or address a number belongs to. **Activity** in the panel shows all of this, and only an administrator can open it.

| Level | Default | Content | Ends |
|---|---|---|---|
| Last hour | on | Samples of the last hour, in memory: one every 10 seconds while the panel is open, otherwise one a minute | When newer ones come, or when the service stops |
| History | off | The same numbers, by the minute and by the hour, in `history.db` | Minutes after 24 hours, hours after 7 days. Turning it off keeps what is there until it is that old. **Delete the history** removes it at once |
| Administration log | **on** | Time, what was changed, by whom (administrator, console, gateway or device) and whether it was done, waited or was refused. No name and no address | After 7 days, or with **Delete the log** |
| Events | on | When the part that controls the network did not answer, and when a change was undone. In memory, at most 100 | When the service stops |

**Settings, What the gateway keeps** has both switches. A backup holds the switches, not the numbers and not the log.

| What it counts | A failure is | Missing when |
|---|---|---|
| Bytes received from and sent to devices | It cannot fail | The service has just started, or a counter began again |
| Name lookups, and how many were blocked | It cannot fail | One of the resolvers did not answer. Part of the sum would be wrong |
| Refused packets | It cannot fail. A drop is a rule at work, not an attack | The rules were loaded anew |
| Answer time of the name service | A high value: the provider or the line is slow | Fewer than 20 answers so far |
| Processor and memory of all its programs | It cannot fail | The system gave no number |

A gap of more than three minutes stays a gap, and nothing is invented for it.

### Who the gateway calls

| Who | Why | When | What it sees |
|---|---|---|---|
| The DNS provider you chose | To answer the names of the devices, and to check that it still does | While a path with names is in use | The names, and the address of your home or of the exit |
| The exits you added | It is the VPN | While a path uses them | Encrypted WireGuard packets |
| The service that checks the address of an exit | To see whether traffic leaves where it should | Only if you entered one | The address of the exit |

It fetches no filter lists and no updates, and it calls nobody of this project. This list comes from reading the code. The test below covers only the service on a computer.

## Checking it yourself

```sh
go test ./internal/telemetry -run 'E10|Report|Catalog|Dictionary' -v
```
