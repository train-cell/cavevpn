# Τοπολογία απομονωμένου εργαστηρίου (P00-06)

Όλες οι πραγματικές δοκιμές δικτύου εκτελούνται αποκλειστικά σε απομονωμένα Linux containers (Docker / OrbStack kernel 7.2.9 με εγγενές `wireguard`, `nftables` και `IPv6`). Το δίκτυο, DNS, firewall και VPN του host δεν τροποποιούνται ποτέ.

## 1. Διάγραμμα τοπολογίας (Dual-Stack IPv4 + IPv6)

```mermaid
flowchart TB
    subgraph ClientLAN["Δίκτυο Πελατών (lab_lan: 10.77.10.0/24 · fd77:10::/64)"]
        C1["cvpn-client\n10.77.10.10 / fd77:10::10\n(WireGuard + nftables + Unbound)"]
        C2["cvpn-client2\n10.77.10.11 / fd77:10::11\n(δεύτερος πελάτης για T02/T03/T16)"]
        DHCP["cvpn-dhcp-rogue\n10.77.10.250\n(συνθετικό DHCP/TunnelVision T20)"]
    end

    subgraph HomeGWNet["Οικιακή Πύλη (bridge lan <-> wan)"]
        GW["cvpn-gateway\nLAN: 10.77.10.2 / fd77:10::2\nWAN: 10.77.20.2 / fd77:20::2\nWG-in: 10.77.100.1 / fd77:100::1\n(gatewayd + net-helper + Unbound RPZ + strict netns)"]
    end

    subgraph FakeWAN["Προσομοιωμένο ISP / WAN (lab_wan: 10.77.20.0/24 · fd77:20::/64)"]
        ISP["cvpn-isp (router + παρατήρηση διαρροών)\n10.77.20.1 / fd77:20::1\n10.77.99.1 / fd77:99::1"]
        EXIT1["cvpn-exit (ρόλος exit #1)\nWAN: 10.77.20.30 / fd77:20::30\nWG: 10.77.200.1 / fd77:200::1\nNAT v4+v6 + Unbound"]
        EXIT2["cvpn-exit2 (ρόλος exit #2)\nWAN: 10.77.20.40 / fd77:20::40\nWG: 10.77.201.1 / fd77:201::1\nNAT v4+v6 + Unbound"]
    end

    subgraph SimInternet["Προσομοιωμένο Internet (lab_inet: 10.77.99.0/24 · fd77:99::/64)"]
        VER["cvpn-verifier\n10.77.99.10 / fd77:99::10\nHTTPS + HTTP παρατηρητής IPv4 & IPv6\n+ DoT/DNSSEC upstream (θύρα 853/53)"]
    end

    C1 --- GW
    C2 --- GW
    DHCP --- C1
    C1 -.->|"μέσω LAN gw (απευθείας WAN για DIRECT)"| ISP
    GW --- ISP
    ISP --- EXIT1
    ISP --- EXIT2
    ISP --- VER
    EXIT1 --- VER
    EXIT2 --- VER
```

## 2. Υποδίκτυα εργαστηρίου (μη συγκρουόμενα με κοινά οικιακά LAN)

| Δίκτυο | IPv4 CIDR | IPv6 CIDR | Ρόλος |
|---|---|---|---|
| `lab_lan` | `10.77.10.0/24` | `fd77:10::/64` | Οικιακό LAN πελατών, οικιακής πύλης και rogue DHCP fixture |
| `lab_wan` | `10.77.20.0/24` | `fd77:20::/64` | Προσομοιωμένο δίκτυο ISP μεταξύ πύλης, exit #1, exit #2 |
| `lab_inet` | `10.77.99.0/24` | `fd77:99::/64` | Προσομοιωμένο Internet (HTTPS IP verifier + DNSSEC/DoT test zone) |
| WG Home tunnel | `10.77.100.0/24` | `fd77:100::/64` | Εσωτερική σήραγγα Πελάτης → Οικιακή Πύλη |
| WG Exit #1 tunnel | `10.77.200.0/24` | `fd77:200::/64` | Εξωτερική σήραγγα προς `cvpn-exit` |
| WG Exit #2 tunnel | `10.77.201.0/24` | `fd77:201::/64` | Δεύτερη εξωτερική σήραγγα προς `cvpn-exit2` (διακριτή IP εξόδου) |

### Παρατηρήσιμες πηγές στον `cvpn-verifier` (`10.77.99.10` / `fd77:99::10`)

- **Χωρίς VPN (άμεσο WAN)**: ο `cvpn-verifier` βλέπει την IP του `cvpn-isp` / πελάτη (`10.77.10.10` ή NAT `10.77.20.1`).
- **Προφίλ `HOME_GATEWAY` (Σπίτι)**: ο `cvpn-verifier` βλέπει την WAN IP της οικιακής πύλης (`10.77.20.2` / `fd77:20::2`), με φιλτράρισμα RPZ.
- **Προφίλ `DIRECT` ή `GATEWAY_EXIT` προς Exit #1**: ο `cvpn-verifier` βλέπει `10.77.99.30` / `fd77:99::30` (την εξωτερική IP του `cvpn-exit`).
- **Προφίλ προς Exit #2**: ο `cvpn-verifier` βλέπει `10.77.99.40` / `fd77:99::40` (διαφορετική εξωτερική IP).
- **Πτώση σήραγγας**: το `nftables` guard του πελάτη (ή το αυστηρό netns της πύλης) απορρίπτει κάθε μη-endpoint πακέτο — ο `cvpn-verifier` και το `cvpn-isp` καταγράφουν **0 προστατευμένα πακέτα** εκτός σήραγγας.

## 3. Αυτόματος έλεγχος απομόνωσης host, Rollback και Teardown

- Πριν από κάθε `lab-up`, εκτελείται υποχρεωτικά το `tests/lab/host_guard.py`:
  1. Ελέγχει όλες τις IPv4 και IPv6 διευθύνσεις όλων των interfaces του host.
  2. Ελέγχει τους πίνακες δρομολόγησης IPv4 και IPv6 του host.
  3. Τερματίζει με κωδικό εξόδου ≠ 0 αν οποιοδήποτε υποδίκτυο του εργαστηρίου τέμνει διεύθυνση ή route του host.
- **Teardown (`lab-down`)**: αφαιρεί μόνο τα containers, δίκτυα και volumes με label `io.github.train-cell.cavevpn=true` του συγκεκριμένου Docker Compose project (`cavevpn-lab`). Ακόμη και μετά από σκόπιμη διακοπή (`SIGKILL`), το `lab-down` αφήνει μηδέν υπολείμματα και μηδέν αλλαγές στον host.
