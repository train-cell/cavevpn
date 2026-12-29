# Filter lists that come with the app

| File | What it holds |
|---|---|
| `bundled/ads.txt`, `bundled/trackers.txt` | Well-known names of advertising and tracking services, collected by hand for this project |
| `bundled/phishing.txt`, `bundled/malware.txt` | Invented names under `.invalid`. They show that a filter works and protect from nothing. |

No entry was copied from another list. Where the head of a file or `manifest.json` names a project such as URLHaus, StevenBlack or HaGeZi, it means lists that a person could download, not the origin of these entries.

Real lists for phishing and malware are downloaded when a person asks for them. Which ones, from where and under which licence: [ADR-0006](../../docs/adr/0006-filter-lists.md).
