# Try Cave VPN on a Mac or on Windows

[Ελληνικά](../el/testers.md)

Cave VPN is not ready on these two systems, and a test on a real computer helps more than anything else. This page says how to build it, install it, see what it does, and remove it again. For Linux read the [quick start](quickstart.md).

## Before you start

- **Take a computer that you do not need** and that you could erase. Do no work on it that a VPN has to protect: traffic can leave beside the tunnel, and websites can see your own address.
- It can end up without Internet. Keep this page open on another device.
- Turn other VPNs off first. Nobody has tried two of them together there.
- You need the password of an administrator.
- Nothing is signed yet. Install only what you built yourself, and no package that somebody sends you.

| System | What has run | What nobody has tried |
|---|---|---|
| macOS 14 or later, Apple silicon or Intel | The installer, the service and its tunnel, on hosted virtual Macs with macOS 26 and macOS 15, and on a hosted Mac with Intel | macOS 14, a Mac on a desk, Wi-Fi, sleep, and the window together with the service |
| Windows 11, Intel or AMD | The installer with the window, a connection from the window, the guard and the tunnel, on a hosted Windows Server 2025 | Windows 11, Wi-Fi and sleep |

The faults that are open are in [what these checks do not show](verify.md#what-these-checks-do-not-show).

## macOS

You need the tools of the [quick start](quickstart.md#look-first), Go, Rust, and the command line tools of Apple (`xcode-select --install`). Docker is only needed for the filters: the resolver is built from sources that come through it. Without Docker you get a package that has no filters.

```bash
git clone https://github.com/train-cell/cavevpn.git
cd cavevpn
pnpm install --frozen-lockfile
scripts/package.sh macos-arm64
sudo installer -pkg dist/cavevpn_*_macos-arm64_unsigned.pkg -target /
```

On a Mac with Intel write `macos-x64` in both lines.

**Cave VPN** is then in your applications. In a terminal, `cavevpn status` says what the service does.

Restart the Mac once after the installation. A program that was open before can have a connection that goes around the VPN. In our runs most programs ended theirs within a few seconds, and the last ones after half a minute, once after more than a minute and a half. While one is left, `cavevpn doctor` says so and asks for the restart.

The service also does two things to macOS itself, and both begin before you connect:

- **An empty entry in the firewall of macOS (PF).** It is there whenever the service runs. It stops nothing and does not switch the firewall on. While it is there, macOS sends every new connection through the firewall, where the VPN can stop it. The name of the entry stays until the next restart, also after you have removed Cave VPN.
- **A restart of `mDNSResponder`,** the program of macOS that looks up names. It can keep connections that go around the VPN. When the entry appears for the first time after a start of the Mac, the service asks the program to close them, and restarts it if that is not enough. For a moment names may not be found. If macOS does not allow it, the app asks you to restart the Mac once.

If the Internet stays cut:

```bash
sudo cavevpn doctor     # what is in place
sudo cavevpn recover    # asks, then gives the network back
```

If even that does not help, restart the Mac. The block does not survive a restart there.

To remove it:

```bash
sudo "/Library/Application Support/Cave VPN/bin/uninstall"
```

This gives the network back first. Your exits and settings stay. With `--with-data` at the end it deletes them too, with their keys.

## Windows

Build it on the Windows computer itself, in Git Bash. You need the tools of the [quick start](quickstart.md#look-first), Go, Rust, and the C++ build tools of Microsoft. Docker is only needed for the filters, as on a Mac.

```bash
git clone https://github.com/train-cell/cavevpn.git
cd cavevpn
pnpm install --frozen-lockfile
scripts/package.sh windows-x64
scripts/desktop/windows/installer.sh dist/cavevpn-windows_*_x64-service-unsigned.tar.gz dist
```

This makes `dist/cavevpn_<version>_windows-x64-setup_unsigned.exe`, with the window, the service and its commands.

1. For a tunnel, put the driver of the WireGuard project beside this file. It is `wireguard.dll` from the folder `amd64` of `wireguard-nt-1.1.zip`, at <https://download.wireguard.com/wireguard-nt/>. Before you unpack the zip, compare its checksum: `Get-FileHash` shows the one you have, and `.github/workflows/real-systems.yml` holds the one we expect. Without the driver the service refuses to connect and changes nothing.
2. Open the file. Windows warns that it does not know who made it, because nothing is signed yet. The service needs an administrator, so Windows asks for one too.
3. **Cave VPN** is then in the Start menu.

Only the service, without the window, can be built on any computer: `scripts/package.sh windows-x64` there, unpack the archive on Windows, put the driver beside `cavevpn-setup.exe`, and run `.\cavevpn-setup.exe install` in PowerShell as administrator.

If the Internet stays cut, in PowerShell as administrator:

```powershell
& "$env:ProgramFiles\Cave VPN\cavevpn.exe" doctor
& "$env:ProgramFiles\Cave VPN\cavevpn.exe" recover
```

Here a restart does not help: in strict mode the block holds after it too.

To remove it, open **Settings**, **Apps**, and remove Cave VPN like any other app. This gives the network back first. Your exits and settings stay in `C:\ProgramData\Cave VPN`, unless you choose there to delete them too. If you installed only the service, run `cavevpn-setup.exe uninstall` from the program folder as administrator.

## Tell us

Write what you saw in [I tried it on my computer](https://github.com/train-cell/cavevpn/issues/new?template=tried_it.yml), also when everything worked. Before you paste what `doctor` says, read it and take out addresses and names. If traffic left beside the tunnel, do not open an issue: [SECURITY.md](../../SECURITY.md) says how to tell us privately.
