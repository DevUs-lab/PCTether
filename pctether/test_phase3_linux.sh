#!/usr/bin/env bash
# Phase 3 Linux networking test script
# Run as root (or with sudo) on a Linux machine with:
#   - adb in PATH and phone connected via USB with LinkBridge running
#   - pctether_linux_amd64 (or pctether_linux_arm64) copied to this machine
#
# Usage:  sudo bash test_phase3_linux.sh
set -euo pipefail

BINARY="./pctether_linux_amd64"
IFACE="PCTether"
ADAPTER_IP="10.1.19.2"

RED='\033[0;31m'; GREEN='\033[0;32m'; NC='\033[0m'
pass() { echo -e "${GREEN}PASS${NC} $1"; }
fail() { echo -e "${RED}FAIL${NC} $1"; exit 1; }

echo "=== Phase 3 Prerequisites ==="

# adb device check
if ! adb devices | grep -q $'\tdevice'; then
    fail "No ADB device found. Connect phone with USB debugging and start LinkBridge."
fi
pass "adb device connected"

# adb forward
adb forward tcp:1080 tcp:1080
pass "adb forward tcp:1080 tcp:1080"

# Quick SOCKS5 sanity
if ! curl -s --socks5-hostname 127.0.0.1:1080 --max-time 10 https://example.com -o /dev/null; then
    fail "SOCKS5 proxy not responding. Is LinkBridge running on the phone?"
fi
pass "SOCKS5 proxy responding"

echo ""
echo "=== Starting pctether tunnel ==="

chmod +x "$BINARY"

# Start pctether in background, capture PID
"$BINARY" &
PCTETHER_PID=$!
echo "pctether PID: $PCTETHER_PID"

# Give it 3 seconds to bring up the interface
sleep 3

# Verify interface is up
if ! ip link show "$IFACE" &>/dev/null; then
    kill "$PCTETHER_PID" 2>/dev/null || true
    fail "Interface $IFACE not created"
fi
pass "Interface $IFACE created"

# Verify IP address
if ! ip addr show "$IFACE" | grep -q "$ADAPTER_IP"; then
    kill "$PCTETHER_PID" 2>/dev/null || true
    fail "IP $ADAPTER_IP not configured on $IFACE"
fi
pass "IP $ADAPTER_IP/24 configured"

# Verify split-default routes
if ! ip route show | grep -q "0.0.0.0/1"; then
    kill "$PCTETHER_PID" 2>/dev/null || true
    fail "Split-default route 0.0.0.0/1 not found"
fi
if ! ip route show | grep -q "128.0.0.0/1"; then
    kill "$PCTETHER_PID" 2>/dev/null || true
    fail "Split-default route 128.0.0.0/1 not found"
fi
pass "Split-default routes installed"

echo ""
echo "=== Phase 3 Connectivity Tests ==="

# Test: DNS lookup (no proxy env vars set)
echo "Testing DNS (nslookup example.com)..."
if ! nslookup example.com 2>&1 | grep -q "Address:"; then
    kill "$PCTETHER_PID" 2>/dev/null || true
    fail "DNS lookup failed"
fi
pass "nslookup example.com"

# Test: HTTPS (no proxy env vars)
echo "Testing HTTPS (curl https://example.com)..."
if ! curl -s --noproxy "*" --max-time 15 https://example.com -o /dev/null; then
    kill "$PCTETHER_PID" 2>/dev/null || true
    fail "HTTPS to example.com failed"
fi
pass "curl https://example.com"

# Test: external IP shows phone's IP
echo "Testing external IP via ifconfig.me..."
EXT_IP=$(curl -s --noproxy "*" --max-time 15 https://ifconfig.me)
echo "  External IP: $EXT_IP"
if [[ -z "$EXT_IP" ]]; then
    fail "Could not get external IP"
fi
pass "External IP: $EXT_IP (should match phone's IP)"

echo ""
echo "=== Stopping pctether ==="
kill "$PCTETHER_PID"
wait "$PCTETHER_PID" 2>/dev/null || true
sleep 2

echo ""
echo "=== Phase 3 Cleanup Verification ==="

# Verify interface is gone
if ip link show "$IFACE" &>/dev/null; then
    fail "Interface $IFACE still exists after shutdown"
fi
pass "Interface $IFACE removed"

# Verify split-default routes are gone
if ip route show | grep -q "0.0.0.0/1 dev $IFACE"; then
    fail "Route 0.0.0.0/1 still present"
fi
if ip route show | grep -q "128.0.0.0/1 dev $IFACE"; then
    fail "Route 128.0.0.0/1 still present"
fi
pass "Split-default routes removed"

echo ""
echo "=================================="
echo -e "${GREEN}Phase 3: ALL TESTS PASSED${NC}"
echo "=================================="
