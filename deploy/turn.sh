#!/bin/bash
# Run inside the pinned coturn image on its own IPv4 bridge.
set -euo pipefail
umask 077

fail() { printf '%s\n' "$1" >&2; exit 1; }

ipv4() {
    local octet
    [[ $1 =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || return 1
    for octet in ${1//./ }; do
        [[ $octet == 0 || $octet != 0* ]] && (( octet < 256 )) || return 1
    done
    octet=${1%%.*}
    (( octet > 0 && octet < 224 && octet != 127 ))
}

[[ $HARMONY_HOST =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$ ]] ||
    fail 'Set HARMONY_HOST to a lowercase DNS name without a scheme, port or path.'
ipv4 "$HARMONY_IPV4" || fail 'Set HARMONY_IPV4 to the public IPv4 address.'
local_ip=$(hostname -i)
ipv4 "$local_ip" || fail 'The relay needs a single IPv4 bridge address.'

# The image owns this volume as UID 65534. Only Harmony mounts it elsewhere,
# read-only, with the matching supplementary group.
key=/var/lib/coturn/secret
if [[ ! -e $key ]]; then
    od -An -N32 -tx1 /dev/urandom | tr -d ' \n' > "$key.new"
    chmod 0440 "$key.new"
    mv "$key.new" "$key"
fi
secret=$(cat "$key")
[[ $secret =~ ^[0-9a-f]{64}$ ]] || fail 'Invalid TURN key. Check the relay volume.'

# Both clients must use this same relay. Coturn maps its advertised public
# address back to the bridge address before checking permissions. Keep the
# allocation ports private and deny all other destinations.
cat > /tmp/turnserver.conf <<EOF
listening-port=3478
listening-ip=$local_ip
relay-ip=$local_ip
external-ip=$HARMONY_IPV4/$local_ip
min-port=32200
max-port=32327
relay-threads=1
realm=$HARMONY_HOST
fingerprint
use-auth-secret
static-auth-secret=$secret
stale-nonce=600
no-cli
no-stun
no-tls
no-dtls
no-tcp-relay
no-multicast-peers
no-software-attribute
denied-peer-ip=0.0.0.0-255.255.255.255
denied-peer-ip=::-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff
allowed-peer-ip=$local_ip
user-quota=16
total-quota=96
pidfile=/tmp/turnserver.pid
userdb=/tmp/turndb
log-file=stdout
EOF
exec /usr/bin/turnserver -c /tmp/turnserver.conf --use-auth-secret
