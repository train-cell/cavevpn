// Package filters keeps the filter lists: the ones that ship with the product,
// the ones a person downloads, and which of them are active.
//
// A download replaces the previous list only after it was complete, parsed and
// plausible. Until then, and after every failure, the previous list stays.
package filters

import (
	"github.com/train-cell/cavevpn/internal/dns"
)

// Source is a list on the Internet a person can choose. Nothing is downloaded
// without that choice.
type Source struct {
	ID       string
	Category string
	Name     string
	License  string // SPDX
	Homepage string
	Evidence Evidence
	URL      string
	// SumURL is a file with the SHA-256 of the list, where the project offers one.
	SumURL string
	Format dns.Format
	// Approx is about how many entries the list had when it was added here.
	Approx   int
	MaxBytes int64
}

// Evidence says where the licence of a list and of its parts was read. A list
// without it stays out: a permissive licence on the whole says little when the
// parts do not allow it.
type Evidence struct {
	Parts string // what the list is made of and under which terms
	Read  []string
	On    string // date of reading
}

var (
	hageziEvidence = Evidence{
		Parts: "The project's own data and outside lists, each named with its licence: GPL-3.0, MIT, CC0, Unlicense, MPL-2.0, Apache-2.0, BSD-3-Clause, AGPL-3.0, CC-BY and CC-BY-SA, and a few with their own terms of free use. The project checked what each list says about itself, not the lists inside those lists.",
		Read:  []string{"https://github.com/hagezi/dns-blocklists/blob/main/LICENSE", "https://github.com/hagezi/dns-blocklists/blob/main/sources.md"},
		On:    "2026-12-29",
	}
	phishingEvidence = Evidence{
		Parts: "Reports by contributors, who may only submit what they found themselves or may share under MIT.",
		Read:  []string{"https://github.com/Phishing-Database/Phishing.Database/blob/master/LICENSE", "https://github.com/Phishing-Database/phishing#additions"},
		On:    "2026-12-29",
	}
)

const (
	hagezi = "https://raw.githubusercontent.com/hagezi/dns-blocklists/main/wildcard/"
	mib    = 1 << 20
)

var sources = []Source{
	{ID: "hagezi-light", Category: dns.Ads, Name: "HaGeZi Multi Light", License: "GPL-3.0-only", Homepage: "https://github.com/hagezi/dns-blocklists", Evidence: hageziEvidence, URL: hagezi + "light-onlydomains.txt", Approx: 101_000, MaxBytes: 16 * mib},
	{ID: "hagezi-normal", Category: dns.Trackers, Name: "HaGeZi Multi Normal", License: "GPL-3.0-only", Homepage: "https://github.com/hagezi/dns-blocklists", Evidence: hageziEvidence, URL: hagezi + "multi-onlydomains.txt", Approx: 196_000, MaxBytes: 24 * mib},
	{ID: "phishing-database", Category: dns.Phishing, Name: "Phishing.Database", License: "MIT", Homepage: "https://github.com/Phishing-Database/Phishing.Database", Evidence: phishingEvidence, URL: "https://phish.co.za/latest/phishing-domains-ACTIVE.txt",
		SumURL: "https://raw.githubusercontent.com/Phishing-Database/checksums/refs/heads/master/phishing-domains-ACTIVE.txt.sha256", Approx: 400_000, MaxBytes: 48 * mib},
	{ID: "hagezi-fake", Category: dns.Phishing, Name: "HaGeZi Fake", License: "GPL-3.0-only", Homepage: "https://github.com/hagezi/dns-blocklists", Evidence: hageziEvidence, URL: hagezi + "fake-onlydomains.txt", Approx: 9_700, MaxBytes: 4 * mib},
	{ID: "hagezi-tif-medium", Category: dns.Malware, Name: "HaGeZi Threat Intelligence Medium", License: "GPL-3.0-only", Homepage: "https://github.com/hagezi/dns-blocklists", Evidence: hageziEvidence, URL: hagezi + "tif.medium-onlydomains.txt", Approx: 258_000, MaxBytes: 24 * mib},
	{ID: "hagezi-tif", Category: dns.Malware, Name: "HaGeZi Threat Intelligence", License: "GPL-3.0-only", Homepage: "https://github.com/hagezi/dns-blocklists", Evidence: hageziEvidence, URL: hagezi + "tif-onlydomains.txt", Approx: 868_000, MaxBytes: 64 * mib},
}

// below reports whether every entry also covers the names under it. A hosts
// file names single computers, and the phishing list names single pages on
// shared hosting. The others are written to cover everything below.
func (s Source) below() bool { return s.Format == dns.Domains && s.ID != "phishing-database" }
