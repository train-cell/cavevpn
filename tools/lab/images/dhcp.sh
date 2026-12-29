#!/bin/bash
# dhcp.sh normal | hostile | v6only
set -eu
. /etc/lab/links
{
  echo "no-resolv"; echo "no-hosts"; echo "bind-dynamic"; echo "log-facility=/etc/lab/dnsmasq.log"
  echo "address=/ok.test/198.51.100.10"
  echo "dhcp-leasefile=/etc/lab/leases"; echo "dhcp-authoritative"; echo "enable-ra"
  for n in 10 11; do
    [ $n = 10 ] && dev=$LAN || dev=$LAN2
    echo "interface=$dev"
    [ "$1" = v6only ] || {
      echo "dhcp-range=set:n$n,10.82.$n.50,10.82.$n.99,2m"
      echo "dhcp-option=tag:n$n,option:router,10.82.$n.254"
      echo "dhcp-option=tag:n$n,option:dns-server,10.82.$n.254"
    }
    echo "dhcp-range=set:v$n,::,constructor:$dev,ra-stateless,64,2m"
    echo "ra-param=$dev,10,60"
  done
  # Routes that are more specific than any tunnel. The default route has to be
  # repeated, because clients then ignore the ordinary router option.
  [ "$1" = hostile ] &&
    echo "dhcp-option-force=tag:n10,option:classless-static-route,0.0.0.0/0,10.82.10.254,198.51.100.0/25,10.82.10.254,203.0.113.0/24,10.82.10.254,172.30.7.0/25,10.82.10.254"
  true
} > /etc/dnsmasq.conf
pkill -x dnsmasq || true
while pgrep -x dnsmasq >/dev/null; do sleep 0.05; done
dnsmasq
