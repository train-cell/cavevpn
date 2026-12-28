#!/usr/bin/env bash
set -euo pipefail
mkdir -p /lab/shared

# Generate lab CA + verifier cert + valid DoT cert + wrong-hostname DoT cert
if [ ! -f /lab/shared/lab-ca.crt ]; then
  openssl req -x509 -newkey rsa:2048 -nodes \
    -keyout /lab/shared/lab-ca.key -out /lab/shared/lab-ca.crt \
    -days 7 -subj "/CN=CaveVPN-Lab-CA" 2>/dev/null

  # Verifier HTTPS cert
  cat > /tmp/ver.ext <<'EOF'
subjectAltName=DNS:verifier.test,IP:10.77.99.10,IP:fd77:99::10
EOF
  openssl req -newkey rsa:2048 -nodes \
    -keyout /lab/shared/verifier.key -out /tmp/ver.csr \
    -subj "/CN=verifier.test" 2>/dev/null
  openssl x509 -req -in /tmp/ver.csr -CA /lab/shared/lab-ca.crt -CAkey /lab/shared/lab-ca.key \
    -CAcreateserial -out /lab/shared/verifier.crt -days 7 -extfile /tmp/ver.ext 2>/dev/null

  # Valid DoT cert (dot.lab.test)
  cat > /tmp/dot.ext <<'EOF'
subjectAltName=DNS:dot.lab.test,IP:10.77.99.10,IP:fd77:99::10
EOF
  openssl req -newkey rsa:2048 -nodes \
    -keyout /lab/shared/dot.key -out /tmp/dot.csr \
    -subj "/CN=dot.lab.test" 2>/dev/null
  openssl x509 -req -in /tmp/dot.csr -CA /lab/shared/lab-ca.crt -CAkey /lab/shared/lab-ca.key \
    -CAcreateserial -out /lab/shared/dot.crt -days 7 -extfile /tmp/dot.ext 2>/dev/null

  # Wrong-hostname DoT cert (for E06-02 TLS auth name failure test)
  cat > /tmp/wrong.ext <<'EOF'
subjectAltName=DNS:wrong.lab.test
EOF
  openssl req -newkey rsa:2048 -nodes \
    -keyout /lab/shared/wrong-dot.key -out /tmp/wrong.csr \
    -subj "/CN=wrong.lab.test" 2>/dev/null
  openssl x509 -req -in /tmp/wrong.csr -CA /lab/shared/lab-ca.crt -CAkey /lab/shared/lab-ca.key \
    -CAcreateserial -out /lab/shared/wrong-dot.crt -days 7 -extfile /tmp/wrong.ext 2>/dev/null
fi

# Route back to lab_lan and lab_wan via cvpn-isp (10.77.99.254 / fd77:99::254)
ip route replace 10.77.10.0/24 via 10.77.99.254
ip route replace 10.77.20.0/24 via 10.77.99.254
ip -6 route replace fd77:10::/64 via fd77:99::254
ip -6 route replace fd77:20::/64 via fd77:99::254

python3 /lab/dns_upstream.py &
python3 /lab/verifier.py &
touch /lab/shared/verifier.ready
echo "verifier ready (HTTPS :8443, HTTP :8080, DoT :853, bad-DoT :854)"
wait
