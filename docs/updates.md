# Updates

Ελληνικά: [docs/el/updates.md](el/updates.md)

Cave VPN never updates itself in secret. It looks for new versions only if the person turned that on, and installs one only when the person asks.

A build without a signing key has no updates. That is the case today: the project has not decided who holds the key.

## What is trusted

Only the public key inside the build. The server, the network and files on the disk are not trusted, and every manifest is checked again after a restart. A manifest is refused when

- its signature does not fit, or was made for something else than an update,
- it is for another part or another system, or has expired,
- its version is older than the one in use, or older than any manifest seen before. A copied old manifest with a known hole is therefore useless,
- it needs another version of the messages between app and service, or a version in between.

The package has to match the size and the checksum in the manifest. It may hold only plain files and folders.

The request names only the part and the system, for example `service/linux-x64.json`. It holds no identifier, no version and no cookie. It goes over TLS to public addresses only, also after a redirect.

## What happens during an installation

```
Root/current          link to versions/1.1.0
Root/versions/1.0.0   the version before, for the way back
Root/versions/1.1.0   the version in use
```

1. Download into a work folder, check, unpack, and try the new version there.
2. Give it its final name. Write down that it is on trial. Move the link in one step.
3. Ask the service manager for a restart, when the part needs one.
4. The new version has to work for a while. Then the trial ends and older versions go.

If it does not work, or if it dies three times before it can tell, the link goes back and that version is not offered again. If the computer stops at any point, either the old version or a complete new one is in use. The tests end the program at every one of these points and start again.

A part that can interrupt the connection is not installed while protection is on, unless the person agrees to that. This is checked again after the download.

## Parts of this installation

The service tells the module which parts it may replace (`updates.Part`). A part without a folder of its own was installed by the system's package manager. The app then says so and leaves it alone.

A program that updates itself calls `updates.Guard` before anything else, and ends if it returns true.

## The Linux packages

One package holds the app, its service, the guard and a resolver.

| System | Install | Remove |
| --- | --- | --- |
| Ubuntu 22.04 or later, Debian 12 or later | `sudo apt install ./cave-vpn_VERSION_ARCH.deb` | `sudo apt remove cave-vpn` |
| Fedora | `sudo dnf install ./cave-vpn-VERSION.ARCH.rpm` | `sudo dnf remove cave-vpn` |

- **Who may use it.** Only the person who installed it with `sudo` or `pkexec`. A graphical installer often does not say who that is, and then nobody may. The app shows the line for an administrator, and works a few seconds after somebody has run it. Another person on the same computer needs that line too.
- **Update.** An active connection comes back by itself. While the service restarts nothing leaves beside the tunnel. What the administrator switched off stays off.
- **Going back.** `sudo apt install --allow-downgrades ./cave-vpn_OLDER_ARCH.deb` or `sudo dnf downgrade ./cave-vpn-OLDER.ARCH.rpm`. Exits and settings stay, and an active connection comes back.
- **Removal.** The connection ends first and the network is given back, also when the service hangs or has crashed. If that is not possible, the removal stops and says what to do, because the program that can undo it would be gone.
- **Settings** in `/var/lib/cavevpn` stay after a removal. `sudo apt purge cave-vpn` deletes them. On Fedora, delete the folder yourself.

`scripts/package.sh linux-desktop-arm64` or `linux-desktop-x64` builds both files. It needs Docker. `scripts/desktop/linux/lab/lab.py` installs, updates and removes them on computers without the Internet and watches what leaves.

## The resolver inside the Linux packages

The desktop packages for Linux bring their own Unbound, in `/usr/libexec/cavevpn/unbound`. The one of the system would start as a service of its own on port 53, and on some systems it may only read its own folder.

**The security updates of this Unbound, and of the OpenSSL inside it, come with a new version of Cave VPN and not with the updates of the system.** Whoever publishes Cave VPN has to follow [Debian's list for Unbound](https://security-tracker.debian.org/tracker/source-package/unbound) and [for OpenSSL](https://security-tracker.debian.org/tracker/source-package/openssl). `cavevpn doctor` names the version in use and says whether it is ours.

The program is built from Debian's sources with their security fixes. `scripts/desktop/unbound/versions.env` holds the exact versions and the date of the copy of Debian they come from. To update it, change the date and the versions there and run

```
scripts/desktop/unbound/build.sh OUTPUT_FOLDER --update-licences
python3 tools/gen_sbom.py
```

The build needs Docker. It refuses a program that asks the system for more than the C library, needs a newer one than Ubuntu 22.04 has, or carries licence texts that nobody has read. The same input gives the same file, byte for byte.

## A gateway on the same computer

The desktop app and the home gateway cannot share a computer in this version. Both guard the network, and their packages refuse to be installed together. Put the gateway on a computer or a virtual machine of its own.

## Reasons

`updates.*` answers with a `reasonCode` in the status, or with `UPDATE_REJECTED` and `reason`:

| Code | Meaning |
|---|---|
| `SIGNING_KEY_MISSING` | This build has no key, so updates are off |
| `CONSENT_REQUIRED` | Looking for updates is turned off |
| `NOT_MANAGED_HERE` | The package manager of the system updates this part |
| `VERSION_UNKNOWN` | This build does not know its own version, so it could not tell an older one from a newer one |
| `SOURCE_UNREACHABLE` | No answer from the source |
| `SIGNATURE_INVALID`, `MANIFEST_INVALID` | Not from the project, or damaged |
| `WRONG_TARGET`, `MANIFEST_EXPIRED`, `VERSION_OLDER`, `INCOMPATIBLE` | Real, but not for this computer now |
| `PACKAGE_DAMAGED`, `PACKAGE_UNSAFE`, `SELF_CHECK_FAILED` | The package did not pass |
| `HEALTH_CHECK_FAILED`, `INTERRUPTED` | The version before it is in use again |

`BUSY` with `ACTIVE_CONNECTION` means that the person has to choose the time. `STORAGE_FULL` speaks for itself.

## Publishing a version

The private key stays with one person, on a computer that does not build the packages.

```sh
go run ./internal/updates/signer -new-key ~/cavevpn-update.key     # once; prints the public key
go run ./internal/updates/signer -key ~/cavevpn-update.key -channel service \
    -platform linux-x64 -version 1.1.0 -package service-1.1.0-linux-x64.tar.gz > linux-x64.json
```

Put both files into the folder of the channel: `<source>/service/linux-x64.json` and the package next to it. Data for every system uses `any.json`. The build gets the public half:

```sh
go build -ldflags "-X github.com/train-cell/cavevpn/internal/updates.PublicKey=<public key> \
                   -X github.com/train-cell/cavevpn/internal/updates.Source=https://<address>/stable" ./cmd/cavevpn-agent
```
