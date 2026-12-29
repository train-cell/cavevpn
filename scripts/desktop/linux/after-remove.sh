# After the last version is gone.
rm -rf /run/cavevpn /run/cavevpn-guard
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload || true
    # After a crash systemd would go on listing a service that is gone as failed.
    for service in cavevpn-agent.service cavevpn-guard.service; do
        systemctl reset-failed "$service" 2>/dev/null || true
    done
fi
