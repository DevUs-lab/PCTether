#!/usr/bin/env bash
# Phase 3 Linux networking test script
# Run as root (or with sudo) on a Linux machine with:
#   - adb in PATH and phone connected via USB with LinkBridge running
#   - pctether_linux_amd64 (or pctether_linux_arm64) copied to this machine
#
# Usage:  sudo bash test_phase3_linux.sh
set -euo pipefail

BINARY="./pctether_linux_amd64"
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
    fail "No ADB device found. Connect phone with USB debugging and start LinkBridge."
fi
pass "adb device connected"

adb forward tcp:1080 tcp:1080
pass "adb forward tcp:1080 tcp:1080"

if ! curl -s --socks5-hostname 127.0.0.1:1080 --max-time 10 https://example.com -o /dev/null; then
    fail "SOCKS5 proxy not responding. Is LinkBridge running on the phone?"
fi
pass "SOCKS5 proxy responding"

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
echo "=== Phase 3 Connectivity Tests ==="

echo "Testing DNS (nslookup example.com)..."
if ! nslookup example.com 2>&1 | grep -q "Address:"; then
    fail "DNS lookup failed"
fi
pass "nslookup example.com"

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

echo ""
echo "=================================="
echo -e "${GREEN}Phase 3: ALL TESTS PASSED${NC}"
echo "=================================="
