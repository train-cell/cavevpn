#!/bin/bash
# The provider: router, DHCP server and the place where leaks are counted.
set -eu
link() { ip -o -4 addr show | awk -v a="$1" 'index($4, a "/") == 1 {print $2; exit}'; }
LAN=$(link 10.82.10.254) LAN2=$(link 10.82.11.254) WAN=$(link 10.82.20.254)
sysctl -qw net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1
ip route replace 198.51.100.0/24 via 10.82.20.10 dev "$WAN"
ip route replace 203.0.113.1/32 via 10.82.20.31 dev "$WAN"
ip route replace 203.0.113.2/32 via 10.82.20.32 dev "$WAN"
ip -6 route replace 2001:db8:100::/64 via fd82:0:20::10 dev "$WAN"
ip -6 route replace 2001:db8:e1::1/128 via fd82:0:20::31 dev "$WAN"
ip -6 route replace 2001:db8:e2::1/128 via fd82:0:20::32 dev "$WAN"
mkdir -p /etc/lab
printf 'LAN=%s\nLAN2=%s\n' "$LAN" "$LAN2" > /etc/lab/links
/opt/images/dhcp.sh normal
until [ -x /opt/cvlab/cvlab ]; do sleep 0.2; done
exec /opt/cvlab/cvlab watch -links "$LAN,$LAN2"
