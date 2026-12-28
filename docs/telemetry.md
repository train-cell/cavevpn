# Measurements and privacy

Ελληνικά: [docs/el/telemetry.md](el/telemetry.md)

Cave VPN measures the connection for the person who uses it. The numbers stay on the computer. There is no collector, no analytics, no crash upload and no call to the authors.

## What is kept, and for how long

| Level | Default | Content | Ends |
|---|---|---|---|
| Current session | on | Numbers of the running connection, in memory | When the connection ends |
| History | off | The same numbers per minute and per hour, in `history.db` | Minutes after 24 hours, hours after 7 days |
| Report | only on request | A short list of settings and codes, shown first | The preview expires after 10 minutes |

- `history.db` lives in the private folder of the service and only the service can read it. Together with SQLite's journal it never grows beyond 32 MiB. A full history is about a tenth of that.
- Stopping and deleting are two separate actions. When history is turned off, nothing more is written from that moment. What is already stored stays readable and keeps expiring after 24 hours and 7 days, also when the service was not running in between: expired rows are removed at the next start, before anything can read them.
- "Delete history" removes the file at once and leaves the switch as it is. SQLite's extra files are deleted with it, and the service checks that none is left. The file is written with a plain journal, so there is no write-ahead log that could keep deleted rows. On an SSD the drive itself may keep old blocks for a while; disk encryption covers that.
- A reading looks back at the time since the one before it, up to 30 seconds. After you turn history on or delete it, only the part from that moment on is stored.
- The list of administrative changes is separate. It belongs to the service and has its own switch.
- When something goes wrong with a measurement, the value is missing. The connection does not notice.

## Why no name or address can get in

Every value belongs to one of the series below and is a number. The code has no field for text, so a server name, a domain or an address has nowhere to go. Reports are lists of fixed codes and numbers, and each field accepts only the values it knows. Anything else becomes `other`. A test feeds made-up names into every input and then looks for them in every output, including the raw bytes of the history file.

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

Labels have fixed values: `leg` is `local` for the way to a home gateway and `exit` for the way to an exit server, `direction` is `rx` or `tx`, `family` is `v4` or `v6`, `outcome` is `ok`, `error` or `timeout`, `cause` is `dns`, `exit` or `other`, `check` is `tunnel`, `dns`, `egress` or `block`, `process` is `agent`. Together they make 34 series, and there can never be more.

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
- A pause, a failed reading or a restarted counter is a point with the value `null`. It is never zero and never a spike.
- When somebody sets the clock back, points that would lie in the future are removed. Sleep is a pause.
- `latency` is the round trip of the IPv4 and IPv6 checks. The histograms of all points are added before the percentiles are taken, so p95 is a real p95 and off by at most an eighth. `enough` is true from 20 samples.
- `dns.blockedRatio` goes from 0 to 1. It is missing when one of the two counters is missing or nobody asked anything.
- `24h` and `7d` show what is stored even while history is off. `historyEnabled` tells whether more is being added.
- A series without values has `available: false` and a reason: `NO_SESSION`, `NOT_MEASURED`, `HISTORY_OFF` (history is off and nothing is stored) or `HISTORY_UNUSABLE`.
- `events` is the timeline of the session: `CONNECTED`, `CONNECT_FAILED`, `RECONNECTED`, `PROTECTION_LIMITED`, `PROTECTION_RESTORED`, `PROTECTION_UNCONFIRMED`, `TRAFFIC_BLOCKED`, `PAUSED`, `SETTINGS_ROLLED_BACK`. An event may carry `seconds` and a `reasonCode`, nothing else.

While a window is open, `metrics.tick` carries the totals of the session. They keep growing through a restarted counter. Without a window nothing is sent, and without a connection nothing is read.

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

`recentCode` appears only when asked for. It says how many seconds ago something happened, not at what time.

## Calls to the outside

Without an action of the person, neither the app nor the service calls anything on the Internet.

| Destination | When | What is sent |
|---|---|---|
| The chosen WireGuard server, UDP | While connected | Encrypted packets |
| The chosen DNS provider, TLS | While filters or a provider are on | Encrypted DNS questions |
| The sources of filter lists, HTTPS | On an update of the lists | A plain request without identifiers |
| The address for checking the exit, HTTPS | Only if the person entered one | A plain request |
| The source of updates, HTTPS | Only if the person turned update checks on | A plain request without identifiers |

## Checking it yourself

```sh
go test ./internal/telemetry -run 'E10|Report|Catalog|Dictionary' -v
```
