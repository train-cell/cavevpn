#!/usr/bin/env python3
"""The licence check has to stop what is not allowed and never guess."""
import doctest
import io
import re
import shutil
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "tools"))
import gen_sbom  # noqa: E402 - needs the path above
import shipped_check  # noqa: E402
from gen_sbom import Component, Problem, attach_texts, choose, judge  # noqa: E402


def package(files, declared="MIT", **more):
    folder = Path(tempfile.mkdtemp(prefix="cavevpn-licence-"))
    for name, text in files.items():
        (folder / name).write_text(text)
    c = Component("cargo", "some-package", "1.0.0", declared, choose(declared) or (), True, folder, **more)
    return c


MIT = (gen_sbom.TEMPLATES / "MIT.txt").read_text().replace("{holder}", "2020 Somebody")


class Licences(unittest.TestCase):
    def test_what_is_not_on_the_list_stops_the_check(self):
        for bad in ("GPL-3.0-only", "AGPL-3.0", "LGPL-2.1-or-later", "MIT AND GPL-2.0", "SSPL-1.0", "CC-BY-4.0", "", "UNLICENSED"):
            with self.assertRaises(Problem, msg=bad):
                judge([Component("npm", "x", "1", bad)])

    def test_a_choice_is_recorded(self):
        c = Component("cargo", "x", "1", "MIT OR Apache-2.0 OR LGPL-2.1-or-later")
        judge([c])
        self.assertEqual(c.chosen, ("Apache-2.0",))

    def test_the_font_licence_is_only_for_fonts(self):
        judge([Component("npm", "@fontsource/inter", "5", "OFL-1.1")])
        with self.assertRaises(Problem):
            judge([Component("npm", "some-code", "1", "OFL-1.1")])

    def test_the_text_and_the_name_travel_along(self):
        c = package({"LICENSE": MIT, "README": "hello"})
        attach_texts(c, None, {})
        self.assertEqual([gen_sbom.tidy(MIT)], c.texts)

    def test_a_notice_file_travels_along(self):
        c = package({"LICENSE-APACHE": gen_sbom.standard_apache(), "NOTICE": "Made by Somebody"}, "Apache-2.0")
        attach_texts(c, None, {})
        self.assertIn("Made by Somebody", c.texts)

    def test_a_missing_text_names_the_authors_of_that_package(self):
        c = package({}, authors=("Ada <ada@example.org>",))
        attach_texts(c, None, {})
        self.assertIn("Copyright (c) Ada\n", c.texts[0])
        self.assertNotIn("@", c.texts[0])

    def test_a_missing_text_without_a_standard_one_stops_the_check(self):
        c = package({}, "Zlib")
        with self.assertRaises(Problem):
            attach_texts(c, None, {})

    def test_our_own_name_is_not_put_on_the_work_of_others(self):
        self.assertNotIn("Cave VPN", gen_sbom.standard_apache())


class Resolver(unittest.TestCase):
    """The programs inside the bundled Unbound."""

    def setUp(self):
        real, self.folder = gen_sbom.RESOLVER, Path(tempfile.mkdtemp(prefix="cavevpn-resolver-"))
        for place in ("licences", "licences-windows"):
            shutil.copytree(real / place, self.folder / place)
        shutil.copy(real / "versions.env", self.folder)
        gen_sbom.RESOLVER = self.folder
        self.addCleanup(shutil.rmtree, self.folder)
        self.addCleanup(setattr, gen_sbom, "RESOLVER", real)

    def test_every_part_is_listed_with_its_version_and_texts(self):
        found = list(gen_sbom.resolver())
        judge(found)
        self.assertEqual(["unbound", "openssl", "libevent", "zlib", "libzstd", "mingw-w64"], [c.name for c in found])
        self.assertTrue(all(c.shipped and c.texts and re.match(r"(1:)?[0-9]+\.[0-9]", c.version) for c in found), found)
        self.assertTrue(any("NLnet Labs" in text for text in found[0].texts))
        self.assertTrue(any("SipHash" in text for text in found[0].texts))

    def test_another_licence_inside_it_stops_the_check(self):
        with (self.folder / "licences/unbound/COPYRIGHT-parts").open("a") as f:
            f.write("\nutil/new.c\n\nUnder the GNU General Public License, version 3.\n")
        with self.assertRaises(Problem):
            judge(gen_sbom.resolver())

    def test_a_library_that_nobody_listed_stops_the_check(self):
        for place in ("licences", "licences-windows"):
            with self.subTest(place):
                (self.folder / place / "expat").mkdir()
                with self.assertRaises(Problem):
                    list(gen_sbom.resolver())
                (self.folder / place / "expat").rmdir()

    def test_a_text_that_nobody_has_read_stops_the_check(self):
        (self.folder / "licences/zlib/NOTICE").write_text("Ask us before you use this.")
        with self.assertRaises(Problem):
            list(gen_sbom.resolver())


class Shipped(unittest.TestCase):
    TEXT = b'A:"!!J !GH !GM !U3H !x !S !!O"'
    MARKS = {"caniuse-lite": {b"!!J !GH !GM !U3H !x !S !!O"}}

    def setUp(self):
        self.folder = Path(tempfile.mkdtemp(prefix="cavevpn-shipped-"))
        (self.folder / "assets").mkdir()
        (self.folder / "assets" / "index-abc.js").write_bytes(b"let x=1")

    def problems(self, *paths):
        return shipped_check.check([str(p) for p in paths], self.MARKS, self.folder)[0]

    @staticmethod
    def tar(name, data):
        out = io.BytesIO()
        with tarfile.open(fileobj=out, mode="w:gz") as archive:
            member = tarfile.TarInfo(name)
            member.size = len(data)
            archive.addfile(member, io.BytesIO(data))
        return out.getvalue()

    def test_the_exception_is_for_one_package_that_does_not_ship(self):
        judge([Component("npm", "caniuse-lite", "1", "CC-BY-4.0")])
        for other in (
            Component("npm", "caniuse-lite", "1", "CC-BY-4.0", shipped=True),
            Component("npm", "other", "1", "CC-BY-4.0"),
            Component("cargo", "caniuse-lite", "1", "CC-BY-4.0"),
        ):
            with self.assertRaises(Problem):
                judge([other])

    def test_it_is_found_in_pages_archives_and_debian_packages(self):
        self.assertEqual([], self.problems(self.folder))
        page = b"var a={" + self.TEXT + b"}"
        inner = self.tar("./usr/share/page.js", page)
        deb = b"!<arch>\n" + f"{'data.tar.gz':<16}{0:<12}0     0     100644  {len(inner):<10}`\n".encode() + inner
        for name, data in {"page.js": page, "a.tar.gz": self.tar("x/page.js", page), "a.deb": deb}.items():
            (self.folder / name).write_bytes(data)
            self.assertEqual(1, len(self.problems(self.folder / name)), name)

    def test_a_program_with_other_pages_is_refused(self):
        program = self.folder / "cave-vpn"
        program.write_bytes(b"..../assets/index-abc.js....")
        self.assertEqual([], self.problems(program))
        for other in (b"/assets/index-abc.js/assets/more-def.js", b"/assets/other-abc.js", b"nothing"):
            program.write_bytes(other)
            self.assertEqual(1, len(self.problems(program)), other)

    def test_a_missing_package_is_not_a_clean_one(self):
        self.assertEqual(1, len(self.problems(self.folder / "gone.deb")))


def load_tests(_loader, tests, _pattern):
    tests.addTests(doctest.DocTestSuite(gen_sbom))
    return tests


if __name__ == "__main__":
    unittest.main()
