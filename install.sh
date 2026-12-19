#!/bin/sh
# PCTether Linux installer.
#
# Downloads the release archive for this machine's CPU, verifies its SHA-256
# checksum, installs the pctether binary to /usr/local/bin, and installs the
# desktop menu entry and icons under /usr/local/share.
#
# Usage:
#   sh install.sh             install (or upgrade) pctether
#   sh install.sh --version   print this installer's version
#   sh install.sh --uninstall remove pctether and its desktop entries

set -eu

# ---------------------------------------------------------------------------
# Settings
# ---------------------------------------------------------------------------
SCRIPT_VERSION="0.1.2"
GITHUB_USER="DevUs-lab"
REPO="PCTether"
BASE_URL="https://github.com/${GITHUB_USER}/${REPO}/releases/latest/download"
INSTALL_PATH="/usr/local/bin/pctether"
APP_SHARE="/usr/local/share"
ICON_SIZES="16x16 24x24 32x32 48x48 64x64 128x128 256x256 512x512"

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------
TMP_DIR=""

cleanup() {
    if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
        rm -rf "$TMP_DIR"
    fi
}
# Clean up on normal exit and on common termination signals.
trap cleanup 0
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

die() {
    printf 'install.sh: error: %s\n' "$1" >&2
    exit 1
}

usage() {
    printf '%s\n' \
        "Usage: sh install.sh [--version | --uninstall]" \
        "" \
        "  (no arguments)  Install or upgrade pctether to ${INSTALL_PATH}" \
        "  --version       Print installer version" \
        "  --uninstall     Remove ${INSTALL_PATH} and desktop entries" \
        "  --help          Show this help"
}

as_root() {
    # Run a command as root, using sudo only when we are not already root.
    if [ "$(id -u)" -eq 0 ]; then
        "$@"
    else
        if ! command -v sudo >/dev/null 2>&1; then
            die "sudo is required to modify ${INSTALL_PATH}"
        fi
        sudo "$@"
    fi
}

detect_arch() {
    # Map uname -m values to the release archive architecture names.
    case "$(uname -m)" in
        x86_64)
            ARCH="amd64"
            ;;
        aarch64|arm64)
            ARCH="arm64"
            ;;
        *)
            die "unsupported CPU architecture: $(uname -m) (supported: x86_64, aarch64)"
            ;;
    esac
}

download() {
    # Download URL to DEST. Uses curl or wget, whichever is installed.
    url="$1"
    dest="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --retry 3 -o "$dest" "$url" || die "download failed: $url"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$dest" "$url" || die "download failed: $url"
    else
        die "curl or wget is required to download release files"
    fi
}

# ---------------------------------------------------------------------------
# Arguments
# ---------------------------------------------------------------------------
case "${1:-}" in
    "")
        ;;
    --version)
        printf 'install.sh %s\n' "$SCRIPT_VERSION"
        exit 0
        ;;
    --uninstall)
        if [ ! -e "$INSTALL_PATH" ] && [ ! -e "${APP_SHARE}/applications/pctether.desktop" ]; then
            printf 'pctether is not installed\n'
            exit 0
        fi
        printf 'Removing pctether...\n'
        as_root rm -f "$INSTALL_PATH"
        as_root rm -f "${APP_SHARE}/applications/pctether.desktop"
        for size_dir in $ICON_SIZES; do
            as_root rm -f "${APP_SHARE}/icons/hicolor/${size_dir}/apps/pctether.png"
        done
        if command -v update-desktop-database >/dev/null 2>&1; then
            as_root update-desktop-database "${APP_SHARE}/applications" >/dev/null 2>&1 || true
        fi
        if command -v gtk-update-icon-cache >/dev/null 2>&1; then
            as_root gtk-update-icon-cache -f -t "${APP_SHARE}/icons/hicolor" >/dev/null 2>&1 || true
        fi
        printf 'pctether uninstalled.\n'
        exit 0
        ;;
    --help|-h)
        usage
        exit 0
        ;;
    *)
        usage >&2
        die "unknown option: $1"
        ;;
esac

# ---------------------------------------------------------------------------
# Install
# ---------------------------------------------------------------------------
detect_arch
ARCHIVE="pctether-linux-${ARCH}.tar.gz"
ARCHIVE_URL="${BASE_URL}/${ARCHIVE}"
SUMS_URL="${BASE_URL}/SHA256SUMS.txt"

# Create a private temporary directory; it is removed by the exit trap.
TMP_DIR="$(mktemp -d)" || die "could not create a temporary directory"

printf 'Downloading %s and SHA256SUMS.txt...\n' "$ARCHIVE"
download "$ARCHIVE_URL" "${TMP_DIR}/${ARCHIVE}"
download "$SUMS_URL" "${TMP_DIR}/SHA256SUMS.txt"

# Find the expected checksum for our archive in SHA256SUMS.txt.
EXPECTED="$(awk -v file="$ARCHIVE" '$2 == file || $2 == "*" file { print $1; exit }' \
    "${TMP_DIR}/SHA256SUMS.txt")"
if [ -z "$EXPECTED" ]; then
    die "no checksum found for ${ARCHIVE} in SHA256SUMS.txt"
fi
if ! command -v sha256sum >/dev/null 2>&1; then
    die "sha256sum is required to verify the download"
fi

# Verify checksum; on mismatch delete the download and stop.
ACTUAL="$(sha256sum "${TMP_DIR}/${ARCHIVE}" | awk '{ print $1 }')"
if [ "$ACTUAL" != "$EXPECTED" ]; then
    rm -f "${TMP_DIR}/${ARCHIVE}"
    die "checksum mismatch for ${ARCHIVE} (expected ${EXPECTED}, got ${ACTUAL})"
fi
printf 'Checksum verified.\n'

# Extract into the temporary directory and confirm the binary is there.
mkdir "${TMP_DIR}/extract"
tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "${TMP_DIR}/extract" \
    || die "failed to extract ${ARCHIVE}"
if [ ! -f "${TMP_DIR}/extract/pctether" ]; then
    die "archive did not contain a pctether binary"
fi

printf 'Installing %s (mode 755)...\n' "$INSTALL_PATH"
as_root install -m 755 "${TMP_DIR}/extract/pctether" "$INSTALL_PATH"

# Install the desktop menu entry and icons system-wide (optional files).
if [ -f "${TMP_DIR}/extract/pctether.desktop" ]; then
    as_root install -d "${APP_SHARE}/applications"
    as_root install -m 644 "${TMP_DIR}/extract/pctether.desktop" \
        "${APP_SHARE}/applications/pctether.desktop"
fi
if [ -d "${TMP_DIR}/extract/icons/hicolor" ]; then
    for icon in "${TMP_DIR}/extract/icons/hicolor"/*/apps/pctether.png; do
        [ -f "$icon" ] || continue
        size_dir="$(basename "$(dirname "$(dirname "$icon")")")"
        as_root install -d "${APP_SHARE}/icons/hicolor/${size_dir}/apps"
        as_root install -m 644 "$icon" \
            "${APP_SHARE}/icons/hicolor/${size_dir}/apps/pctether.png"
    done
fi
if command -v update-desktop-database >/dev/null 2>&1; then
    as_root update-desktop-database "${APP_SHARE}/applications" >/dev/null 2>&1 || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
    as_root gtk-update-icon-cache -f -t "${APP_SHARE}/icons/hicolor" >/dev/null 2>&1 || true
fi

# Check for adb but never install it automatically.
if ! command -v adb >/dev/null 2>&1; then
    printf '\n'
    printf 'NOTE: adb was not found in PATH. PCTether does not bundle adb.\n'
    printf 'Install Android platform-tools yourself with the command for your distro:\n'
    printf '  Kali/Debian/Ubuntu: sudo apt update && sudo apt install -y android-tools-adb\n'
    printf '  Fedora:             sudo dnf install -y android-tools\n'
    printf '  Arch:               sudo pacman -S --needed android-tools\n'
    printf 'Then reconnect the phone and run: adb devices\n'
fi

printf '\nPCTether %s installed.\n' "$SCRIPT_VERSION"
printf 'Next steps:\n'
printf '  1. Open PCTether on the phone and tap Start.\n'
printf '  2. Run: sudo pctether up\n'
printf '  3. Check: sudo pctether status\n'
printf '  Stop with Ctrl+C, or in another terminal: sudo pctether down\n'
