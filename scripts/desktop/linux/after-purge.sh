# The person wants nothing to stay: no exits, no keys, no settings.
#
# The account goes only if this package made it and no other one declares it.
# Our own declaration is gone by now.
if [ -e /var/lib/cavevpn/made-account ] &&
    ! grep -qsE '^u!?[[:space:]]+cavevpn-dns[[:space:]]' /usr/lib/sysusers.d/*.conf /etc/sysusers.d/*.conf /run/sysusers.d/*.conf; then
    if getent passwd cavevpn-dns >/dev/null; then userdel cavevpn-dns || true; fi
    if getent group cavevpn-dns >/dev/null; then groupdel cavevpn-dns || true; fi
fi
rm -rf /var/lib/cavevpn
rm -f /etc/systemd/system/sysinit.target.wants/cavevpn-guard.service \
    /etc/systemd/system/multi-user.target.wants/cavevpn-agent.service
# systemd forgets the names behind those links only when it looks again.
if [ -d /run/systemd/system ]; then systemctl daemon-reload || true; fi
