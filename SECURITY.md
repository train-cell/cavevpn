# Security

## Report a problem

Please do **not** open a public issue for a security problem. Use **Report a vulnerability** in the Security tab of the repository, which only the maintainers can read. Say which part and version it is about, what somebody could do with it, and how to see it happen. Leave out real keys, addresses and names.

Every confirmed problem gets a fix with a test that fails without it, and a line in the [changelog](CHANGELOG.md).

There is no release yet, so there is no version that receives fixes separately.

## What every change must keep

1. **Closed when in doubt.** In strict mode nothing leaves outside the tunnel: not before it is up, not when it drops, not after a crash, and not because the local network announces other routes. That holds for IPv4, IPv6 and DNS. Strict mode is offered only where the system can hold it: not on macOS, and on Windows it does not hold for virtual machines of Hyper-V. WSL 2 is not tried. Two gaps are known on Linux: a power failure in the moment after connecting, before the block is on the disk, and containers with an address of their own on the real network card (`macvlan`, `ipvlan`).
2. **Nothing is called protected without a proof.** A state comes from checks that have an end, never from the fact that a command returned.
3. **Few programs with rights.** The window has none. On the gateway the server has none either, and a small helper accepts a fixed list of commands from it alone. No text from a person becomes part of a command line.
4. **Administration stays at home.** The panel of the gateway answers on the gateway only. The app reaches it through a pinned key or the person's own SSH, and refuses a changed identity.
5. **Files from others are data.** A WireGuard file that wants to run commands is refused as a whole.
6. **Keys stay where they were made.** They appear in no log, export, message or argument of a program. On the desktop they are stored encrypted. On a gateway or an exit server they are files that only root can read, and they are not encrypted: whoever gets a copy of its disk, such as a snapshot of a rented server, has them.
7. **Nothing is sent to us.** There is no address it could go to. Measurements stay on the computer, and the history is off until somebody turns it on.

The [architecture record](docs/adr/0001-architecture.md) has the threat model. The limits of each system are in [adapter-conformance.md](docs/adapter-conformance.md), and [how to check it yourself](docs/en/verify.md) shows the tests behind these rules.

## What it is not

Cave VPN does not make you anonymous and is not made to get around censorship. Whoever runs your exit sees the connections that leave it. Use it only with networks and servers that are yours or that you may use.
