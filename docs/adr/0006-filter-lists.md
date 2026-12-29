# ADR-0006 · Filter lists and DNS providers

Ελληνικά: [docs/el/adr/0006-filter-lists.md](../el/adr/0006-filter-lists.md)

Status: accepted. First version 2026-12-28, sources and licenses checked again 2026-12-29.

## What comes with the program

| Category | File | What it is |
|---|---|---|
| Ads | `ads.txt` | A small list written by hand, CC0-1.0. It works from the first start. |
| Trackers | `trackers.txt` | The same. |
| Phishing | `phishing.txt` | **Test entries** with `.invalid` names that do not exist. They protect nobody. |
| Malware | `malware.txt` | The same. |

The last two show as `placeholder` and cannot be turned on. Only a list that the person downloads gives real cover.

## Lists to download

The person picks a source and sees its license. The program passes on none of these lists.

| Source | Category | Names, about | License of the list | What it is made of |
|---|---|---:|---|---|
| HaGeZi Multi Light | Ads | 101,000 | GPL-3.0-only | See HaGeZi |
| HaGeZi Multi Normal | Trackers | 196,000 | GPL-3.0-only | See HaGeZi |
| HaGeZi Fake | Phishing | 9,700 | GPL-3.0-only | See HaGeZi |
| HaGeZi Threat Intelligence Medium | Malware | 258,000 | GPL-3.0-only | See HaGeZi |
| HaGeZi Threat Intelligence | Malware | 868,000 | GPL-3.0-only | See HaGeZi |
| Phishing.Database | Phishing | 400,000 | MIT | Reports by contributors. They may submit only what they found themselves or may share under MIT. |

**HaGeZi.** The project's own data and outside lists. Its catalog of sources names a license next to each one: GPL-3.0, MIT, CC0, Unlicense, MPL-2.0, Apache-2.0, BSD-3-Clause, AGPL-3.0, CC-BY, CC-BY-SA, and a few with their own terms of free use. The project says that it checked what each list says about itself, and not the lists inside those lists. We have not confirmed that second level either.

Read on 2026-12-29:

- <https://github.com/hagezi/dns-blocklists/blob/main/LICENSE>, <https://github.com/hagezi/dns-blocklists/blob/main/sources.md>
- <https://github.com/Phishing-Database/Phishing.Database/blob/master/LICENSE>, <https://github.com/Phishing-Database/phishing#additions>

### Sources that stay out

| Source | Reason | Where it shows |
|---|---|---|
| StevenBlack/hosts | The repository has the MIT license. But its own catalog lists parts that forbid commercial use (MVPS with CC BY-NC-SA 4.0, the list of Dan Pollock) and one part without a stated license (yoyo.org). | `readmeData.json` of the repository, 2026-12-29 |
| URLHaus | Since October 21, 2026 the files need a personal key. | Answer 410 at the old address, 2026-12-29 |

A new source comes in only with a license for the list and for its parts, the page where it was read, and the date. A test asks for these for every entry of the catalog.

## Rules for a download

- HTTPS only, and no redirect to another host. Addresses of the local network are refused after the name is resolved.
- A size limit for each source. A compressed answer is refused.
- The number of entries is compared with what the list says about itself, and the SHA-256 is checked where the project publishes one.
- A list that lost half its names, the sign-in page of a hotel, or half a file does not replace the list before it. Every failure has a code of its own.
- A rule for a whole public suffix, such as `co.uk`, is ignored.

## DNS over TLS providers

Without a chosen provider, no local filters turn on and the DNS of the computer does not change.

| ID | Provider | Name in the certificate | Official page, read on 2026-12-29 |
|---|---|---|---|
| `quad9-secured` | Quad9 | `dns.quad9.net` | <https://docs.quad9.net/services/> |
| `mullvad-dns` | Mullvad DNS | `dns.mullvad.net` | <https://mullvad.net/en/help/dns-over-https-and-dns-over-tls> |
| `cloudflare-1111` | Cloudflare 1.1.1.1 | `cloudflare-dns.com` | <https://developers.cloudflare.com/1.1.1.1/encryption/dns-over-tls/> |

Quad9 also blocks malicious names by itself. The other two, at these addresses, do not filter.

In the lab the provider is simulated, with a certificate authority of its own. There has been no automatic test with the real providers, because the lab does not reach the Internet.

The provider sees the names that the computer asks for, and the IP address they come from. It does not see the content of the pages.
