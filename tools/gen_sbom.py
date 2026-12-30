#!/usr/bin/env python3
"""Checks the licence of every dependency and writes THIRD_PARTY_NOTICES.md.

    python3 tools/gen_sbom.py            write the notices and reports/sbom.cdx.json
    python3 tools/gen_sbom.py --check    fail if a licence is not allowed or the
                                         notices do not match the locked sources

Everything is read from the sources that the lockfiles pin: what a package says
about itself and the licence texts it brings along. Nothing is guessed. A
package without a clear answer stops the script.

It needs cargo, go and pnpm with their locked packages. cargo and go fetch what
is missing; for pnpm run `pnpm install --frozen-lockfile` first.
"""
import argparse
import collections
import dataclasses
import json
import os
import re
import shutil
import subprocess
import sys
import urllib.parse
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TEMPLATES = Path(__file__).resolve().parent / "licences"
# The resolver in the packages of the desktop app. Its build fails when these
# versions or texts are not the ones that went into the program.
RESOLVER = ROOT / "scripts" / "desktop" / "unbound"

# In the order in which we choose when a package offers several. Apache-2.0
# comes first because it is our own licence and grants patents.
ALLOWED = (
    "Apache-2.0",
    "Apache-2.0 WITH LLVM-exception",
    "MIT",
    "BSD-3-Clause",
    "BSD-2-Clause",
    "ISC",
    "Zlib",
    "Unlicense",
    "Unicode-3.0",
    "CC0-1.0",
    "MPL-2.0",
    "OFL-1.1",
    "ZPL-2.1",
)
# OFL-1.1 is a licence for fonts and says nothing sensible about code.
FONTS = re.compile(r"^@fontsource(-variable)?/")

# Licences allowed for one package each, and only while it takes part in building.
# tools/shipped_check.py searches the finished packages for them.
BUILD_ONLY = {
    # A table of browser versions that Babel reads to pick its settings, below
    # @vitejs/plugin-react. CC-BY-4.0 asks to name the source of what we pass
    # on, and we pass none of it on.
    ("caniuse-lite", "CC-BY-4.0"),
}

# Texts that no rule recognises, read by a person. A new one stops the script.
READ_BY_HAND = {
    ("modernc.org/libc", "LICENSE-3RD-PARTY.md"): "MIT and BSD parts, such as musl",
    ("modernc.org/sqlite", "LICENSE-3RD-PARTY.md"): "the texts of everything inside it",
    ("modernc.org/sqlite", "LICENSE-SQLITE"): "SQLite itself is in the public domain",
    ("modernc.org/memory", "LICENSE-LOGO"): "the address of a picture that we do not ship",
    ("unbound", "COPYRIGHT-bison"): "a parser made by Bison, whose exception allows any terms",
    ("mingw-w64", "COPYING.MinGW-w64-runtime.txt"): "ZPL-2.1 and short permissive texts; the LGPL in it is only for headers from Wine",
}

DESKTOP = "cavevpn-desktop-shell"
SYSTEMS = (
    "aarch64-apple-darwin",
    "x86_64-unknown-linux-gnu",
    "aarch64-unknown-linux-gnu",
    "x86_64-pc-windows-msvc",
)
# Build tools that leave a piece of themselves in what they build.
LEAVES_CODE = {"vite"}

LICENCE_FILE = re.compile(r"(?i)^((un)?licen[sc]e|copying|notice|copyright|patents)")
# What only this licence says. Spaces and line ends do not count.
SAYS = {
    "Apache-2.0": r"Apache License,? Version 2\.0",
    "MIT": r"Permission is hereby granted, free of charge, to any person obtaining a copy",
    "BSD-3-Clause": r"Redistribution and use in source and binary forms.{0,1500}(be used to endorse or promote|endorse)",
    "BSD-2-Clause": r"Redistribution and use in source and binary forms(?!.{0,1500}endorse)",
    "ISC": r"Permission to use, copy, modify, and(/or)? distribute this software for any purpose",
    "Zlib": r"Altered source versions must be plainly marked",
    "Unlicense": r"This is free and unencumbered software released into the public domain",
    "Unicode-3.0": r"UNICODE LICENSE V3",
    "CC0-1.0": r"CC0 (1\.0 Universal|Public Domain Dedication)",
    "MPL-2.0": r"Mozilla Public License,? (Version|v\.) ?2\.0",
    "OFL-1.1": r"SIL OPEN FONT LICENSE Version 1\.1",
    "GPL": r"GNU (LESSER |AFFERO |LIBRARY )?GENERAL PUBLIC LICENSE",
}


class Problem(Exception):
    pass


@dataclasses.dataclass
class Component:
    ecosystem: str
    name: str
    version: str
    declared: str
    chosen: tuple = ()
    shipped: bool = False
    folder: Path = None
    source: str = ""
    authors: tuple = ()
    licence_file: str = None  # if the package names one
    texts: list = dataclasses.field(default_factory=list)
    # Copyright lines out of texts that are otherwise the standard one.
    lines: list = dataclasses.field(default_factory=list)

    def __str__(self):
        return f"{self.ecosystem} {self.name} {self.version}"


# --- licences ---------------------------------------------------------------


def choose(expression, allowed=ALLOWED):
    """The licences we use out of an SPDX expression, or None if none will do.

    >>> choose("MIT OR GPL-3.0-only")
    ('MIT',)
    >>> choose("(MIT OR Apache-2.0) AND Unicode-3.0")
    ('Apache-2.0', 'Unicode-3.0')
    >>> choose("MIT AND GPL-3.0-only") is None
    True
    >>> choose("MIT/Apache-2.0")
    ('Apache-2.0',)
    >>> choose("Apache-2.0 WITH Classpath-exception-2.0") is None
    True
    >>> choose("SEE LICENSE IN file") is None
    True
    """
    words = re.findall(r"\(|\)|[^\s()]+", re.sub(r"(?<=\w)\s*/\s*(?=\w)", " OR ", expression or ""))

    def rank(found):
        return [-1] if not found else sorted((allowed.index(x) for x in found), reverse=True)

    def either():
        found = both()
        while words and words[0].upper() == "OR":
            words.pop(0)
            other = both()
            if found is None or (other is not None and rank(other) < rank(found)):
                found = other
        return found

    def both():
        found = one()
        while words and words[0].upper() == "AND":
            words.pop(0)
            other = one()
            found = None if found is None or other is None else tuple(dict.fromkeys(found + other))
        return found

    def one():
        if not words:
            raise ValueError
        word = words.pop(0)
        if word == "(":
            found = either()
            if not words or words.pop(0) != ")":
                raise ValueError
            return found
        if words and words[0].upper() == "WITH":
            words.pop(0)
            word += " WITH " + (words.pop(0) if words else "")
        return (word,) if word in allowed else None

    try:
        found = either()
    except ValueError:
        return None
    return None if words else found


def recognise(text):
    """Every licence whose words are in a text.

    >>> sorted(recognise("... GNU GENERAL PUBLIC LICENSE ..."))
    ['GPL']
    """
    flat = re.sub(r"[\s*#>|]+", " ", text)
    found = {name for name, words in SAYS.items() if re.search(words, flat, re.I | re.S)}
    # MPL-2.0 mentions the GNU licences by name, as ones it can be combined with.
    return found - {"GPL"} if "MPL-2.0" in found else found


def tidy(text):
    lines = [line.rstrip() for line in text.replace("\r\n", "\n").replace("\f", "\n").split("\n")]
    return "\n".join(lines).strip("\n")


def licence_files(folder, extra=None):
    """Name and text of the licence files of a package, in a fixed order."""
    found = {}
    for path in sorted(folder.iterdir()):
        if path.is_file() and LICENCE_FILE.match(path.name) and path.suffix not in (".rs", ".go", ".js", ".ts", ".html"):
            found[path.name] = path
        elif path.is_dir() and path.name.lower() in ("licenses", "licences"):
            found.update({f"{path.name}/{p.name}": p for p in sorted(path.iterdir()) if p.is_file()})
    if extra and (folder / extra).is_file():
        found.setdefault(Path(extra).name, folder / extra)
    return [(name, tidy(path.read_text(encoding="utf-8", errors="replace"))) for name, path in found.items()]


def standard_apache():
    """The terms alone. What follows them in our LICENSE carries our own name."""
    text, end, _ = (ROOT / "LICENSE").read_text(encoding="utf-8").partition("END OF TERMS AND CONDITIONS")
    return tidy(text + end)


# What the standard text says after its terms: how to use it, with a gap for a
# name. Many packages leave out the first part, some both.
AFTER_TERMS = re.compile(
    r"(appendix how to apply the apache license to your work .{0,700} identification within third party archives)?"
    r"( ?copyright [^\n]{0,200}?)?"
    r"( ?licensed under the apache license version 2 0 the license you may not use .{0,600} limitations under the license)?"
)


def only_apache(text):
    """The names in a plain Apache-2.0 text, or None if it says anything else.

    Most packages bring the same text with other line breaks. It is printed
    once, but a name that somebody filled in at the end has to stay.

    >>> only_apache(standard_apache())
    []
    >>> only_apache(standard_apache() + "\\n\\nCopyright 2020 Somebody")
    ['Copyright 2020 Somebody']
    >>> only_apache(standard_apache() + "\\n\\nThis part belongs to somebody else.") is None
    True
    >>> only_apache("Not for everybody. " + standard_apache()) is None
    True
    """

    def parts(t):
        head, _, tail = t.partition("END OF TERMS AND CONDITIONS")
        return (re.sub(r"[^a-z0-9]+", " ", x.lower().replace("https:", "http:")).strip() for x in (head, tail))

    (ours, _), (theirs, after) = parts(standard_apache()), parts(text)
    names = re.findall(r"^\W*(Copyright .*?)\s*$", text.partition("END OF TERMS AND CONDITIONS")[2], re.M)
    names = [n for n in names if not re.search(r"yyyy|name of copyright owner", n, re.I)]
    for name in names:  # judged on their own, so that the rest can be compared
        after = after.replace(re.sub(r"[^a-z0-9]+", " ", name.lower()).strip(), "copyright x", 1)
    after = re.sub(r"copyright x( copyright x)+", "copyright x", after)
    return names if theirs == ours and AFTER_TERMS.fullmatch(after) else None


# Texts without the name of anybody, so one package can lend them to another.
NAMELESS = ("MPL-2.0",)


def attach_texts(component, extra, lent):
    """Finds the texts that have to travel with a component."""
    missing = {licence: licence.split(" WITH ")[0] for licence in component.chosen}
    needed = dict(missing)
    for name, text in licence_files(component.folder, extra):
        says = recognise(text)
        covers = [licence for licence, base in needed.items() if base in says]
        if covers or re.match(r"(?i)^(notice|copyright|patents)", name):
            lines = only_apache(text) if covers == ["Apache-2.0"] else None
            if lines is None:
                component.texts.append(text)
            else:
                component.texts.append(standard_apache())
                component.lines += lines
        for licence in covers:
            missing.pop(licence, None)
    for licence, base in missing.items():
        # The package only names its licence. Its words are the same for all,
        # and the names come from the package itself.
        holder = ", ".join(re.sub(r"\s*<[^>]*>", "", a) for a in component.authors) or f"the authors of {component.name}"
        template = TEMPLATES / f"{base}.txt"
        if base == "Apache-2.0" and licence == base:
            component.texts.append(standard_apache())
        elif template.exists():
            component.texts.append(tidy(template.read_text(encoding="utf-8").replace("{holder}", holder)))
        elif base in lent:
            component.texts.append(lent[base])
        else:
            raise Problem(f"{component} brings no text for {licence}. Add tools/licences/{base}.txt")


def run(*command, cwd=ROOT, env=None):
    # On Windows pnpm is a .cmd file, which only starts by its whole name, and
    # text would be read in the code page of the computer.
    program = shutil.which(command[0]) or command[0]
    try:
        done = subprocess.run([program, *command[1:]], cwd=cwd, capture_output=True, encoding="utf-8", env={**os.environ, **(env or {})})
    except FileNotFoundError:
        raise Problem(f"{command[0]} is not installed")
    if done.returncode:
        raise Problem(f"`{' '.join(command[:4])} ...` failed:\n{done.stderr.strip()[-1500:]}")
    return done.stdout


# --- the three package managers ---------------------------------------------


def cargo():
    def metadata(*more):
        return json.loads(run("cargo", "metadata", "--locked", "--format-version", "1", *more))

    everything = metadata()
    packages = {p["id"]: p for p in everything["packages"]}
    ours = set(everything["workspace_members"])
    macros = {i for i, p in packages.items() if any("proc-macro" in t["kind"] for t in p["targets"])}

    shipped = set()
    root = next(i for i in ours if packages[i]["name"] == DESKTOP)
    for system in SYSTEMS:
        nodes = {n["id"]: n for n in metadata("--filter-platform", system)["resolve"]["nodes"]}
        waiting = [root]
        seen = set()
        while waiting:
            here = waiting.pop()
            if here in seen or here in macros:
                continue  # A macro runs while building and stays behind.
            seen.add(here)
            waiting += [d["pkg"] for d in nodes[here]["deps"] if any(k["kind"] is None for k in d["dep_kinds"])]
        shipped |= seen

    for i, p in sorted(packages.items(), key=lambda x: (x[1]["name"], x[1]["version"])):
        if i in ours:
            continue
        if p["source"] != "registry+https://github.com/rust-lang/crates.io-index":
            raise Problem(f"cargo {p['name']} does not come from crates.io, so its files may have been changed")
        yield Component(
            "cargo", p["name"], p["version"], p["license"] or "", folder=Path(p["manifest_path"]).parent,
            shipped=i in shipped, source=f"https://crates.io/crates/{p['name']}/{p['version']}", authors=tuple(p["authors"]),
            licence_file=p["license_file"],
        )


def speaking_files(package, folder):
    """The licences and texts of a package that names no licence itself."""
    found, files = set(), licence_files(folder)
    for name, text in files:
        says = recognise(text)
        if not says and not name.upper().startswith("PATENTS") and (package, name) not in READ_BY_HAND:
            raise Problem(f"{package}: nobody has read {name} yet")
        found |= set() if (package, name) in READ_BY_HAND else says
    return " AND ".join(sorted(found)), [text for _, text in files]


def golang():
    named = json.loads(run("go", "mod", "edit", "-json"))
    if named.get("Replace"):
        raise Problem("go.mod replaces a module, so its files may have been changed")
    line = "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}"
    shipped, all_of_them = set(), set()
    for system in ("darwin", "linux", "windows"):
        env = {"GOOS": system, "GOARCH": "amd64", "CGO_ENABLED": "0", "GOFLAGS": "-mod=readonly"}
        shipped |= set(run("go", "list", "-deps", "-f", line, "./...", env=env).split("\n"))
        all_of_them |= set(run("go", "list", "-deps", "-test", "-f", line, "./...", env=env).split("\n"))
    # go.mod also names modules that only the tools of a dependency use.
    seen = {module.split(" ")[0] for module in all_of_them}
    rest = [f"{r['Path']}@{r['Version']}" for r in named["Require"] if r["Path"] not in seen]
    if rest:
        decoder, text = json.JSONDecoder(), run("go", "mod", "download", "-json", *rest).strip()
        while text:
            module, end = decoder.raw_decode(text)
            all_of_them.add(f"{module['Path']} {module['Version']} {module['Dir']}")
            text = text[end:].lstrip()
    for module in sorted(all_of_them - {""}):
        path, version, folder = module.split(" ", 2)
        found, _ = speaking_files(path, Path(folder))
        yield Component(
            "go", path, version, found, folder=Path(folder),
            shipped=module in shipped, source=f"https://pkg.go.dev/{path}@{version}",
        )
    # Every Go program contains the runtime and the standard library.
    home = Path(run("go", "env", "GOROOT").strip())
    text = next((p for p in (home / "LICENSE", home.parent / "LICENSE") if p.exists()), None)
    if text is None:
        raise Problem("the Go installation has no LICENSE file")
    c = Component("go", "Go standard library", "", "BSD-3-Clause", shipped=True, source="https://go.dev", folder=text.parent)
    c.texts = [tidy(text.read_text(encoding="utf-8"))]
    yield c


def npm():
    lock = (ROOT / "pnpm-lock.yaml").read_text(encoding="utf-8")
    if re.search(r"^patchedDependencies:", lock, re.M):
        raise Problem("pnpm patches a package, so its files are not the published ones")
    # The last document is the workspace. One before it is pnpm itself.
    section = lock.split("\n---\n")[-1].split("\npackages:\n")[-1].split("\nsnapshots:\n")[0]
    wanted = {}
    for block in re.split(r"\n(?=  \S)", section):
        name = re.match(r"\s*'?(@?[^@'\s]+)@([^':\s(]+)'?:", block)
        if name:
            wanted[name.groups()] = re.search(r"^    (os|cpu|libc): ", block, re.M) is not None

    def listing(*more):
        text = run("pnpm", "-r", "licenses", "list", "--json", *more).strip()
        packages = json.loads(text) if text.startswith("{") else {}
        return {
            (p["name"], version): (p, licence, path)
            for licence, group in packages.items() for p in group for version, path in zip(p["versions"], p["paths"])
        }

    installed, shipped = listing(), listing("--prod")
    absent = sorted(f"{n}@{v}" for (n, v), one_system in wanted.items() if (n, v) not in installed and not one_system)
    if absent:
        raise Problem(f"not installed: {', '.join(absent[:5])}. Run `pnpm install --frozen-lockfile`")
    # pnpm calls a licence "Unknown" when it cannot find the files of a package.
    absent = sorted(f"{n}@{v}" for (n, v), (_, _, path) in installed.items() if not Path(path, "package.json").is_file())
    if absent:
        raise Problem(f"node_modules is older than the lockfile: {', '.join(absent[:5])}. Run `pnpm install --frozen-lockfile`")
    npm.elsewhere = len([1 for key in wanted if key not in installed])
    for (name, version), (p, licence, path) in sorted(installed.items()):
        yield Component(
            "npm", name, version, licence, folder=Path(path), shipped=(name, version) in shipped or name in LEAVES_CODE,
            source=f"https://www.npmjs.com/package/{name}/v/{version}", authors=(p["author"],) if p.get("author") else (),
        )


def resolver():
    """Debian's sources inside the bundled Unbound."""
    versions = dict(re.findall(r"^([A-Z]+)=(.*)$", (RESOLVER / "versions.env").read_text(encoding="utf-8"), re.M))
    by_hand = {"mingw-w64": "ZPL-2.1"}  # its one text is in READ_BY_HAND
    everywhere = {"unbound": "UNBOUND", "openssl": "OPENSSL", "libevent": "LIBEVENT", "zlib": "ZLIB", "libzstd": "ZSTD"}
    for place, names in (("licences", everywhere), ("licences-windows", {"mingw-w64": "MINGW"})):
        folders = sorted(p.name for p in (RESOLVER / place).iterdir() if p.is_dir())
        if folders != sorted(names):
            raise Problem(f"the bundled resolver has licence texts for {', '.join(folders)}, expected {', '.join(sorted(names))}")
        for name, key in names.items():
            folder = RESOLVER / place / name
            found, texts = speaking_files(name, folder)
            yield Component(
                "deb", name, versions[key], found or by_hand[name], folder=folder, shipped=True, texts=texts,
                source=f"https://snapshot.debian.org/package/{name}/{urllib.parse.quote(versions[key])}/",
            )


# --- the result ---------------------------------------------------------------


def judge(components):
    """Chooses a licence for each one and reports all that have none."""
    problems = []
    for c in components:
        c.chosen = choose(c.declared) or ()
        if (c.name, c.declared) in BUILD_ONLY and c.ecosystem == "npm":
            if c.shipped:
                problems.append(f"{c}: {c.declared} is only allowed while nothing of it ships")
            c.chosen = (c.declared,)
        elif not c.chosen:
            problems.append(f"{c}: {c.declared or 'no licence named'} is not on the list")
        elif "OFL-1.1" in c.chosen and not FONTS.match(c.name):
            problems.append(f"{c}: OFL-1.1 is only for fonts")
    if problems:
        raise Problem("licences that are not allowed:\n  " + "\n  ".join(problems))


def collect():
    components = [*cargo(), *golang(), *npm(), *resolver()]
    judge(components)
    lent = {}
    for c in components:
        for _, text in licence_files(c.folder, c.licence_file) if set(c.chosen) & set(NAMELESS) else ():
            lent.update({name: text for name in recognise(text) if name in NAMELESS})
    for c in components:
        if c.shipped and not c.texts:
            attach_texts(c, c.licence_file, lent)
    return components


INTRO = """# Third-party notices

Cave VPN is licensed under [Apache-2.0](LICENSE). It contains the work of the people below, under their own licences.

`tools/gen_sbom.py` writes this file from the sources that the lockfiles pin. Do not edit it. Where a package offers several licences, "Used under" names the one we chose.

All parts are used as published, without changes. The source of each one, including those under MPL-2.0, is at the address in the table.

## Data and pictures

- **Map**: [Natural Earth](https://www.naturalearthdata.com/about/terms-of-use/), in the public domain.
- **SQLite**, inside `modernc.org/sqlite`: in the public domain.
- **Filter lists** in `data/filters/bundled/`: starter entries of this project. Community lists are downloaded by the person who wants them and are not part of the packages.

## Programs that are not part of the packages

Cave VPN talks to these if they are installed. They keep their own licences: WireGuard in the Linux kernel and `wireguard-tools` (GPL-2.0), nftables (GPL-2.0) and, on the gateway and the exit server, the Unbound of their system (BSD-3-Clause).

The desktop app brings its own Unbound. It is built from the sources of Debian, with its security fixes, and contains OpenSSL. On Linux it also contains libevent, zlib and zstd, and on Windows the C library of mingw-w64. They are listed below with Debian's version numbers.
"""


def notices(components):
    shipped = [c for c in components if c.shipped]
    lines = [INTRO, "## Components", "", "| Component | Version | Used under | Offered under |", "|---|---|---|---|"]
    for c in shipped:
        used = " and ".join(c.chosen)
        offered = c.declared if c.declared.replace(" AND ", " and ") != used else ""
        lines.append(f"| [{c.name}]({c.source}) | {c.version} | {used} | {offered} |")
    named = [c for c in shipped if c.lines]
    lines += ["", "## Copyright lines", "", "From packages that bring the standard text of Apache-2.0 with a name filled in.", ""]
    lines += [f"- {c.name} {c.version}: {'; '.join(dict.fromkeys(c.lines))}" for c in named]
    lines += ["", "## Licence texts"]
    users = collections.OrderedDict()
    for c in shipped:
        for text in c.texts:
            users.setdefault(text, []).append(f"{c.name} {c.version}".strip())
    # The text that most components share comes first.
    for text, names in sorted(users.items(), key=lambda x: (-len(x[1]), x[1][0].lower(), x[0])):
        fence = "`" * max(3, max((len(m) + 1 for m in re.findall(r"`{3,}", text)), default=3))
        lines += ["", f"### {', '.join(dict.fromkeys(names))}", "", f"{fence}text", text, fence]
    return "\n".join(lines) + "\n"


def sbom(components):
    kinds = {"cargo": "cargo", "go": "golang", "npm": "npm", "deb": "deb/debian"}
    return json.dumps(
        {
            "bomFormat": "CycloneDX",
            "specVersion": "1.5",
            "version": 1,
            "metadata": {
                "component": {"type": "application", "name": "cave-vpn", "licenses": [{"license": {"id": "Apache-2.0"}}]}
            },
            "components": [
                {
                    "type": "library",
                    "name": c.name,
                    "version": c.version,
                    "scope": "required" if c.shipped else "excluded",
                    "licenses": [{"expression": " AND ".join(c.chosen)}],
                    **({"purl": f"pkg:{kinds[c.ecosystem]}/{c.name.replace('@', '%40')}@{urllib.parse.quote(c.version)}"} if c.version else {}),
                }
                for c in components
            ],
        },
        indent=2,
    ) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--check", action="store_true", help="change nothing and fail if something is wrong")
    options = parser.parse_args()
    try:
        components = collect()
    except Problem as problem:
        print(f"licences FAIL: {problem}", file=sys.stderr)
        return 1
    text, path = notices(components), ROOT / "THIRD_PARTY_NOTICES.md"
    if options.check:
        if not path.exists() or path.read_text(encoding="utf-8") != text:
            print("THIRD_PARTY_NOTICES.md does not match the locked sources. Run python3 tools/gen_sbom.py", file=sys.stderr)
            return 1
    else:
        path.write_text(text, encoding="utf-8")
        (ROOT / "reports").mkdir(exist_ok=True)
        (ROOT / "reports" / "sbom.cdx.json").write_text(sbom(components), encoding="utf-8")
    shipped = sum(c.shipped for c in components)
    print(
        f"licences ok: {len(components)} dependencies checked, {shipped} of them ship with their texts, "
        f"{npm.elsewhere} npm packages for other systems are not installed here and not checked"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
