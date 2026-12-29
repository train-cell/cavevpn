#!/usr/bin/env python3
"""Build the Debian package for home gateways and exit servers.

It needs only Go and Python, so it also runs on a Mac. The result depends on
the sources and the version and on nothing else: the same input gives the same
bytes. Build the admin panel first with
    pnpm --filter @cavevpn/admin-web build

Usage: deploy/build_deb.py --version 0.1.0 --arch arm64 [--out dist]
"""
from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import os
import pathlib
import subprocess
import sys
import tarfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
NAME = "cavevpn-gateway"
UNITS = "usr/lib/systemd/system"
EPOCH = int(os.environ.get("SOURCE_DATE_EPOCH", "1767225600"))

# Unbound tells since 1.16 why it refuses an answer. Without that a false
# signature would look like a provider that is silent.
CONTROL = """Package: {name}
Version: {version}
Architecture: {arch}
Section: net
Priority: optional
Maintainer: Cave VPN contributors <noreply@cavevpn.invalid>
Installed-Size: {size}
Depends: systemd (>= 249), nftables (>= 1.0.2), unbound (>= 1.16), dns-root-data, ca-certificates, iproute2
Conflicts: cave-vpn
Description: Cave VPN home gateway and exit server
 WireGuard gateway with filtering resolvers and strict paths for each group of
 devices, or an own exit server somewhere else. Nothing changes on the machine
 until "cavectl setup" or "cavectl exit init" is run.
 .
 It belongs on a computer or virtual machine of its own and cannot be installed
 next to the Cave VPN desktop app.
"""

# The distribution's unbound package starts a resolver for the machine itself
# as soon as it is installed, and with resolvconf that one becomes the DNS
# server of the machine at its next start. We only need the program. When unbound arrives together
# with us it is therefore installed but switched off, the way an administrator
# would do it, so later updates of it leave it off too. An unbound that was
# there before stays exactly as it is, and so does one that somebody switches on
# later: this happens once, in the installation that brings it.
#
# A condition holds its start back until our turn to configure comes. A mask
# would do that too, but then the helper of Debian does not note that the unit
# was enabled, takes the next update for a new installation and starts it. Our
# turn may never come, when another package of the same run fails. So a small
# unit waits for the package system to finish and cleans up in any case.
OWN_UNBOUND = """
new=/run/cavevpn-new-unbound
settle_unbound() {
    for unit in unbound.service unbound-resolvconf.service; do
        rm -f /run/systemd/system/$unit.d/cavevpn-install.conf
        rmdir /run/systemd/system/$unit.d 2>/dev/null || true
    done
    if [ -d /run/systemd/system ]; then systemctl daemon-reload; fi
    # Its own last step is still to come when the run broke before that, or when
    # the dependencies are installed afterwards. Then our last step does this.
    [ "$(dpkg-query -W -f '${db:Status-Status}' unbound 2>/dev/null)" = installed ] || return 0
    systemctl --quiet disable $1 unbound.service unbound-resolvconf.service 2>/dev/null || true
    mkdir -p /var/lib/cavevpn-package
    touch /var/lib/cavevpn-package/unbound-off # so that purging can say it
    rm -f $new
}
"""

PREINST = """#!/bin/sh
set -e
if [ "$1" = install ]; then
    read -r status configured <<X || true
$(dpkg-query -W -f '${db:Status-Status} ${Config-Version}' unbound 2>/dev/null)
X
    case "$status" in
        installed|triggers-*) arrives= ;;
        unpacked|half-*) if [ -n "$configured" ]; then arrives=; else arrives=1; fi ;;
        *) arrives=1 ;;
    esac
    if [ -n "$arrives" ]; then
        touch /run/cavevpn-new-unbound
        if [ -d /run/systemd/system ]; then
            for unit in unbound.service unbound-resolvconf.service; do
                mkdir -p /run/systemd/system/$unit.d
                printf '[Unit]\\nConditionPathExists=!/run/cavevpn-new-unbound\\n' > /run/systemd/system/$unit.d/cavevpn-install.conf
            done
            systemctl daemon-reload
            cat > /run/cavevpn-install-end <<'X'
""" + OWN_UNBOUND + """
# The lock is held for the whole run, by apt as well as by dpkg alone.
lock=$(stat -c %i /var/lib/dpkg/lock-frontend)
while grep -q ":$lock " /proc/locks; do sleep 1; done
if [ -e $new ]; then settle_unbound; fi
rm -f /run/cavevpn-install-end
X
            systemd-run --quiet --collect --unit=cavevpn-install-end /bin/sh /run/cavevpn-install-end || true
        fi
    fi
fi
"""

POSTINST = """#!/bin/sh
set -e
""" + OWN_UNBOUND + """
if [ "$1" = configure ]; then
    mkdir -p /var/lib/cavevpn-package
    if [ -e $new ]; then settle_unbound --now; fi
    if aa-enabled --quiet 2>/dev/null; then
        apparmor_parser -r -T -W /etc/apparmor.d/cavevpn-resolver || echo "The AppArmor profile of the name service could not be loaded. Run: sudo cavectl doctor" >&2
    fi
    # Purging removes only the accounts that are made here.
    for name in cavevpn cavevpn-dns; do
        getent passwd "$name" >/dev/null || echo "passwd $name" >> /var/lib/cavevpn-package/accounts
        getent group "$name" >/dev/null || echo "group $name" >> /var/lib/cavevpn-package/accounts
    done
    systemd-sysusers cavevpn-gateway.conf
    systemd-tmpfiles --create cavevpn-gateway.conf
    if [ -d /run/systemd/system ]; then
        systemctl daemon-reload
        # Devices stay connected: the helper leaves the tunnel up while it restarts.
        for unit in cavevpn-net-helper.service cavevpn-gatewayd.service; do
            if systemctl is-active --quiet "$unit"; then systemctl restart "$unit"; fi
        done
    fi
    if [ ! -e /etc/cavevpn/host.json ]; then
        echo "Installed. Nothing has changed on this machine yet."
        echo "Home gateway: sudo cavectl setup --dry-run"
        echo "Exit server:  the app shows the command when you add an exit"
    fi
fi
"""

PRERM = """#!/bin/sh
set -e
if [ "$1" = remove ]; then
    if [ -e /etc/cavevpn/host.json ]; then cavectl uninstall --keep-data --yes > /dev/null; fi
    if [ -d /run/systemd/system ]; then systemctl stop cavevpn.slice || true; fi
    if aa-enabled --quiet 2>/dev/null; then apparmor_parser -R /etc/apparmor.d/cavevpn-resolver 2>/dev/null || true; fi
fi
"""

POSTRM = """#!/bin/sh
set -e
""" + OWN_UNBOUND + """
unbound_stays() {
    if [ "$(dpkg-query -W -f '${db:Status-Status}' unbound 2>/dev/null)" = installed ] && ! systemctl --quiet is-enabled unbound.service 2>/dev/null; then
        echo "The package unbound stays installed and switched off."
        echo "Switch it on: sudo systemctl enable --now unbound"
        echo "Remove it:    sudo apt purge unbound"
    fi
}
case "$1" in
    abort-install|remove|purge|disappear)
        if [ -e $new ]; then
            settle_unbound
            rm -f $new
            if [ "$1" = abort-install ]; then
                unbound_stays
                rm -f /var/lib/cavevpn-package/unbound-off
                rmdir /var/lib/cavevpn-package 2>/dev/null || true
            fi
        fi ;;
esac
if [ "$1" = purge ]; then
    rm -f /etc/apparmor.d/local/cavevpn-resolver /etc/apparmor.d/disable/cavevpn-resolver
    find /var/cache/apparmor -name cavevpn-resolver -delete 2>/dev/null || true
    rm -rf /etc/cavevpn /var/lib/cavevpn-gateway /var/lib/cavevpn-net /var/lib/cavevpn-filters /var/lib/cavevpn-dns /var/lib/cavevpn-setup /run/cavevpn-net /run/cavevpn-gateway /run/cavevpn-dns
    # Everything these accounts owned is gone, so their numbers are free again.
    # One that was there before us stays, and so does one that a package which
    # came later declares as its own.
    for name in cavevpn cavevpn-dns; do
        if grep -qsE "^[ugm]!?[[:space:]]+$name([[:space:]]|$)" /usr/lib/sysusers.d/*.conf /etc/sysusers.d/*.conf; then continue; fi
        if grep -qsx "passwd $name" /var/lib/cavevpn-package/accounts && getent passwd "$name" >/dev/null; then userdel "$name" || true; fi
        if grep -qsx "group $name" /var/lib/cavevpn-package/accounts && getent group "$name" >/dev/null; then groupdel "$name" || true; fi
    done
    if [ -e /var/lib/cavevpn-package/unbound-off ]; then unbound_stays; fi
    rm -rf /var/lib/cavevpn-package
fi
if [ -d /run/systemd/system ]; then systemctl daemon-reload || true; fi
"""


def build(arch: str, version: str) -> dict[str, tuple[bytes, int]]:
    files: dict[str, tuple[bytes, int]] = {}
    env = dict(os.environ, GOOS="linux", GOARCH=arch, CGO_ENABLED="0")
    for program, place in (("cavectl", "usr/bin"), ("gatewayd", "usr/lib/cavevpn"), ("net-helper", "usr/lib/cavevpn")):
        out = pathlib.Path(subprocess.check_output(["mktemp"], text=True).strip())
        try:
            flags = f"-s -w -buildid= -X github.com/train-cell/cavevpn/internal/gatewayhost.Version={version}"
            subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", f"-ldflags={flags}", "-o", str(out), f"./cmd/{program}"], cwd=ROOT, env=env, check=True)
            files[f"{place}/{program}"] = (out.read_bytes(), 0o755)
        finally:
            out.unlink(missing_ok=True)
    linux = ROOT / "deploy/linux"
    for unit in sorted([*linux.glob("*.service"), *linux.glob("*.slice")]):
        files[f"{UNITS}/{unit.name}"] = (unit.read_bytes(), 0o644)
    for source, place in (("sysusers.conf", "sysusers.d"), ("tmpfiles.conf", "tmpfiles.d"), ("modules.conf", "modules-load.d")):
        files[f"usr/lib/{place}/{NAME}.conf"] = ((linux / source).read_bytes(), 0o644)
    files["etc/apparmor.d/cavevpn-resolver"] = ((linux / "apparmor.conf").read_bytes(), 0o644)
    for source in sorted((ROOT / "data/filters/bundled").iterdir()):
        files[f"usr/share/cavevpn/filters/{source.name}"] = (source.read_bytes(), 0o644)
    panel = ROOT / "apps/admin-web/dist"
    if not (panel / "index.html").exists():
        sys.exit("The admin panel is not built. Run: pnpm --filter @cavevpn/admin-web build")
    # A panel from before a change of the API locks its owner out.
    built = (panel / "index.html").stat().st_mtime
    parts = [ROOT / "apps/admin-web/index.html", *(ROOT / "apps/admin-web/src").rglob("*"), *(ROOT / "packages/ui/src").rglob("*")]
    if newer := next((p for p in parts if p.is_file() and p.stat().st_mtime > built), None):
        sys.exit(f"The admin panel is older than {newer.relative_to(ROOT)}. Run: pnpm --filter @cavevpn/admin-web build")
    for source in sorted(p for p in panel.rglob("*") if p.is_file() and p.suffix != ".map"):
        place, data = f"usr/share/cavevpn/panel/{source.relative_to(panel).as_posix()}", source.read_bytes()
        files[place] = (data, 0o644)
        # Compressed once here, so that a small gateway never does it. The
        # panel is often opened over a slow line.
        if source.suffix in {".js", ".css", ".html", ".svg"} and len(data) > 1024:
            files[f"{place}.gz"] = (gzip.compress(data, 9, mtime=0), 0o644)
    doc = f"usr/share/doc/{NAME}"
    # Next to the installed file there is no repository to link into.
    web = "](https://github.com/train-cell/cavevpn/blob/main/"
    readme = (linux / "README.md").read_text().replace("](../../", web).replace("](../", web + "deploy/")
    files[f"{doc}/README.md"] = (readme.encode(), 0o644)
    files[f"{doc}/copyright"] = ((ROOT / "LICENSE").read_bytes(), 0o644)
    # The licences of the libraries ask for their texts to travel with them.
    files[f"{doc}/THIRD_PARTY_NOTICES.md"] = ((ROOT / "THIRD_PARTY_NOTICES.md").read_bytes(), 0o644)
    return files


def archive(files: dict[str, tuple[bytes, int]]) -> bytes:
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.GNU_FORMAT) as tar:
        folders = sorted({str(p) for f in files for p in pathlib.PurePosixPath(f).parents if str(p) != "."})
        for folder in [".", *folders]:
            info = tarfile.TarInfo("./" if folder == "." else f"./{folder}/")
            info.type, info.mode, info.mtime, info.uname, info.gname = tarfile.DIRTYPE, 0o755, EPOCH, "root", "root"
            tar.addfile(info)
        for name in sorted(files):
            data, mode = files[name]
            info = tarfile.TarInfo(f"./{name}")
            info.size, info.mode, info.mtime, info.uname, info.gname = len(data), mode, EPOCH, "root", "root"
            tar.addfile(info, io.BytesIO(data))
    return gzip.compress(raw.getvalue(), 9, mtime=0)


def package(files: dict[str, tuple[bytes, int]], arch: str, version: str) -> bytes:
    size = sum(len(d) for d, _ in files.values()) // 1024
    sums = "".join(f"{hashlib.md5(files[n][0]).hexdigest()}  {n}\n" for n in sorted(files))
    control = archive({
        "control": (CONTROL.format(name=NAME, version=version, arch=arch, size=size).encode(), 0o644),
        "md5sums": (sums.encode(), 0o644),
        # Changes an administrator makes to these survive an upgrade.
        "conffiles": ("".join(f"/{n}\n" for n in sorted(files) if n.startswith("etc/")).encode(), 0o644),
        "preinst": (PREINST.encode(), 0o755), "postinst": (POSTINST.encode(), 0o755), "prerm": (PRERM.encode(), 0o755), "postrm": (POSTRM.encode(), 0o755),
    })
    out = io.BytesIO(b"!<arch>\n")
    out.seek(0, io.SEEK_END)
    for name, data in (("debian-binary", b"2.0\n"), ("control.tar.gz", control), ("data.tar.gz", archive(files))):
        out.write(f"{name:<16}{EPOCH:<12}{0:<6}{0:<6}{0o100644:<8o}{len(data):<10}`\n".encode())
        out.write(data + (b"\n" if len(data) % 2 else b""))
    return out.getvalue()


def main() -> None:
    args = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    args.add_argument("--version", required=True)
    args.add_argument("--arch", choices=("amd64", "arm64"), required=True)
    args.add_argument("--out", default=str(ROOT / "dist"))
    a = args.parse_args()
    data = package(build(a.arch, a.version), a.arch, a.version)
    folder = pathlib.Path(a.out)
    folder.mkdir(parents=True, exist_ok=True)
    path = folder / f"{NAME}_{a.version}_{a.arch}.deb"
    path.write_bytes(data)
    print(f"{hashlib.sha256(data).hexdigest()}  {path}")


if __name__ == "__main__":
    main()
