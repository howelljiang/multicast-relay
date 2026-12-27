#!/usr/bin/env bash
# Install or uninstall the low-latency Jellyfin IPTV FFmpeg wrapper.
# Usage:
#   sudo ./scripts/install-jellyfin-fast-iptv.sh
#   sudo ./scripts/install-jellyfin-fast-iptv.sh --uninstall

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TARGET_DIR="/usr/local/lib/jellyfin-ffmpeg-fast"
DEFAULT_FILE="/etc/default/jellyfin"

if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    echo "Please run with sudo: sudo $0 $*" >&2
    exit 1
fi

if [[ "${1:-}" == "--uninstall" ]]; then
    sed -i 's|^JELLYFIN_FFMPEG_OPT=.*|JELLYFIN_FFMPEG_OPT="--ffmpeg=/usr/lib/jellyfin-ffmpeg/ffmpeg"|' "$DEFAULT_FILE"
    rm -rf "$TARGET_DIR"
    systemctl restart jellyfin
    echo "Reverted Jellyfin to default /usr/lib/jellyfin-ffmpeg/ffmpeg and restarted jellyfin."
    exit 0
fi

mkdir -p "$TARGET_DIR"
install -m 0755 "$SCRIPT_DIR/jellyfin-ffmpeg-iptv-fast.sh" "$TARGET_DIR/ffmpeg"
install -m 0755 "$SCRIPT_DIR/jellyfin-ffprobe-iptv-fast.sh" "$TARGET_DIR/ffprobe"
ln -sfn /usr/lib/jellyfin-ffmpeg/vainfo "$TARGET_DIR/vainfo"
ln -sfn /usr/lib/jellyfin-ffmpeg/lib "$TARGET_DIR/lib"
ln -sfn /usr/lib/jellyfin-ffmpeg/share "$TARGET_DIR/share"

if [[ ! -f "${DEFAULT_FILE}.bak.orig" ]]; then
    cp -a "$DEFAULT_FILE" "${DEFAULT_FILE}.bak.orig"
fi

if grep -q '^JELLYFIN_FFMPEG_OPT=' "$DEFAULT_FILE"; then
    sed -i "s|^JELLYFIN_FFMPEG_OPT=.*|JELLYFIN_FFMPEG_OPT=\"--ffmpeg=${TARGET_DIR}/ffmpeg\"|" "$DEFAULT_FILE"
else
    echo "JELLYFIN_FFMPEG_OPT=\"--ffmpeg=${TARGET_DIR}/ffmpeg\"" >> "$DEFAULT_FILE"
fi

systemctl restart jellyfin
sleep 2
systemctl is-active --quiet jellyfin && echo "OK: Jellyfin restarted with fast IPTV wrapper (${TARGET_DIR}/ffmpeg)"
grep '^JELLYFIN_FFMPEG_OPT=' "$DEFAULT_FILE"
