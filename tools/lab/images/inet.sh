#!/bin/bash
set -eu
for a in 198.51.100.10/32 198.51.100.53/32; do ip addr add "$a" dev lo; done
ip -6 addr add 2001:db8:100::10/128 dev lo
ip route replace default via 10.82.20.254
ip -6 route replace default via fd82:0:20::254
ip route add 203.0.113.1/32 via 10.82.20.31
ip route add 203.0.113.2/32 via 10.82.20.32
ip -6 route add 2001:db8:e1::1/128 via fd82:0:20::31
ip -6 route add 2001:db8:e2::1/128 via fd82:0:20::32
iperf3 -s -D
until [ -x /opt/cvlab/cvlab ]; do sleep 0.2; done
exec /opt/cvlab/cvlab inet
