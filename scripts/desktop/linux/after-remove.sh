# After the last version is gone.
rm -rf /run/cavevpn /run/cavevpn-guard
if [ -d /run/systemd/system ]; then systemctl daemon-reload || true; fi
