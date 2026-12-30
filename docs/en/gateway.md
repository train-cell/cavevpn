# Set up a home gateway

[Ελληνικά](../el/gateway.md)

A computer at home that stays on takes over the way out for the devices in your home. They go out through the house or through an exit elsewhere, and names are filtered before they leave.

**It works only inside your home network, and that is on purpose.** Its firewall accepts WireGuard only from private addresses, so a phone on the road cannot reach it, not even through a forwarded port. If you want a VPN for the road, set up an [exit server](exit.md).

## What you need

- A computer or a virtual machine with Ubuntu 24.04 or Debian 13, 64 bit, Intel, AMD or ARM. The package needs Unbound 1.16 or newer, which both have. Ubuntu 22.04 does not.
- Not the computer you work on. The gateway cannot be installed next to the Cave VPN desktop app, so use a virtual machine there.
- A way to its screen or console, in case SSH stops working.

**In a virtual machine** choose the *bridged* network, so the machine gets an address of its own from your router. Behind the *NAT* network of the virtualisation program your other devices cannot reach it.

## 1. Build the package and install it

There is no download yet. On your own computer, in the folder of the project:

```bash
pnpm install --frozen-lockfile
scripts/package.sh linux-x64
scp dist/cavevpn-gateway_*_amd64.deb dist/SHA256SUMS.txt you@gateway:
```

This is for a gateway with an Intel or AMD processor. For ARM write `linux-arm64` and `_arm64.deb`. The build needs Go, Rust, Node.js with pnpm and Python, and no Docker.

Then on the gateway check the file and install it:

```bash
sha256sum --check --ignore-missing SHA256SUMS.txt
sudo apt install ./cavevpn-gateway_*.deb
```

Nothing on the network of the machine has changed yet.

## 2. See the plan

```bash
sudo cavectl setup --dry-run
```

It lists what opens, what stays reachable and what closes. Services you want to keep reachable go in with `--keep`, for example `--keep tcp/443`. If the machine has other jobs, use `--shared`, and the rest of its firewall stays as it is.

The gateway asks Quad9 for names, over an encrypted connection. Quad9 sees the names and the address they come from, which is your home or the exit. If you prefer another provider, add `--resolver mullvad-dns` or `--resolver cloudflare-1111`, or change it later in the panel, in **Filters**, under **Name service**.

What you add here has to be in the command of step 3 too.

## 3. Set it up

```bash
sudo cavectl setup
```

If you are connected over SSH, open a **second** connection and run there:

```bash
sudo cavectl confirm
```

You have five minutes. Without the confirmation the machine goes back to what it was, also after a restart. That way a wrong setting cannot lock you out.

## 4. Open the panel

Setup shows a one-time code and the **gateway code**. The panel answers on the gateway itself only. From your computer:

```bash
ssh -L 7879:localhost:7879 you@gateway
```

Open <http://localhost:7879>, type the one-time code and choose a password. Safari cannot stay signed in at this address, so use another browser or the Cave VPN app.

## 5. Add a device

1. In the panel choose **Devices**, **Invite a device**.
2. Paste the invitation into the Cave VPN app of the device. It holds no secret and works for five minutes.
3. Compare the codes on both screens. If they differ, stop.
4. Confirm on both sides.
5. In the app, on the page **Devices and gateway**, press **Make a profile for the gateway**. The map opens with that profile chosen.
6. Press **Connect**. Websites see the address of your home.

The gateway decides which path a device gets. If it sends this one on to an exit, open the profile in the app and choose **Gateway, then exit**. No exit is chosen in the app for either path.

A phone or another computer without the app can use the WireGuard app. Choose **Another WireGuard app**. The panel shows a QR code to scan and offers the same as a file. Both hold no private key: the steps on the screen say how the app makes its own.

**A guest:** choose under **How long it stays** a time of up to 30 days. After that the access ends by itself, and the panel shows until when it lasts.

**A new key for a device:** **Devices**, the device, **New key**. The old key works until the device has answered with the new one, so nobody is locked out. If somebody else could have the old key, revoke the access instead.

### Manage it from the app

The whole panel opens in the window of the app, on the page **Devices and gateway**. The app reaches the gateway through your own `ssh`, on Linux with these limits:

- Connect once with `ssh you@gateway` in a terminal and check the fingerprint. The app refuses a computer you have never accepted.
- The SSH key has to work without asking for a passphrase. The app cannot ask for one and does not reach your `ssh-agent`. If your key has a passphrase, manage the gateway with `cavectl` on the gateway itself or with the browser as in step 4.

On macOS this way over SSH is not tested.

## 6. Leave your router as it is

Forward no port to the gateway. Devices outside your home cannot use it, and its panel must never be open to the Internet.

## Filters

The gateway downloads no lists. Bring a list to it and import it:

```bash
sudo cavectl filters import ads list.txt --source "name of the list" --license "its licence"
```

The categories are `malware`, `phishing`, `trackers` and `ads`. When a page does not open, **Filters** in the panel says which list blocks it.

A new gateway has no real list for phishing and malware. Until you import one for malware, the path **For a TV** cannot be used. **Full protection** needs the lists of all four. Lists whose licence we have read are in [ADR-0006](../adr/0006-filter-lists.md).

## Different paths for different devices

A **path** says where a group goes out and what is filtered. In the panel you give each group one path:

| Path | Websites see | When it fails |
|---|---|---|
| Through the house | Your home | The device is offline |
| Through an exit | The exit | The group is offline. It never goes through the house instead |
| Names only | Your home, as before | Names stop, the rest goes on |
| For a TV | Your home | As above, with a filter for malicious names only |

**Full protection** adds every filter without exceptions, and closes the path when any part of it is missing.

A name service that does not answer is not such a part. Nobody else is asked and nothing takes another way, so what you were promised still holds: a film goes on, only new names do not open, and the overview says it. The path closes when nothing comes out of the tunnel to the exit either. While a device uses the path, that takes less than a minute. An exit from a WireGuard file without a name service proves itself more slowly, so there the path may close for some seconds first. An answer with a false signature is not silence: then the path closes until the answers are right again.

If you chose a service that checks which address websites see, a wrong address closes the path of that exit. A silent service does nothing in either direction: it closes no path, and it opens none that had a wrong address, also after a restart. Only the right address opens it, and each address family counts: a right IPv4 address does not clear a wrong IPv6 one. The panel shows both.

There are two ways out when the right address cannot come any more, for example because the exit has no IPv6 now:

- Switch the check off in the settings. The wrong answer is remembered and counts again when you switch it on.
- Remove the exit and import it again with a new file of the exit server. It starts without a past.

If only the service is gone, choose another one.

To add your own exit server:

```bash
sudo cavectl exits prepare
```

It shows the command for [the exit server](exit.md) and a fingerprint to compare there. Then bring the file back and run `sudo cavectl exits import cavevpn-exit.json`. A WireGuard file of a provider goes in the same way.

## Changes that go back by themselves

The panel shows what a change does before it applies. A change that cuts connections or lowers protection is on trial for one minute. If you do not confirm, the gateway goes back, even if the window was closed or the power went out.

## When something is wrong

At the console of the gateway, also without a network:

```bash
sudo cavectl doctor      # what works, what does not, what to do
sudo cavectl rollback    # undo the change that waits
sudo cavectl recover     # a one-time code for a new password
```

| You are here | Way back |
|---|---|
| The package is installed (step 1) | `sudo apt purge cavevpn-gateway`. Nothing else has changed yet |
| It is set up, not confirmed (step 3) | Do nothing. After five minutes the machine is as before |
| It is confirmed | `sudo cavectl uninstall`. The firewall and the settings of the machine return to what they were |
| A device has joined (step 5) | **Leave the gateway** in its app, and **Revoke access** in the panel |

When a device has no Internet: [when it does not work](trouble.md#the-home-gateway).

A lost device: **Devices**, the device, **Revoke access**. Its key stops at once and is not accepted again, also after a restart or a restored backup.

## Your own name server

If you run a name server that answers over TLS, describe it in a file, for example `names.json`:

```json
{ "providerId": "own", "servers": ["192.0.2.53:853"], "tlsName": "dns.example" }
```

`tlsName` is the name in its certificate. If the certificate comes from your own authority, add `"caFile"` with the path of that certificate. Then use the file in both commands: `sudo cavectl setup --resolver-file names.json`. An exit server takes the same option in `exit init`. The app on a computer has no such choice yet.

**Way back:** run the setup again with `--resolver quad9-secured`.

## Backup

```bash
sudo cavectl backup --out gateway.json
sudo cavectl restore gateway.json
```

The file holds devices, groups, profiles and settings, but no private key and no password. Keep it where only you can write: whoever can change it can add a device of their own, or give it the name and the group of another one. Restoring names each device the gateway does not know now, and each one that would come back with another name, group or address, with both. Then it asks whether these devices may get in. Say yes only when each code matches the one on the device. With a no they come back as expired, and you invite them again. At the end it asks whether to use the profiles and rules of the backup too. With an old backup it is normal to see devices you renamed or moved since.

## Update and remove

Install the newer package over the old one. Connected devices stay connected.

```bash
sudo apt remove cavevpn-gateway    # keeps keys, devices and settings
sudo apt purge cavevpn-gateway     # leaves nothing of the project
```

Unbound, the name service program, stays installed and switched off. `sudo apt purge unbound` removes it.

## Known limits

- When you move a device to another path, its app can show the old one for up to 20 seconds. The traffic follows the new path at once. If the profile in the app asks for another path, the app then closes the line and says so. Choose the profile that fits.
- After you move a device that is not connected, wait 20 seconds before you connect it. A connection before that can be refused, with the reason that the gateway gives another path.
- A computer with a strict block cannot join a gateway. Disconnect first, join, then connect again.
- On Windows the app cannot open the panel yet. Use the browser through SSH.
