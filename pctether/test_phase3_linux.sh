#!/usr/bin/env bash
# Phase 3 Linux networking test script
# Run as root (or with sudo) on a Linux machine with:
#   - adb in PATH and phone connected via USB with PCTether running
#   - pctether_linux_amd64 (or pctether_linux_arm64) copied to this machine
#
# Usage:  sudo bash test_phase3_linux.sh
set -euo pipefail

BINARY="${PCTETHER_BIN:-}"
if [[ -z "$BINARY" ]]; then
    for candidate in ./pctether_linux_amd64 ./pctether_linux_arm64 ./pctether; do
        if [[ -x "$candidate" ]]; then BINARY="$candidate"; break; fi
    done
    if [[ -z "$BINARY" ]]; then
        BINARY="./pctether_linux_amd64"
    fi
fi
IFACE="tether0"
ADAPTER_IP="10.1.19.2"
PCTETHER_PID=""

RED='\033[0;31m'; GREEN='\033[0;32m'; NC='\033[0m'
pass() { echo -e "${GREEN}PASS${NC} $1"; }
fail() { echo -e "${RED}FAIL${NC} $1"; exit 1; }
cleanup() {
    if [[ -n "$PCTETHER_PID" ]] && kill -0 "$PCTETHER_PID" 2>/dev/null; then
        kill "$PCTETHER_PID" 2>/dev/null || true
        wait "$PCTETHER_PID" 2>/dev/null || true
    fi
}
trap cleanup EXIT

echo "=== Phase 3 Prerequisites ==="

if [[ $EUID -ne 0 ]]; then
    fail "Run as root (sudo bash test_phase3_linux.sh)"
fi

if ! adb devices | grep -q $'\tdevice'; then
    fail "No ADB device found. Connect phone with USB debugging and start PCTether."
fi
pass "adb device connected"

adb forward tcp:1080 tcp:1080 >/dev/null
pass "adb forward tcp:1080 tcp:1080 (prerequisite check)"

if ! curl -s --socks5-hostname 127.0.0.1:1080 --max-time 10 https://example.com -o /dev/null; then
    fail "SOCKS5 proxy not responding. Is PCTether running on the phone?"
fi
pass "SOCKS5 proxy responding"
adb forward --remove tcp:1080 >/dev/null 2>&1 || true

ORIG_DEFAULT=$(ip route show default || true)
ORIG_RESOLV=$(cat /etc/resolv.conf 2>/dev/null || true)

echo ""
echo "=== Starting pctether tunnel ==="

chmod +x "$BINARY"
"$BINARY" up &
PCTETHER_PID=$!
echo "pctether PID: $PCTETHER_PID"

for _ in $(seq 1 30); do
    if ip link show "$IFACE" &>/dev/null && ip route show | grep -q "0.0.0.0/1 dev $IFACE"; then
        break
    fi
    if ! kill -0 "$PCTETHER_PID" 2>/dev/null; then
        fail "pctether exited before the tunnel came up"
    fi
    sleep 0.5
done

if ! ip link show "$IFACE" &>/dev/null; then
    fail "Interface $IFACE not created"
fi
pass "Interface $IFACE created"

if ! ip addr show "$IFACE" | grep -q "$ADAPTER_IP"; then
    fail "IP $ADAPTER_IP not configured on $IFACE"
fi
pass "IP $ADAPTER_IP/24 configured"

if ! ip route show | grep -q "0.0.0.0/1 dev $IFACE"; then
    fail "Split-default route 0.0.0.0/1 not found"
fi
if ! ip route show | grep -q "128.0.0.0/1 dev $IFACE"; then
    fail "Split-default route 128.0.0.0/1 not found"
fi
pass "Split-default routes installed"

# Routes are installed before DNS is configured; wait until pctether reports
# running (set right after DNS setup) so the first lookup doesn't race it.
for _ in $(seq 1 30); do
    if "$BINARY" status 2>/dev/null | grep -q "^Status:  running"; then
        break
    fi
    if ! kill -0 "$PCTETHER_PID" 2>/dev/null; then
        fail "pctether exited before the tunnel was ready"
    fi
    sleep 0.5
done
if ! "$BINARY" status 2>/dev/null | grep -q "^Status:  running"; then
    fail "pctether status did not report running after tunnel setup"
fi
pass "pctether reports running (DNS configured)"

echo ""
echo "=== Tunnel forwards and PC link ==="
FWD_LIST=$(adb forward --list 2>/dev/null || true)
for spec in tcp:1080 tcp:1081 tcp:1082; do
    if ! echo "$FWD_LIST" | grep -q "$spec"; then
        fail "adb forward $spec missing"
    fi
done
pass "adb forwards tcp:1080, tcp:1081 and tcp:1082 present"
if adb shell "cat /proc/net/tcp /proc/net/tcp6 2>/dev/null" | grep -q ":043A "; then
    pass "phone PC-link port 1082 is active"
else
    echo "NOTE: could not read phone port 1082 from adb shell (phone should show 'Phone is connected with PC')"
fi

echo ""
echo "=== Phase 3 Connectivity Tests ==="

echo "Testing DNS (nslookup example.com)..."
DNS_OUT=$(nslookup example.com 2>&1 || true)
if ! echo "$DNS_OUT" | grep -qi "Name:.*example.com" && ! echo "$DNS_OUT" | grep -q "Address:.*[0-9]"; then
    fail "DNS lookup failed"
fi
pass "nslookup example.com"

echo "Testing UDP DNS through relay (nslookup example.com 8.8.8.8)..."
UDP_OUT=$(nslookup example.com 8.8.8.8 2>&1 || true)
if ! echo "$UDP_OUT" | grep -qi "Name:.*example.com"; then
    echo "$UDP_OUT"
    fail "UDP DNS through relay failed"
fi
pass "UDP DNS via relay to 8.8.8.8"

echo "Testing HTTPS (curl https://example.com)..."
if ! curl -s --noproxy "*" --max-time 15 https://example.com -o /dev/null; then
    fail "HTTPS to example.com failed"
fi
pass "curl https://example.com"

echo "Testing external IP via ifconfig.me..."
EXT_IP=$(curl -s --noproxy "*" --max-time 15 https://ifconfig.me)
echo "  External IP: $EXT_IP"
if [[ -z "$EXT_IP" ]]; then
    fail "Could not get external IP"
fi
pass "External IP: $EXT_IP (should match phone's IP/VPN IP)"

echo ""
echo "=== CLI status ==="
STATUS_OUT=$("$BINARY" status)
echo "$STATUS_OUT"
if ! echo "$STATUS_OUT" | grep -q "^Status:  running"; then
    fail "pctether status did not report running"
fi
pass "pctether status reports running"

echo ""
echo "=== Stopping pctether ==="
"$BINARY" down || true
wait "$PCTETHER_PID" 2>/dev/null || true
PCTETHER_PID=""
sleep 1

echo ""
echo "=== Phase 3 Cleanup Verification ==="

if ip link show "$IFACE" &>/dev/null; then
    fail "Interface $IFACE still exists after shutdown"
fi
pass "Interface $IFACE removed"

if ip route show | grep -q "0.0.0.0/1 dev $IFACE"; then
    fail "Route 0.0.0.0/1 still present"
fi
if ip route show | grep -q "128.0.0.0/1 dev $IFACE"; then
    fail "Route 128.0.0.0/1 still present"
fi
pass "Split-default routes removed"

if [[ "$(ip route show default || true)" != "$ORIG_DEFAULT" ]]; then
    fail "Original default route changed"
fi
pass "Original default route unchanged"

if [[ "$(cat /etc/resolv.conf 2>/dev/null || true)" != "$ORIG_RESOLV" ]]; then
    fail "/etc/resolv.conf was not restored"
fi
pass "/etc/resolv.conf restored (or untouched via resolvectl)"

if adb forward --list 2>/dev/null | grep -Eq 'tcp:(1080|1081|1082)'; then
    fail "adb forwards tcp:1080/1081/1082 still present"
fi
pass "adb forwards removed"

echo ""
echo "=================================="
echo -e "${GREEN}Phase 3: ALL TESTS PASSED${NC}"
echo "=================================="
