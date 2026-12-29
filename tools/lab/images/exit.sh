#!/bin/bash
# A finished exit somewhere else. It is a fixture, not the product: the client
# under test must work with any WireGuard server.
set -eu
N=$1
V4=203.0.113.$N V6=2001:db8:e$N::1 T4=10.82.20$N T6=fd82:0:20$N:
ip addr add $V4/32 dev eth0
ip -6 addr add $V6/128 dev eth0 nodad
ip route replace default via 10.82.20.254
ip -6 route replace default via fd82:0:20::254
ip route replace 198.51.100.0/24 via 10.82.20.10
ip -6 route replace 2001:db8:100::/64 via fd82:0:20::10
sysctl -qw net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1
ip link add wg0 type wireguard
# Through pipes, because AppArmor of newer Ubuntu hosts keeps "wg" from files, in
# containers too.
wg genkey | wg set wg0 listen-port 51820 private-key /dev/stdin
wg show wg0 public-key | cat > /tmp/pub
ip addr add $T4.1/24 dev wg0
ip -6 addr add ${T6}:1/64 dev wg0 nodad
ip link set wg0 mtu 1420 up
nft -f - <<NFT
table inet exitnat {
  chain post {
    type nat hook postrouting priority srcnat;
    oifname "eth0" ip saddr $T4.0/24 snat ip to $V4
    oifname "eth0" ip6 saddr ${T6}:/64 snat ip6 to $V6
  }
}
NFT
cat > /tmp/unbound.conf <<CONF
server:
  interface: $T4.1
  interface: ${T6}:1
  access-control: 0.0.0.0/0 allow
  access-control: ::/0 allow
  username: ""
  chroot: ""
  pidfile: ""
  do-daemonize: no
  use-syslog: no
  logfile: ""
  module-config: "iterator"
  local-zone: "ok.test." redirect
  local-data: "ok.test. A 198.51.100.10"
  local-data: "ok.test. AAAA 2001:db8:100::10"
  local-zone: "exit$N.test." static
  local-data: "exit$N.test. A 203.0.113.$N"
CONF
# What arrives through the tunnel, sorted into the agent's own packets and those
# of applications.
(until [ -x /opt/cvlab/cvlab ]; do sleep 0.2; done; exec /opt/cvlab/cvlab arrivals -link wg0) &
touch /tmp/ready
exec unbound -c /tmp/unbound.conf
