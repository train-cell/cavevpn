# Your own exit server

A Linux server somewhere else, for example a rented one, whose address websites see instead of the one of your home. It uses the same package as the [home gateway](../linux/README.md).

Step by step, also how to build the package: [English](../../docs/en/exit.md), [Ελληνικά](../../docs/el/exit.md).

```bash
sudo apt install ./cavevpn-gateway_*.deb
sudo cavectl exit init --device-key <publicKey> --dry-run
sudo cavectl exit init --device-key <publicKey>
sudo cavectl exit confirm        # from a new SSH connection, within five minutes
```

The app shows these commands with your computer's public key in them. The private key never leaves your computer.

| Command | What it does |
|---|---|
| `sudo cavectl exit add --device-key <publicKey> --label <name>` | Adds another computer |
| `sudo cavectl exit list` | Lists the computers |
| `sudo cavectl exit remove --device <fingerprint>` | Removes a computer for good |
| `sudo cavectl doctor` | Checks everything and says what to do |

## What is open

From the Internet the server answers on the WireGuard port and on SSH, and on nothing else unless you add `--keep`. Name service and administration are not reachable from outside. A computer that uses the exit cannot reach other computers behind it, or the server's own services.

## What it does not hide

The company that rents you the server sees the connections that leave it and knows who pays for it. Websites still see what you type into them.
