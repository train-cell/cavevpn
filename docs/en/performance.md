# How fast Cave VPN is

Ελληνικά: [docs/el/performance.md](../el/performance.md)

**Every number here comes from a lab on one computer.** Real packets, real WireGuard and the real packages, but no real line, no Wi-Fi and no server in another country. On your line, the distance to the exit server and its own connection decide most of it. To measure your own line, use the [speed test](../telemetry.md#the-speed-test) in the app.

Where we are slower than before or below a target, it says so.

## Watching a video for 30 minutes

The target: at least 80 % of the speed without a VPN through the home gateway, at least 1.5 times what the videos need, and no pause that the VPN added.

Every path played two videos at once for 30 minutes: 25 Mbit/s over TCP and 8 Mbit/s over UDP. The lines had 300 Mbit/s and 18 ms. In between, the line carried nothing for 2 seconds, the filter lists were renewed, and other exits were measured.

| Path | Speed, median of 5 downloads | Of the speed without a VPN | Delay added, median and p95 | Pauses in the video | Packets outside the tunnel |
|---|---|---|---|---|---|
| Without a VPN | 276.8 Mbit/s | 100 % | | 0 | |
| Through the house | 274.6 Mbit/s | 99.2 % | 0.47 and 1.9 ms | 0 | 0 |
| Through the house and an exit server | 253.4 Mbit/s | 91.5 % | 0.89 and 0.97 ms | 0 | 0 |
| Combined protection | 262.6 Mbit/s | 94.9 % | 0.92 and 1.39 ms | 0 | 0 |
| Straight to the exit server | 260.6 Mbit/s | 94.1 % | 0.38 ms, p95 no different | 0 | 0 |

The videos began after 0.9 to 2.6 seconds, without a VPN after 1.5. The buffer never held less than 7 seconds.

A second run of 30 minutes with a later version, while the computer did much other work, gave 271.4, 240.6, 226.5 and 257.5 Mbit/s for the four paths. That is 97.8, 86.7, 81.7 and 92.8 % of the speed without a VPN, so combined protection stayed only just above the target. Again there was no pause and no packet outside. Single downloads went down to 90 Mbit/s, and to 148 without a VPN, so read the median.

Over 30 minutes the memory did not grow:

| Machine | Memory early and late | Processor of the services |
|---|---|---|
| Home gateway | 294.0 and 297.3 MB | 0.37 % of one core |
| Exit server | 14.5 and 14.9 MB | 0.02 % of one core |
| Computer, the service | 29.5 and 30.9 MB | 0.10 % of one core |

The work of WireGuard itself happens in the kernel and is not part of these percentages. For each gigabit through the house, the whole lab needed 1.5 seconds of one core more than without a VPN.

## Connecting and changing the server

30 connections and 30 changes on each of three Linux systems, with the server next door. Median, and p95 in parentheses; the pause comes from 10 of the changes:

| In milliseconds | Ubuntu | Ubuntu with NetworkManager | Fedora |
|---|---|---|---|
| Connect, until applications get through | 36 (55) | 64 (306) | 45 (58) |
| Change the server, until applications get through | 34 (49) | 34 (52) | 43 (66) |
| Longest pause in the traffic when the server changes | 7 (10) | 14 (24) | 18 (28) |

A real server is further away. With one 40 ms away, the slowest of 10 connections took 202 ms and the slowest of 10 changes 107 ms, on Ubuntu. How this is measured, and the comparison with plain WireGuard, is in [Adapter conformance](../adapter-conformance.md#timing-on-linux).

## The home gateway

400 requests of each kind, while the computer was busy:

| | Median | p95 |
|---|---|---|
| Status page | 2.9 ms | 6.9 ms |
| List of devices | 2.4 ms | 5.4 ms |
| A new device is approved, until it can connect | 246 ms | 904 ms |
| A device is revoked, until it is out | 269 ms | 959 ms |

The last two depend on the disk. One safe write took 46 ms at that moment. On the same computer when it was quiet a write took 1.6 ms, and the two took 40 and 43 ms.

## The window

The new interface beside the first prototype, on an Apple M5 Max that also did other work. Measured in both orders; the table shows the first one, and the second agreed.

| | Now | Prototype | The limit we keep |
|---|---|---|---|
| First useful screen, median | 28 ms | 51 ms | 300 ms |
| Globe visible, median | 61 ms | 52 ms | 800 ms |
| Answer of the search, p95 | 3.8 ms | 2.2 ms | 16 ms |
| Turning the globe, also close up | 60 frames each second | 60 | 60 |
| Frames drawn while nothing happens | 0 | 0 | 0 |
| Processor while nothing happens | 0.5 ms each second | 0.1 ms | 5 ms |
| Memory of the page, at first and after 200 changes of view | 83 and 98 MB | 60 and 62 MB | |
| Memory of its scripts, at first and after 200 changes of view | 9.1 and 10.4 MB | 6.9 and 7.7 MB | 3 MB more |

The first screen comes sooner. The globe and the search take a few milliseconds longer than in the prototype, because they show and find more. Both stay within one frame of the display or far inside the limit, so nobody sees the difference, but it is not faster. The page also needs about a third more memory. After 30 minutes in the background the app closes the page and gives that memory back.

A test measures these limits, so that a change which breaks one is noticed: `pnpm --filter @cavevpn/desktop bench`.

## What is not measured

- A real line, Wi-Fi, and an exit server in another country
- macOS and Windows while connected
- Battery, heat, and lost frames of a real video player
- A small computer, such as a Raspberry Pi, as the gateway

## Measure it yourself

```sh
python3 tools/lab/run_lab_tests.py --bench
```

The other labs are described in [How to check Cave VPN](verify.md).
