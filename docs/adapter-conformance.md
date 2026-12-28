# Native OS Adapter Conformance Matrix (P07-05, P07-06)

Every platform adapter implements the unified BE-06 contract (`Prepare -> Guard -> Activate -> Verify -> Restore`), strictly rejects public-CIDR LAN exemptions (TunnelCrack `E09-08`), refuses hardcoded `Verify() -> true`, and excludes simulation modules from release builds (`cargo build --release --workspace`).

Per `PLAN.md` (`P07-06`, `E00-03`, `E13-06`), platform verification closes **per operating system** and never globally from a single host build.

| Target Platform | Adapter Implementation | Contract & Unit Suite | Cross-Compile / Build | Live Real Networking Verification | Status | Blocking Dependency |
|---|---|---|---|---|---|---|
| `linux-arm64` (Isolated Lab) | `internal/adapter/linux.go`, `cmd/cavevpn-linux-agent` | PASS (`go test ./internal/adapter`) | PASS (`GOOS=linux GOARCH=arm64`) | **PASS** (Live OrbStack Linux 7.2.9 kernel WG + nftables + Unbound + DoT + TunnelVision + dual-peer isolation) | **`verified`** | None |
| `linux-x64` (Gateway / Desktop) | `internal/adapter/linux.go`, `deploy/linux/` | PASS (`go test ./internal/adapter`) | PASS (`GOOS=linux GOARCH=amd64`) | Pending physical Linux x64 desktop host | **`implemented_unverified`** | `D-04` (external Linux x64 runner) |
| `macos-arm64` (Daemon + PF) | `internal/adapter/macos.go` (`utun` + `wireguard-go` + PF anchor) | PASS (`go test ./internal/adapter`) | PASS (native `darwin/arm64`) | Not executed on owner's host Mac (host network invariant + `D-02` Apple Developer ID / NE pending) | **`implemented_unverified`** | `D-02` (Apple Developer ID & dedicated test Mac/VM) |
| `windows-x64` (Service + WFP) | `internal/adapter/windows.go`, `native/windows/wfp_guard.go`, `install-windows.ps1` | PASS (`go test ./internal/adapter`) | PASS (`GOOS=windows GOARCH=amd64`) | Pending clean Windows 11 x64 runner (UAC, WFP persistent/boot-time, fast user switch) | **`implemented_unverified`** | `D-04` (external Windows 11 x64 runner) |

## Negative Leak & Exception Summary
- **Tunnel Drop (`T05` / `E09-01`)**: Linux lab verified `0` leaked IPv4/IPv6 packets on ISP watch counters after `wg0 down` and strict `GATEWAY_EXIT` drop.
- **TunnelVision (`T20` / `E09-07`)**: Linux lab verified `0` leaked packets when hostile `/25` DHCP route injected.
- **TunnelCrack (`E09-08`)**: Rejected in unit tests across Linux, macOS, and Windows adapters (`TestAllThreeAdaptersCommonContract`).
- **Release Simulation Exclusion (`P07-06`)**: `crates/core/src/sim.rs` is gated behind `#[cfg(any(test, feature = "demo-sim"))]` and is absent from release builds.
