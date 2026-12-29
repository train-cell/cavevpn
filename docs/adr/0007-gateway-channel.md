# ADR-0007 · Gateway: rights, administration channel and the way back

Ελληνικά: [docs/el/adr/0007-gateway-channel.md](../el/adr/0007-gateway-channel.md)

Status: accepted. First version 2026-12-28, rewritten on 2026-12-29 together with the implementation.

## 1. Who does what

| Program | Rights | What it keeps |
|---|---|---|
| `gatewayd` | User `cavevpn`, no network rights | Devices, groups, paths, sessions, the key of the administration channel |
| `net-helper` | `CAP_NET_ADMIN` and `CAP_SYS_ADMIN` (for the network namespaces) | The WireGuard private key, the keys of the exits, and the state that was applied |
| `cavevpn-resolver@` | User `cavevpn-dns`, only port 53 | The Unbound of one path, in the namespace of that path |
| `cavectl` | root, runs only when a person calls it | Nothing |

`net-helper` accepts a closed list of actions from a Unix socket, and checks with `SO_PEERCRED` who is talking. It accepts no commands, file paths or rules as text. The intention is in the database of `gatewayd`. The truth about what is in force is what `net-helper` reads from the kernel. A revocation counts as soon as one of the two knows it.

The gateway is not installed on the same computer as the app. They would share accounts and network rules.

The exit server has no `gatewayd` and no panel. Only `cavectl` manages it.

## 2. Where it listens

| Address | For whom |
|---|---|
| `127.0.0.1:7879` and `[::1]:7879` | A browser on the gateway itself, or behind `ssh -L` |
| `127.0.0.1:7443` and `[::1]:7443`, TLS 1.3 | The app, behind SSH |
| `/run/cavevpn-gateway/console.sock` | `cavectl`, root only |
| The address of the gateway inside the tunnel, port 7880, TCP and UDP | Every device, only for its own state and its own confirmation |

`gatewayd` listens nowhere else. WireGuard has its UDP port, and the resolvers answer on port 53 inside the tunnel. The panel has no setting that opens it to the local network.

**Browser.** `http://localhost` counts as a secure context, so no certificate is needed. Safari accepts no `Secure` cookies there. The panel says so and suggests the app or another browser. We do not weaken the cookie.

**App.** It opens `/usr/bin/ssh -W 127.0.0.1:7443` with the SSH key that the person already has, and accepts only the channel key that the person confirmed during the enrollment. If the key changes, it stops. There is no "continue anyway", and nothing goes into the certificates of the operating system. On Windows this way is not supported yet.

**Inside the tunnel.** A device is recognized by its address, which WireGuard ties to its key. The answers to the app are signed with the key of the channel, so an exit cannot speak in place of the gateway. The page for the browser of a device is plain HTTP inside the tunnel and has no signature.

## 3. The administrator

- The first setup and the recovery ask for a one-time code from the console. It works for 15 minutes.
- The password is stored with Argon2id (64 MiB, 3 passes, 1 thread).
- A session ends after 15 minutes without an action, and after 8 hours at most. The automatic refresh of the screen does not count as an action.
- Whatever lowers protection asks for the password again, if more than 5 minutes have passed since the last time.
- A session has two secrets, and every request needs both of them, also for reading. The cookie is `HttpOnly`, `Secure` and `SameSite=Strict`, but the browser sends it to every port of `localhost`, so also to another program on the computer. The second secret is only in the answer to a password or a one-time code. The panel keeps it in `sessionStorage`, which is separate for each port. Another tab of the panel asks the open ones for it with `BroadcastChannel`. For the stream of events we use `fetch`, because `EventSource` sends no headers.
- Passwords are compared one at a time. After five wrong ones everybody waits, longer each time, from 15 seconds up to 15 minutes. The console never waits.
- `Host` and `Origin` are checked, the CSP is strict, and `If-Match` keeps two screens from overwriting each other.
- A backup has a hash against damage, not a signature. A device in the file that the gateway does not know, or knows with another record, name, group or address, is shown with its code and with what would change. It comes in only after a separate "yes". The groups have the names they have now, not the names in the file. Otherwise the device comes back as expired.
- There are no passkeys yet.

## 4. Changes that go back by themselves

Every change has a preview that counts for 5 minutes and is applied once. If it changes a path, the filters or the DNS provider, or moves a device to another path, it waits 60 seconds for a confirmation, because it could cut somebody off. The rest, such as one more exception, takes effect at once. The confirmation has to come from a connection that was opened after the change was applied. Otherwise it does not prove that the gateway can still be reached. `net-helper` keeps the time itself and notes the open change in a file. If it starts and finds a change that nobody confirmed, it goes back at once, also after a power cut.

If a path to an exit was open and the change goes back by itself, the group does not go out through the house again by itself. It waits until the administrator opens it.

The first setup waits 5 minutes for `cavectl confirm` from a new SSH connection. Only after that are the services enabled for the start of the machine.

## 5. Paths

Every path has a network namespace, an Unbound and a cache of its own. A path to an exit has no way to the house, not even when the exit is down. If somebody deletes the tunnel, the namespace or a route, `net-helper` puts it back, after a wait of 5 seconds up to 5 minutes.

**When full protection closes.** It closes when something was found wrong (filter, route, local Unbound, an answer without a signature, another public address), or when there is no proof that the tunnel to the exit is alive. The proof is the answer of the encrypted provider. If it is late, the check asks again at once. If the second answer is missing too, any packet that comes back from the tunnel counts. `net-helper` sends a question for `localhost` to the DNS of the exit, and looks whether WireGuard has received more bytes. A recent handshake is not enough, because it counts for up to three minutes after the exit has died.

In a long outage of the provider the path stays open. The filters answer locally and nobody else is asked for names, so no promise is broken. Closing it would cut connections that need no name, and protect nothing. During the outage the check runs every 5 seconds, so that a lost exit shows quickly too. Otherwise it runs every 15 seconds, or every 60 while nobody uses the gateway.

## 6. The Unbound of the distribution

We use the Unbound of the system, so that it gets the security fixes of the distribution.

- **Installation.** The package of the distribution starts a resolver on port 53 at once, and with the classic `resolvconf` it makes that one the DNS of the machine from its next start on. When `unbound` arrives together with our package, it is installed switched off and stays off through its updates. This happens once. We do not touch an `unbound` that was there before, or one that the administrator switches on. A temporary condition in `/run` holds back its start. A mask would not do, because then the system does not note that the service was enabled, and starts it at the next update. A small service removes the condition, also when the installation breaks off in the middle. On Debian with the classic `resolvconf`, its own `unbound` package writes an error message at every change of the DNS while it is off. The DNS changes normally.
- **AppArmor.** The profile of the distribution lets `/usr/sbin/unbound` read settings only in `/etc/unbound` and `/var/lib/unbound`. Our services have a profile of their own, `cavevpn-resolver`, which allows only their own files. If it is not loaded, the profile of the distribution applies, the resolver does not start, and `cavectl doctor` says why.

## What we rejected

| Choice | Reason |
|---|---|
| A panel on the local network with a certificate of its own | It teaches people to ignore warnings |
| A certificate authority of our own in the operating system | Whoever gets its key can pretend to be any website |
| An addition to `/etc/apparmor.d/local/usr.sbin.unbound` | The file belongs to the administrator, and would also open their own Unbound to our files |
| Settings in `/var/lib/unbound` | It belongs to another package, which deletes it when it is removed |
| Confirming a change over the same connection | An open connection lives on even when new ones are cut |

## Known limits

- When the path of a group changes, the app learns it within 20 seconds. Until then it may show the old path. The traffic follows the new one at once.
- As long as the computer has a strict block, it cannot finish an enrollment with a gateway. The app asks to disconnect first and opens no exception.
- The provider of the exit server sees the traffic that leaves it.
