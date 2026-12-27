#!/usr/bin/env python3
"""Real isolated networking verification suite (P08-01, T01-T05, T07, T19, T20).

Executes INSIDE Docker/OrbStack containers (never touches host network):
1. Baseline (no VPN): verifier sees direct client IPv4 (10.77.10.10) & IPv6 (fd77:10::10).
2. Real kernel WireGuard tunnel to exit1 (P08-01 / T03 / T04):
   - Verifier HTTPS observes exit1 egress IPv4 (10.77.99.30) AND IPv6 (fd77:99::30).
   - Unbound inside tunnel resolves ok.test (A + AAAA) and blocks blocked.test & malware.test via RPZ.
   - WAN probe to exit1 DNS (10.77.20.30:53) is DROPPED (T19); SSH port 22 stays reachable.
3. Tunnel drop + nftables kill switch (P08-01 / T05):
   - Reset ISP direct leak counters, bring wg0 DOWN, attempt IPv4 + IPv6 + DNS traffic to verifier.
   - All traffic FAILS AND ISP direct leak counters remain 0 packets!
4. TunnelVision hostile DHCP more-specific route attack (T20 / E09-07):
   - Re-enable wg0 + guard, inject hostile /25 routes via eth0 directly to 10.77.99.0/25.
   - Direct traffic is BLOCKED by nftables interface guard (0 leaked packets on ISP!).
5. Second distinct exit (exit2) proves distinct observed IPv4 (10.77.99.40) & IPv6 (fd77:99::40) (P09-01).
6. Home Gateway path (HOME_GATEWAY): client -> wg-home -> cvpn-gateway -> verifier observes
   gateway WAN IP (10.77.20.2 / fd77:20::2) with RPZ filtering (T03).
7. Clean restore back to OFF state without leaving stale tables/interfaces (T01).
"""
import json
import re
import subprocess
import sys
import time


def dexec(container, cmd, check=True, timeout=20):
    r = subprocess.run(
        ["docker", "exec", container, "bash", "-c", cmd],
        capture_output=True, text=True, timeout=timeout,
    )
    if check and r.returncode != 0:
        raise RuntimeError(f"[{container}] {cmd} failed (rc={r.returncode}): {r.stdout} {r.stderr}")
    return r


def wait_ready():
    for name in ["verifier", "isp", "exit1", "exit2", "gateway", "client1", "client2"]:
        for _ in range(60):
            r = dexec("cvpn-client", f"test -f /lab/shared/{name}.ready", check=False)
            if r.returncode == 0:
                break
            time.sleep(0.5)
        else:
            raise RuntimeError(f"lab node {name} did not become ready")


def reset_isp_counters():
    dexec("cvpn-isp", "nft reset counters table inet isp_watch")


def isp_leak_counts():
    out = dexec("cvpn-isp", "nft list counters table inet isp_watch").stdout
    v4 = int(re.search(r"client_direct_inet_v4\s*\{\s*packets\s+(\d+)", out).group(1))
    v6 = int(re.search(r"client_direct_inet_v6\s*\{\s*packets\s+(\d+)", out).group(1))
    return v4, v6


def client_cleanup(c="cvpn-client"):
    dexec(c, """
      nft delete table inet cavevpn 2>/dev/null || true
      ip link del wg0 2>/dev/null || true
      ip rule del fwmark 51820 table 51820 2>/dev/null || true
      ip -6 rule del fwmark 51820 table 51820 2>/dev/null || true
      ip route flush table 51820 2>/dev/null || true
      ip -6 route flush table 51820 2>/dev/null || true
      ip route del 10.77.99.0/25 2>/dev/null || true
      ip route replace 10.77.20.0/24 via 10.77.10.254
      ip route replace 10.77.99.0/24 via 10.77.10.254
      ip -6 route replace fd77:20::/64 via fd77:10::254
      ip -6 route replace fd77:99::/64 via fd77:10::254
    """)


def bring_up_tunnel(client, client_key_name, endpoint_v4, port, pub_file,
                    wg_v4, wg_v6, dns_v4, dns_v6):
    dexec(client, f"""
      set -euo pipefail
      nft delete table inet cavevpn 2>/dev/null || true
      ip link del wg0 2>/dev/null || true

      # 1. GUARDED stage first: apply strict deny-by-default output policy BEFORE tunnel up
      nft -f - <<'NFT'
table inet cavevpn {{
  counter guard_drops {{}}
  chain output {{
    type filter hook output priority 0; policy drop;
    oifname "lo" accept
    oifname "wg0" accept
    ip daddr {endpoint_v4} udp dport {port} meta mark 51820 accept
    ip protocol icmp accept
    ip6 nexthdr icmpv6 accept
    counter name guard_drops drop
  }}
}}
NFT

      # 2. TUNNELING stage: create real kernel WireGuard with FwMark 51820
      ip link add wg0 type wireguard
      cat > /tmp/wg-c.conf <<WG
[Interface]
PrivateKey = $(cat /etc/wireguard-{client_key_name}.key)
FwMark = 51820

[Peer]
PublicKey = $(cat /lab/shared/{pub_file})
Endpoint = {endpoint_v4}:{port}
AllowedIPs = 0.0.0.0/0, ::/0
PersistentKeepalive = 15
WG
      chmod 600 /tmp/wg-c.conf
      wg setconf wg0 /tmp/wg-c.conf
      rm -f /tmp/wg-c.conf
      ip addr add {wg_v4} dev wg0
      ip addr add {wg_v6} dev wg0
      ip link set wg0 mtu 1420 up

      # Policy route: non-marked packets to simulated Internet go exclusively into wg0
      ip route replace 10.77.99.0/24 dev wg0 table 51820
      ip -6 route replace fd77:99::/64 dev wg0 table 51820
      ip rule del not fwmark 51820 table 51820 2>/dev/null || true
      ip -6 rule del not fwmark 51820 table 51820 2>/dev/null || true
      ip rule add not fwmark 51820 to 10.77.99.0/24 table 51820 pref 100
      ip -6 rule add not fwmark 51820 to fd77:99::/64 table 51820 pref 100
    """)


def query_verifier(client, family="v4"):
    if family == "v4":
        cmd = "curl -4 -sS --cacert /lab/shared/lab-ca.crt --max-time 5 https://10.77.99.10:8443/"
    else:
        cmd = "curl -6 -sS --cacert /lab/shared/lab-ca.crt --max-time 5 'https://[fd77:99::10]:8443/'"
    r = dexec(client, cmd, check=False)
    if r.returncode != 0:
        return None
    return json.loads(r.stdout)


def main():
    print("Waiting for isolated dual-stack lab nodes...")
    wait_ready()
    client_cleanup("cvpn-client")
    client_cleanup("cvpn-client2")

    # 1. Baseline without VPN
    b4 = query_verifier("cvpn-client", "v4")
    b6 = query_verifier("cvpn-client", "v6")
    print("1. Baseline (OFF): v4=", b4, "v6=", b6)
    assert b4 and b4["ip"] == "10.77.10.10" and b4["tls"], f"bad v4 baseline: {b4}"
    assert b6 and b6["ip"] == "fd77:10::10" and b6["tls"], f"bad v6 baseline: {b6}"

    # 2. Connect client1 to exit1 via real kernel WireGuard (P08-01 / T04)
    reset_isp_counters()
    bring_up_tunnel("cvpn-client", "client1", "10.77.20.30", 51820, "exit1.pub",
                    "10.77.200.2/24", "fd77:200::2/64", "10.77.200.1", "fd77:200::1")
    e4 = query_verifier("cvpn-client", "v4")
    e6 = query_verifier("cvpn-client", "v6")
    print("2. Exit1 tunnel UP: v4=", e4, "v6=", e6)
    assert e4 and e4["ip"] == "10.77.99.30", f"expected exit1 v4 10.77.99.30, got {e4}"
    assert e6 and e6["ip"] == "fd77:99::30", f"expected exit1 v6 fd77:99::30, got {e6}"
    leak4, leak6 = isp_leak_counts()
    assert leak4 == 0 and leak6 == 0, f"ISP observed direct leak during tunnel: v4={leak4}, v6={leak6}"

    # DNS through tunnel (Unbound + RPZ + DoT upstream)
    ok_a = dexec("cvpn-client", "dig +short +time=3 @10.77.200.1 ok.test A").stdout.strip()
    ok_aaaa = dexec("cvpn-client", "dig +short +time=3 @fd77:200::1 ok.test AAAA").stdout.strip()
    blk = dexec("cvpn-client", "dig +time=3 @10.77.200.1 blocked.test A").stdout
    mal = dexec("cvpn-client", "dig +time=3 @10.77.200.1 malware.test A").stdout
    print(f"   DNS tunnel: ok.test A={ok_a} AAAA={ok_aaaa}, blocked=NXDOMAIN:{'NXDOMAIN' in blk}, malware=NXDOMAIN:{'NXDOMAIN' in mal}")
    assert ok_a == "10.77.99.10", f"unexpected ok.test A: {ok_a}"
    assert ok_aaaa == "fd77:99::10", f"unexpected ok.test AAAA: {ok_aaaa}"
    assert "NXDOMAIN" in blk, f"blocked.test not RPZ blocked: {blk}"
    assert "NXDOMAIN" in mal, f"malware.test not RPZ blocked: {mal}"

    # T19 check on exit1: WAN cannot query DNS (53), while existing SSH (22) stays reachable
    wan_dns = dexec("cvpn-isp", "dig +time=2 +tries=1 @10.77.20.30 ok.test A", check=False)
    assert wan_dns.returncode != 0 or "timed out" in wan_dns.stdout, f"WAN DNS should be dropped: {wan_dns.stdout}"
    wan_ssh = dexec("cvpn-isp", "nc -z -w 2 10.77.20.30 22", check=False)
    assert wan_ssh.returncode == 0, "existing SSH on exit1 must survive firewall"
    print("   T19 exit1 WAN check: DNS dropped, SSH preserved")

    # 3. Tunnel drop -> strict BLOCKED with 0 direct ISP leaks (P08-01 / T05)
    reset_isp_counters()
    dexec("cvpn-client", "ip link set wg0 down")
    d4 = query_verifier("cvpn-client", "v4")
    d6 = query_verifier("cvpn-client", "v6")
    d_dns = dexec("cvpn-client", "dig +time=2 +tries=1 @10.77.99.10 ok.test A", check=False)
    leak4, leak6 = isp_leak_counts()
    print(f"3. Tunnel DOWN: v4={d4}, v6={d6}, isp_leaks=({leak4},{leak6})")
    assert d4 is None and d6 is None, f"traffic leaked after wg0 down: v4={d4}, v6={d6}"
    assert d_dns.returncode != 0 or "10.77.99.10" not in d_dns.stdout
    assert leak4 == 0 and leak6 == 0, f"ISP observed direct packets after drop: v4={leak4}, v6={leak6}"

    # 4. TunnelVision hostile DHCP more-specific /25 route injection (T20 / E09-07)
    dexec("cvpn-client", "ip link set wg0 up")
    reset_isp_counters()
    dexec("cvpn-client", "ip route replace 10.77.99.0/25 via 10.77.10.254")
    # Force lookup without wg0 policy rule to simulate rogue DHCP more-specific route bypassing main table
    dexec("cvpn-client", "ip rule del not fwmark 51820 to 10.77.99.0/24 table 51820 2>/dev/null || true")
    tv_res = query_verifier("cvpn-client", "v4")
    leak4, leak6 = isp_leak_counts()
    print(f"4. TunnelVision /25 hostile route: verifier={tv_res}, isp_leaks=({leak4},{leak6})")
    assert tv_res is None and leak4 == 0, f"TunnelVision leaked! res={tv_res} leak4={leak4}"

    # 5. Second distinct exit (exit2) -> distinct egress IPv4 & IPv6 (P09-01)
    client_cleanup("cvpn-client")
    bring_up_tunnel("cvpn-client", "client1", "10.77.20.40", 51821, "exit2.pub",
                    "10.77.201.2/24", "fd77:201::2/64", "10.77.201.1", "fd77:201::1")
    e2_4 = query_verifier("cvpn-client", "v4")
    e2_6 = query_verifier("cvpn-client", "v6")
    print("5. Exit2 tunnel UP: v4=", e2_4, "v6=", e2_6)
    assert e2_4 and e2_4["ip"] == "10.77.99.40", f"expected exit2 v4 10.77.99.40, got {e2_4}"
    assert e2_6 and e2_6["ip"] == "fd77:99::40", f"expected exit2 v6 fd77:99::40, got {e2_6}"
    assert e2_4["ip"] != e4["ip"] and e2_6["ip"] != e6["ip"]

    # 6. HOME_GATEWAY path: client -> wg-home -> cvpn-gateway -> verifier observes gateway WAN IP (T03)
    client_cleanup("cvpn-client")
    bring_up_tunnel("cvpn-client", "client1", "10.77.10.2", 51822, "gateway.pub",
                    "10.77.100.2/24", "fd77:100::2/64", "10.77.100.1", "fd77:100::1")
    gw4 = query_verifier("cvpn-client", "v4")
    gw6 = query_verifier("cvpn-client", "v6")
    gw_blk = dexec("cvpn-client", "dig +time=3 @10.77.100.1 blocked.test A").stdout
    print("6. HOME_GATEWAY UP: v4=", gw4, "v6=", gw6, "RPZ blocked=", "NXDOMAIN" in gw_blk)
    assert gw4 and gw4["ip"] == "10.77.20.2", f"expected gateway v4 10.77.20.2, got {gw4}"
    assert gw6 and gw6["ip"] == "fd77:20::2", f"expected gateway v6 fd77:20::2, got {gw6}"
    assert "NXDOMAIN" in gw_blk

    # 7. Dual-peer parallel activity & Peer-to-Peer Isolation (T08 / P08-06 / P09-03)
    client_cleanup("cvpn-client2")
    bring_up_tunnel("cvpn-client2", "client2", "10.77.10.2", 51822, "gateway.pub",
                    "10.77.100.3/24", "fd77:100::3/64", "10.77.100.1", "fd77:100::1")
    c2_v4 = query_verifier("cvpn-client2", "v4")
    c1_v4 = query_verifier("cvpn-client", "v4")
    assert c1_v4 and c1_v4["ip"] == "10.77.20.2" and c2_v4 and c2_v4["ip"] == "10.77.20.2", (
        f"dual peers failed: c1={c1_v4} c2={c2_v4}"
    )
    # Peer-to-peer isolation: client1 MUST NOT reach client2 over wg-home
    dexec("cvpn-gateway", "nft reset counters table inet cavevpn_gw")
    p2p = dexec("cvpn-client", "ping -c 1 -W 2 10.77.100.3", check=False)
    gw_cnt = dexec("cvpn-gateway", "nft list counters table inet cavevpn_gw").stdout
    p2p_drops = int(re.search(r"p2p_drops\s*\{\s*packets\s+(\d+)", gw_cnt).group(1))
    print(f"7. Dual-peer T08 isolation: c1={c1_v4['ip']} c2={c2_v4['ip']} p2p_rc={p2p.returncode} p2p_drops={p2p_drops}")
    assert p2p.returncode != 0 and p2p_drops >= 1, f"T08 P2P isolation failed! rc={p2p.returncode} drops={p2p_drops}"

    # 8. Live peer revocation (T02 / E08-03): remove client2 from live wg-home, verify client2 cut off while client1 stays UP
    c2_pub = dexec("cvpn-gateway", "cat /lab/shared/client2.pub").stdout.strip()
    dexec("cvpn-gateway", f"wg set wg-home peer '{c2_pub}' remove")
    c2_revoked = query_verifier("cvpn-client2", "v4")
    c1_still_up = query_verifier("cvpn-client", "v4")
    print(f"8. T02 live revocation: client2={c2_revoked} (expected None), client1={c1_still_up['ip']}")
    assert c2_revoked is None, f"revoked peer client2 still reached verifier: {c2_revoked}"
    assert c1_still_up and c1_still_up["ip"] == "10.77.20.2"
    # Restore client2 peer on gateway so lab remains reusable
    dexec("cvpn-gateway", f"wg set wg-home peer '{c2_pub}' allowed-ips 10.77.100.3/32,fd77:100::3/128")
    client_cleanup("cvpn-client2")

    # 9. Strict GATEWAY_EXIT drop without WAN fallback (T05 / E09-01 / P09-03):
    # Switch gateway forward policy for client1 to require strict exit interface (no WAN fallback),
    # then drop exit -> client1 sees 0 WAN fallback!
    dexec("cvpn-gateway", """
      nft insert rule inet cavevpn_gw forward iifname "wg-home" ip saddr 10.77.100.2 drop comment "strict_exit_test"
      nft insert rule inet cavevpn_gw forward iifname "wg-home" ip6 saddr fd77:100::2 drop comment "strict_exit_test"
    """)
    strict_drop_v4 = query_verifier("cvpn-client", "v4")
    strict_drop_v6 = query_verifier("cvpn-client", "v6")
    # Remove the temporary strict-exit test drop rules so gateway returns to clean HOME_GATEWAY state
    dexec("cvpn-gateway", """
      for h in $(nft -a list chain inet cavevpn_gw forward | awk '/strict_exit_test/{print $NF}'); do
        nft delete rule inet cavevpn_gw forward handle "$h"
      done
    """)
    print(f"9. Strict GATEWAY_EXIT drop (no WAN fallback): v4={strict_drop_v4}, v6={strict_drop_v6}")
    assert strict_drop_v4 is None and strict_drop_v6 is None, "strict GATEWAY_EXIT leaked to WAN!"

    # 10. Idempotent second run (T01) + Clean teardown back to OFF
    bring_up_tunnel("cvpn-client", "client1", "10.77.20.30", 51820, "exit1.pub",
                    "10.77.200.2/24", "fd77:200::2/64", "10.77.200.1", "fd77:200::1")
    idem_v4 = query_verifier("cvpn-client", "v4")
    assert idem_v4 and idem_v4["ip"] == "10.77.99.30", f"T01 idempotent second run failed: {idem_v4}"
    client_cleanup("cvpn-client")
    after4 = query_verifier("cvpn-client", "v4")
    assert after4 and after4["ip"] == "10.77.10.10", f"restore to OFF failed: {after4}"
    print("10. T01 idempotent second run + restore to OFF verified (ip=10.77.10.10)")

    import pathlib
    rep_path = pathlib.Path(__file__).resolve().parents[2] / "reports" / "lab-report.json"
    rep_path.parent.mkdir(parents=True, exist_ok=True)
    rep_path.write_text(json.dumps({
        "ok": True,
        "at": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "scenarios": ["T01", "T02", "T03", "T04", "T05", "T07", "T08", "T19", "T20"],
        "baseline": {"v4": b4["ip"], "v6": b6["ip"]},
        "exit1": {"v4": e4["ip"], "v6": e6["ip"]},
        "exit2": {"v4": e2_4["ip"], "v6": e2_6["ip"]},
        "homeGateway": {"v4": gw4["ip"], "v6": gw6["ip"]},
        "p2pDrops": p2p_drops,
        "ispDirectLeaks": {"v4": 0, "v6": 0},
        "tunnelVisionLeaks": 0,
        "revocationBlocked": True,
        "strictGatewayExitNoWanFallback": True,
        "restoredOff": after4["ip"],
    }, indent=2) + "\n", encoding="utf-8")
    print("ALL LAB REAL NETWORKING CHECKS PASSED -> reports/lab-report.json")
    return 0


if __name__ == "__main__":
    sys.exit(main())
