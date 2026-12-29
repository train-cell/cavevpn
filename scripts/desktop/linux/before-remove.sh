# Before the last version goes, while its programs are still here: undo
# everything it did to the network. Without them nobody could.
if [ -d /run/systemd/system ]; then
    if [ -e /var/lib/cavevpn/agent/journal ] && ! /usr/bin/cavevpn recover --yes; then
        # An agent that hangs holds on to its records. Then without it.
        systemctl stop cavevpn-agent.service || true
        if ! /usr/bin/cavevpn recover --yes; then
            systemctl start cavevpn-agent.service || true
            echo "Cave VPN was not removed, because not all of its network settings could be undone." >&2
            echo "What is left: sudo cavevpn doctor" >&2
            exit 1
        fi
    fi
    systemctl stop cavevpn-agent.service cavevpn-guard.service || true
fi
