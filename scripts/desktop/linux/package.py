#!/usr/bin/env python3
"""Puts the app, the service, the guard and the resolver into one package.

    package.py --out FOLDER --app PROGRAM --unbound PROGRAM [--deb] [--rpm]

Runs on Linux and builds for the architecture it runs on. It needs Go and the
packaging tools: dpkg-dev for a .deb, rpm for an .rpm. The same input gives the
same packages.
"""
import argparse
import hashlib
import os
import platform
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
NAME = "cave-vpn"
HOME = "https://github.com/train-cell/cavevpn"
# Architecture: Go, Debian, RPM
MACHINES = {"x86_64": ("amd64", "amd64", "x86_64"), "aarch64": ("arm64", "arm64", "aarch64")}
SUMMARY = "VPN app for your own WireGuard exits"
DESCRIPTION = """\
Connects this computer through a WireGuard server that you choose, checks where
the traffic goes out, and filters ads and trackers by name. The package holds
the app, its service, a guard for the time before the tunnel, and a resolver of
its own. It does not change the DNS service of the system.

It cannot share a computer with the Cave VPN gateway. Put the gateway on a
computer or a virtual machine of its own."""


def run(*command, **more):
    return subprocess.run([str(c) for c in command], check=True, text=True, **more)


def version():
    return re.search(r'^version = "(.*)"$', (ROOT / "Cargo.toml").read_text(), re.M).group(1)


def tree(stage, options, arch):
    """Everything as it will be on the computer."""

    def put(source, place, mode=0o644):
        to = stage / place
        to.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, to)
        to.chmod(mode)

    put(options.app, "usr/bin/cave-vpn", 0o755)
    put(options.unbound, "usr/libexec/cavevpn/unbound", 0o755)
    env = {**os.environ, "GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0"}
    for source, name in (("cmd/cavevpn-agent", "cavevpn-agent"), ("native/linux/cavevpn-guard", "cavevpn-guard")):
        flags = f"-s -w -buildid= -X main.version={options.version}"
        run("go", "build", "-trimpath", "-buildvcs=false", f"-ldflags={flags}", "-o", stage / "usr/libexec/cavevpn" / name, f"./{source}", cwd=ROOT, env=env)
        (stage / "usr/libexec/cavevpn" / name).chmod(0o755)
    # The same program under its second name shows and undoes the changes.
    (stage / "usr/bin/cavevpn").symlink_to("../libexec/cavevpn/cavevpn-agent")

    put(ROOT / "cmd/cavevpn-agent/cavevpn-agent.service", "usr/lib/systemd/system/cavevpn-agent.service")
    put(ROOT / "native/linux/cavevpn-guard.service", "usr/lib/systemd/system/cavevpn-guard.service")
    # The gateway has a cavevpn.conf of its own.
    put(ROOT / "native/linux/cavevpn.sysusers", "usr/lib/sysusers.d/cavevpn-desktop.conf")

    put(HERE / "cave-vpn.desktop", "usr/share/applications/cave-vpn.desktop")
    put(HERE / "cave-vpn.metainfo.xml", "usr/share/metainfo/io.github.train-cell.cave-vpn.metainfo.xml")
    icons = ROOT / "apps/desktop/src-tauri/icons"
    for file, size in (("32x32.png", 32), ("64x64.png", 64), ("128x128.png", 128), ("128x128@2x.png", 256), ("icon.png", 512)):
        put(icons / file, f"usr/share/icons/hicolor/{size}x{size}/apps/cave-vpn.png")
    put(ROOT / "LICENSE", f"usr/share/doc/{NAME}/copyright")
    put(ROOT / "THIRD_PARTY_NOTICES.md", f"usr/share/doc/{NAME}/THIRD_PARTY_NOTICES.md")
    for path in [stage, *stage.rglob("*")]:
        if path.is_dir():
            path.chmod(0o755)
        os.utime(path, (options.epoch, options.epoch), follow_symlinks=False)


def script(name):
    return (HERE / name).read_text()


def deb(stage, options, arch):
    work = stage.parent / "deb"
    (work / "debian").mkdir(parents=True)
    # Debian's own tool finds out which libraries the app needs, and from which
    # version on.
    (work / "debian/control").write_text(f"Source: {NAME}\n\nPackage: {NAME}\nArchitecture: any\n")
    found = run("dpkg-shlibdeps", "-O", stage / "usr/bin/cave-vpn", stage / "usr/libexec/cavevpn/unbound", cwd=work, stdout=subprocess.PIPE).stdout
    libraries = re.search(r"^shlibs:Depends=(.*)$", found, re.M).group(1)
    size = sum(p.stat().st_size for p in stage.rglob("*") if p.is_file() and not p.is_symlink()) // 1024
    description = "\n".join(" " + (line or ".") for line in DESCRIPTION.split("\n"))
    control = stage.parent / "root/DEBIAN"
    shutil.copytree(stage, control.parent, symlinks=True)
    control.mkdir()
    (control / "control").write_text(
        f"Package: {NAME}\nVersion: {options.version}\nArchitecture: {arch}\nSection: net\nPriority: optional\n"
        f"Maintainer: Cave VPN contributors <noreply@cavevpn.invalid>\nInstalled-Size: {size}\nHomepage: {HOME}\n"
        f"Depends: {libraries}, systemd (>= 249), nftables (>= 1.0.2), ca-certificates\nConflicts: cavevpn-gateway\n"
        f"Description: {SUMMARY}\n{description}\n"
    )
    files = sorted(p for p in stage.rglob("*") if p.is_file() and not p.is_symlink())
    (control / "md5sums").write_text("".join(f"{hashlib.md5(p.read_bytes()).hexdigest()}  {p.relative_to(stage)}\n" for p in files))
    # "configure" names the version before. It does so too when the package
    # comes back after a removal. The links that start the services stay until
    # a purge, so they are as the administrator left them.
    scripts = {
        "postinst": '[ "$1" = configure ] || exit 0\nif [ -z "${2:-}" ]; then set -- first; else set -- upgrade; fi\n' + script("after-install.sh"),
        "prerm": '[ "$1" = remove ] || exit 0\n' + script("before-remove.sh"),
        "postrm": 'if [ "$1" = remove ]; then\n' + script("after-remove.sh") + 'fi\nif [ "$1" = purge ]; then\n' + script("after-purge.sh") + "fi\n",
    }
    for name, text in scripts.items():
        (control / name).write_text("#!/bin/sh\nset -e\n" + text)
        (control / name).chmod(0o755)
    for path in (control.parent, control, *control.iterdir()):
        os.utime(path, (options.epoch, options.epoch))
    out = options.out / f"{NAME}_{options.version}_{arch}.deb"
    run("dpkg-deb", "--root-owner-group", "-Zxz", "--build", control.parent, out, stdout=subprocess.DEVNULL)
    return out


def rpm(stage, options, arch):
    work = stage.parent / "rpm"
    work.mkdir()
    # A system can be set up to leave documentation out. The licences of what
    # we ship have to be there anyway, and Fedora has a folder for them.
    stage = Path(shutil.copytree(stage, work / "tree", symlinks=True))
    texts, licences = stage / "usr/share/doc" / NAME, stage / "usr/share/licenses" / NAME
    licences.mkdir(parents=True)
    (texts / "copyright").rename(licences / "LICENSE")
    (texts / "THIRD_PARTY_NOTICES.md").rename(licences / "THIRD_PARTY_NOTICES.md")
    texts.rmdir()
    listed = []
    for path in sorted(p for p in stage.rglob("*") if not p.is_dir() or p.name in ("cavevpn", NAME)):
        place = "/" + path.relative_to(stage).as_posix()
        kind = "%dir " if path.is_dir() else "%license " if "/share/licenses/" in place else ""
        listed.append(f"{kind}{place}")
    spec = work / f"{NAME}.spec"
    spec.write_text(f"""\
%global debug_package %{{nil}}
%global __os_install_post %{{nil}}
%global _build_id_links none
%global use_source_date_epoch_as_buildtime 1
%global clamp_mtime_to_source_date_epoch 1
%global _buildhost cavevpn
%global _binary_payload w19.zstdio
Name: {NAME}
Version: {options.version}
Release: 1
Summary: {SUMMARY}
License: Apache-2.0 AND BSD-2-Clause AND BSD-3-Clause AND CC0-1.0 AND ISC AND MIT AND MPL-2.0 AND OFL-1.1 AND Unicode-3.0 AND Unlicense AND Zlib
URL: {HOME}
Requires: systemd >= 249
Requires: nftables >= 1.0.2
Requires: ca-certificates
Requires(post): systemd
Requires(preun): systemd
Conflicts: cavevpn-gateway

%description
{DESCRIPTION}

%install
cp -a {stage}/. %{{buildroot}}/

%post
set -e
if [ "$1" = 1 ]; then set -- first; else set -- upgrade; fi
{script("after-install.sh")}
%preun
set -e
[ "$1" = 0 ] || exit 0
{script("before-remove.sh")}
systemctl --quiet --no-reload disable cavevpn-agent.service cavevpn-guard.service || true

%postun
[ "$1" = 0 ] || exit 0
{script("after-remove.sh")}
if [ -d /var/lib/cavevpn ]; then
    echo "Your exits and settings are still in /var/lib/cavevpn. To delete them: sudo rm -r /var/lib/cavevpn"
fi

%files
%defattr(-,root,root,-)
""" + "\n".join(listed) + "\n")
    env = {**os.environ, "SOURCE_DATE_EPOCH": str(options.epoch)}
    done = subprocess.run(
        ["rpmbuild", "-bb", "--target", arch, "--define", f"_topdir {work}", "--define", f"_rpmdir {work}/out", spec],
        env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
    )
    if done.returncode:
        sys.exit(done.stdout[-3000:])
    built = next((work / "out").rglob("*.rpm"))
    return Path(shutil.copy(built, options.out / built.name))


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--app", type=Path, required=True)
    parser.add_argument("--unbound", type=Path, required=True)
    parser.add_argument("--version", default=version(), help="for tests of an upgrade (default: the one in Cargo.toml)")
    parser.add_argument("--deb", action="store_true")
    parser.add_argument("--rpm", action="store_true")
    options = parser.parse_args()
    options.out = options.out.resolve()
    options.out.mkdir(parents=True, exist_ok=True)
    # The date inside the packages, instead of the time of building.
    options.epoch = int(os.environ.get("SOURCE_DATE_EPOCH", "1767225600"))
    go, debian, fedora = MACHINES[platform.machine()]
    with tempfile.TemporaryDirectory(prefix="cavevpn-package-") as work:
        stage = Path(work, "stage")
        stage.mkdir()
        tree(stage, options, go)
        for wanted, build, arch in ((options.deb, deb, debian), (options.rpm, rpm, fedora)):
            if wanted:
                file = build(stage, options, arch)
                print(f"{hashlib.sha256(file.read_bytes()).hexdigest()}  {file}")


if __name__ == "__main__":
    main()
