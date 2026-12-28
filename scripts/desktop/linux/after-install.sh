# After the files are in place. $1 is "first" or "upgrade".
units="cavevpn-guard.service cavevpn-agent.service"

# The account of the resolver. A purge removes it only if it came from here.
if ! getent passwd cavevpn-dns >/dev/null; then
    mkdir -p /var/lib/cavevpn
    touch /var/lib/cavevpn/made-account
fi
systemd-sysusers cavevpn-desktop.conf

if [ "$1" = first ]; then
    # The service answers only the people on its list. The one who installs is
    # put on it, if the installer says who that is. Everybody else sees in the
    # app what an administrator has to run.
    person="${SUDO_UID:-${PKEXEC_UID:-}}"
    case "$person" in
        0 | '' | *[!0-9]*) ;;
        *) /usr/libexec/cavevpn/cavevpn-agent allow "$person" ;;
    esac
    systemctl --quiet enable $units
fi

# Nothing runs yet while an image is being built.
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload
    # The guard stays as it is: an upgrade never opens it and never closes it.
    # An agent that starts goes on from what the one before wrote down.
    if systemctl --quiet is-enabled cavevpn-agent.service; then
        systemctl restart cavevpn-agent.service ||
            echo "Cave VPN is installed, but its service did not start. See: sudo cavevpn doctor" >&2
    fi
fi
