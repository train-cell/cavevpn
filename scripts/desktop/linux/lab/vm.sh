#!/bin/dash
# Starts the emulated computer, or passes a command on to it as the same user.
set -eu
if [ "${1:-}" = boot ]; then
    case "$(uname -m)" in
        aarch64) machine="qemu-system-aarch64 -M virt -cpu max,pauth-impdef=on" tty=ttyAMA0 ;;
        *) machine="qemu-system-x86_64 -M q35 -cpu max" tty=ttyS0 ;;
    esac
    # The network of the lab, not the one of the container system.
    ip route replace default via 10.84.10.254
    # A new computer every time: nothing is written to its disk. The provider
    # knows it by the address of this container's card.
    exec $machine -smp 2 -m 1536 -snapshot -kernel /kernel $(test -e /initrd && echo -initrd /initrd) \
        -append "root=/dev/vda rw console=$tty quiet net.ifnames=0 apparmor=1 security=apparmor" \
        -drive file=/disk,if=virtio,format=raw -device virtio-rng-pci \
        -nic "user,model=virtio-net-pci,mac=$(cat /sys/class/net/eth0/address),hostfwd=tcp:127.0.0.1:2222-:22" \
        -nographic < /dev/null
fi
case "$(basename "$0") ${1:-}" in
    "bash -c") command="$2" ;;
    bash*) exec /bin/bash "$@" ;;
    *) command="$0$(for word in "$@"; do printf " '%s'" "$(printf %s "$word" | sed "s/'/'\\\\''/g")"; done)" ;;
esac
case "$(id -u)" in 0) who=root ;; 1000) who=ada ;; *) who=bob ;; esac
exec ssh -T -q -i "/key-$(id -u)" -p 2222 -o BatchMode=yes -o ConnectTimeout=20 -o StrictHostKeyChecking=no \
    -o UserKnownHostsFile=/dev/null "$who@127.0.0.1" "$command"
