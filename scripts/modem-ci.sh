#!/usr/bin/env bash
# Run real modem calls through D-PBX: two dmodemd softmodems register
# with dpbx, and one calls the other in each modulation of the list.
#
# Usage: sudo scripts/modem-ci.sh DPBX DMODEMD LOGDIR [MODULATION:BYTES ...]
#
# DPBX and DMODEMD are the binaries. LOGDIR gets the logs. dmodemd must
# run as root, because it makes the /dev/ttyDM<n> links.
set -euo pipefail

dpbx=$(realpath "$1"); dmodemd=$(realpath "$2"); logs=$(realpath -m "$3"); shift 3
calls=("$@")
[ ${#calls[@]} -gt 0 ] || calls=(auto:16384 V34:16384 V32B:8192)
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$logs"
cd "$logs"

cat > dpbx.json <<'JSON'
{
  "sip": {
    "addr": "127.0.0.1:5060",
    "users": {"201": "pw201", "202": "pw202"},
    "rtp_min": 20000, "rtp_max": 20999
  },
  "routes": {"_2XX": {"app": "app.dial", "args": ["sip:${EXTEN}", "30", "data"]}}
}
JSON

pids=()
cleanup() { kill "${pids[@]}" 2>/dev/null || true; }
trap cleanup EXIT

"$dpbx" -config dpbx.json > dpbx.log 2>&1 & pids+=($!)
sleep 1
# The answering modem registers (-L). The caller does not register; it
# answers the digest challenge of the realm "dpbx".
SIP_LOGIN=201:pw201@127.0.0.1:5060 SIP_PORT=5070 SIP_LOG_LEVEL=3 \
	"$dmodemd" -n -L dmodem1 > answer.log 2>&1 & pids+=($!)
SIP_LOGIN=202:pw202@127.0.0.1:5060 SIP_PORT=5072 SIP_REALM=dpbx SIP_LOG_LEVEL=3 \
	"$dmodemd" -n dmodem2 > caller.log 2>&1 & pids+=($!)

# Wait for the ptys and the registration.
for _ in $(seq 50); do
	[ -e /dev/ttyDM1 ] && [ -e /dev/ttyDM2 ] && grep -q 'user=201' dpbx.log && break
	sleep 0.2
done
grep -q 'user=201' dpbx.log || { echo "the answering modem did not register"; exit 1; }

failed=0
for c in "${calls[@]}"; do
	mod=${c%%:*}; bytes=${c#*:}
	echo "== $mod"
	if ! timeout 400 python3 "$here/modem-call.py" /dev/ttyDM2 /dev/ttyDM1 201 "$mod" "$bytes"; then
		failed=1
	fi
	sleep 2
done
echo "== RTP statistics from D-PBX"
grep 'sip: rtp' dpbx.log | sed 's/.*stats=/  /'
if grep 'sip: rtp' dpbx.log | grep -qv 'Lost:0 '; then
	echo "packet loss on the loopback path"; failed=1
fi
exit $failed
