# ADR-0004 · Windows Filtering Platform (WFP) ως μοναδικός ιδιοκτήτης αποκλεισμού (P00-08 / BE-06)

Κατάσταση: αποδεκτή (runtime εκκρεμεί `D-04`). Ημερομηνία: 2026-12-28.

## Απόφαση

Στα Windows 11 x64, ο αυστηρός αποκλεισμός (strict kill switch & anti-TunnelVision/TunnelCrack) υλοποιείται **αποκλειστικά** από το υπογεγραμμένο system service `cavevpn-agent` μέσω των επίσημων Windows Filtering Platform Win32 APIs (`fwpuclnt.dll`: `FwpmEngineOpen0`, `FwpmProviderAdd0`, `FwpmSubLayerAdd0`, `FwpmFilterAdd0` με `FWPM_FILTER_FLAG_PERSISTENT` / boot-time filters `FWPM_FILTER_FLAG_BOOTTIME`), με σταθερό GUID provider & sublayer ιδιοκτησίας του project.

- **Απορριπτόμενη εναλλακτική 1**: `netsh advfirewall` / απενεργοποίηση Windows Defender Firewall — δεν προσφέρει καθαρή ιεραρχία sublayer/boot-time persistence και παραβιάζει την απαίτηση συνύπαρξης με Defender/EDR/GPO.
- **Απορριπτόμενη εναλλακτική 2**: Ενσωματωμένο dynamic WFP blocker του `tunnel.dll` — χάνεται σε crash ή τερματισμό της υπηρεσίας, άρα αποτυγχάνει στο αυστηρό προφίλ.

## Κανόνες WFP του project

1. **Επιτρέπεται**: loopback (`127.0.0.0/8`, `::1`), DHCPv4/v6 + NDP/ICMPv6 (RFC 4890), UDP αποκλειστικά προς το επιλεγμένο endpoint IP:port από το service binary (`ALE_AUTH_CONNECT_V4/V6`), κίνηση μέσα στο `wg` interface, και προαιρετικά ιδιωτικό LAN (μόνο RFC1918/ULA, κλειστό σε άγνωστο δίκτυο).
2. **Απορρίπτεται**: όλη η υπόλοιπη εξερχόμενη IPv4/IPv6 κίνηση στο φυσικό interface (συμπεριλαμβανομένων εξωτερικών DNS θυρών 53/853 και ειδικών διαδρομών DHCP / TunnelVision).
3. **Καθαρή αφαίρεση**: `RemoveOwnedResources()` αφαιρεί μόνο φίλτρα/sublayer/provider με το GUID του Cave VPN· Defender Firewall, εταιρικά EDR και GPO μένουν ανέπαφα.
4. **Ανοικτό**: Πλήρης native compile & runtime επαλήθευση σε Windows 11 x64 (UAC άρνηση, fast user switch, service crash/reboot, uninstall) εκκρεμεί λόγω `D-04`.
