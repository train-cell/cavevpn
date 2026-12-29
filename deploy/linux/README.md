# Cave VPN on a Linux server

One package holds both roles. A **home gateway** gives the devices inside your home filtered names and a separate way out for each group. It cannot be reached from the Internet. An **exit server** somewhere else is the address websites see.

It belongs on a computer or virtual machine of its own, and it cannot be installed next to the Cave VPN desktop app.

Installing changes nothing on the network of the machine. Only `cavectl setup` or `cavectl exit init` does.

## Install

There is no download yet. `scripts/package.sh linux-x64` or `linux-arm64` builds the package and `SHA256SUMS.txt` into `dist/`. Copy both to the machine, then:

```bash
sha256sum --check --ignore-missing SHA256SUMS.txt
sudo apt install ./cavevpn-gateway_*.deb
```

The package needs the distribution's Unbound. When it arrives together with this package it is switched off, so the DNS of the machine does not change. This happens once. An Unbound that was there before is not touched, and one that you switch on yourself stays on.

## Home gateway

```bash
sudo cavectl setup --dry-run     # shows every change and applies none
sudo cavectl setup               # asks first, then applies
sudo cavectl confirm             # within five minutes
```

If you work over SSH, confirm from a **new** SSH connection. That proves you can still get in. Without the confirmation the machine goes back to what it was, also after a restart.

Setup prints a code for the panel. The panel answers on the machine itself only. From another computer:

```bash
ssh -L 7879:localhost:7879 you@gateway
```

Then open <http://localhost:7879>. Safari does not keep the panel signed in there. Use another browser or the Cave VPN app.

If the machine has other jobs, add `--shared`. Its other firewall rules then stay in charge of everything that is not Cave VPN. To keep one more service reachable, add for example `--keep tcp/443`.

Step by step, also for a virtual machine: [English](../../docs/en/gateway.md), [Ελληνικά](../../docs/el/gateway.md).

## Exit server

See [the page of the exit role](../exit/README.md). The app shows the exact command with your computer's key.

## When something is wrong

These work at the console, also without a network:

| Command | What it does |
|---|---|
| `sudo cavectl doctor` | Checks everything and says what to do |
| `sudo cavectl rollback` | Undoes the change that waits for confirmation |
| `sudo cavectl recover` | Gives a one-time code for a new password |
| `sudo cavectl repair` | Builds the network of this project again |

## Remove

```bash
sudo apt remove cavevpn-gateway     # keeps keys, devices and settings
sudo apt purge cavevpn-gateway      # leaves nothing of the project
```

Other firewall tables, other WireGuard interfaces and the DNS of the machine are not touched. Unbound stays installed and switched off. `sudo systemctl enable --now unbound` switches it on, `sudo apt purge unbound` removes it.

## What runs

| Service | Account | Rights |
|---|---|---|
| `cavevpn-gatewayd` | `cavevpn` | None |
| `cavevpn-net-helper` | root, restricted | Network administration and namespaces |
| `cavevpn-resolver@` | `cavevpn-dns` | Port 53 inside the tunnel, own AppArmor profile |

The reasons are written down in [ADR 0007](../../docs/adr/0007-gateway-channel.md).
