# Third-Party Notices & License Inventory

Generated deterministically from `go.mod`, `Cargo.lock`, workspace `package.json` files, and bundled data asset manifests (`tools/gen_sbom.py`).

Cave VPN itself is licensed under Apache-2.0. The dependencies below are permissive or isolated across process/OS boundaries.

## Process / Runtime Boundaries
- **WireGuard (Linux kernel)**: GPL-2.0-only (OS kernel subsystem invoked via `netlink`/`wg` CLI; not linked into desktop binaries).
- **wireguard-go (macOS/userspace)**: MIT License (separate privileged daemon process).
- **Unbound DNS Resolver**: BSD-3-Clause (separate local resolver process).
- **Inter Font (`@fontsource/inter`)**: SIL Open Font License 1.1 (OFL-1.1), bundled locally for offline Greek & Latin rendering.
- **Natural Earth 50m/110m Vector Data**: Public Domain (`packages/atlas/pack/atlas-v1.json`).
- **Bundled DNS filter files** (`data/filters/bundled/`): starter and placeholder entries. Community lists are downloaded by the user and never embedded in the source (see `docs/adr/0006-filter-lists.md`).

## Component Inventory

| Ecosystem | Component | Version | License |
|---|---|---|---|
| `golang` | `github.com/dustin/go-humanize` | `v1.1.0` | `BSD-3-Clause` |
| `golang` | `github.com/google/uuid` | `v1.6.0` | `BSD-3-Clause` |
| `golang` | `github.com/mattn/go-isatty` | `v0.0.24` | `BSD-3-Clause` |
| `golang` | `github.com/ncruces/go-strftime` | `v1.1.0` | `BSD-3-Clause` |
| `golang` | `github.com/remyoudompheng/bigfft` | `v0.0.0-20230129092748-24d4a6f8daec` | `BSD-3-Clause` |
| `golang` | `golang.org/x/crypto` | `v0.62.0` | `BSD-3-Clause` |
| `golang` | `golang.org/x/net` | `v0.65.0` | `BSD-3-Clause` |
| `golang` | `golang.org/x/sys` | `v0.51.0` | `BSD-3-Clause` |
| `golang` | `golang.org/x/text` | `v0.45.0` | `BSD-3-Clause` |
| `golang` | `modernc.org/libc` | `v1.80.1` | `BSD-3-Clause` |
| `golang` | `modernc.org/mathutil` | `v1.7.1` | `BSD-3-Clause` |
| `golang` | `modernc.org/memory` | `v1.12.1` | `BSD-3-Clause` |
| `golang` | `modernc.org/sqlite` | `v1.64.0` | `BSD-3-Clause` |
| `cargo` | `itoa` | `1.0.19` | `MIT OR Apache-2.0` |
| `cargo` | `memchr` | `2.8.4` | `MIT OR Apache-2.0` |
| `cargo` | `proc-macro2` | `1.0.113` | `MIT OR Apache-2.0` |
| `cargo` | `quote` | `1.0.47` | `MIT OR Apache-2.0` |
| `cargo` | `serde` | `1.0.230` | `MIT OR Apache-2.0` |
| `cargo` | `serde_core` | `1.0.230` | `MIT OR Apache-2.0` |
| `cargo` | `serde_derive` | `1.0.230` | `MIT OR Apache-2.0` |
| `cargo` | `serde_json` | `1.0.157` | `MIT OR Apache-2.0` |
| `cargo` | `syn` | `3.0.12` | `MIT OR Apache-2.0` |
| `cargo` | `unicode-ident` | `1.0.27` | `MIT OR Apache-2.0` |
| `cargo` | `zmij` | `1.0.23` | `MIT OR Apache-2.0` |
| `npm` | `@fontsource/inter` | `5.2.5` | `OFL-1.1` |
| `npm` | `@types/react` | `19.0.10` | `MIT` |
| `npm` | `@types/react-dom` | `19.0.4` | `MIT` |
| `npm` | `@types/three` | `0.172.0` | `MIT` |
| `npm` | `@types/topojson-client` | `3.1.5` | `MIT` |
| `npm` | `@vitejs/plugin-react` | `4.3.4` | `MIT` |
| `npm` | `lucide-react` | `0.475.0` | `ISC` |
| `npm` | `playwright-core` | `1.50.1` | `Apache-2.0` |
| `npm` | `react` | `19.0.0` | `MIT` |
| `npm` | `react-dom` | `19.0.0` | `MIT` |
| `npm` | `three` | `0.172.0` | `MIT` |
| `npm` | `topojson-client` | `3.1.0` | `MIT` |
| `npm` | `typescript` | `5.8.3` | `Apache-2.0` |
| `npm` | `vite` | `6.1.1` | `MIT` |
| `npm` | `world-atlas` | `2.0.2` | `MIT` |
| `data-asset` | `natural-earth-offline-atlas-v1` | `50m/110m-v1` | `Public-Domain (CC0-1.0)` |
| `data-asset` | `bundled-dns-filter-lists` | `2026.12.28` | `CC0-1.0` |
| `runtime-external` | `wireguard-linux-kernel / wireguard-go` | `external-runtime` | `GPL-2.0-only (Linux kernel) / MIT (wireguard-go)` |
| `runtime-external` | `unbound-dns-resolver` | `external-runtime` | `BSD-3-Clause` |
