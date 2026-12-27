#!/usr/bin/env bash
# Optional helper: build a self-contained native Intel VAAPI/QSV FFmpeg bundle
# (zero Docker on OpenWrt!) on an x86_64 Ubuntu/Debian machine and deploy it to
# an x86_64 OpenWrt router at /usr/lib/multicast-relay/ffmpeg-hw.
#
# Usage:
#   ./scripts/install-ffmpeg-hw-x86_64.sh root@192.168.1.1

set -euo pipefail

ROUTER="${1:-root@192.168.1.1}"
WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT

if ! command -v docker >/dev/null 2>&1; then
    echo "This build helper uses a temporary Debian container on your PC to extract" >&2
    echo "jellyfin-ffmpeg7 + Intel VAAPI (iHD) + glibc libs cleanly into a tarball." >&2
    echo "The router itself does NOT need Docker." >&2
    exit 1
fi

echo "==> Extracting jellyfin-ffmpeg7 + Intel iHD VAAPI + glibc runtime into tarball..."
docker run --rm --platform linux/amd64 -v "${WORK_DIR}:/out" debian:bookworm-slim bash -euo pipefail -c '
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends ca-certificates curl gnupg xz-utils
curl -fsSL https://repo.jellyfin.org/jellyfin_team.gpg.key | gpg --dearmor -o /usr/share/keyrings/jellyfin.gpg
echo "deb [signed-by=/usr/share/keyrings/jellyfin.gpg] https://repo.jellyfin.org/debian bookworm main" > /etc/apt/sources.list.d/jellyfin.list
apt-get update -qq
apt-get install -y -qq --no-install-recommends jellyfin-ffmpeg7 intel-media-va-driver-non-free || \
    apt-get install -y -qq --no-install-recommends jellyfin-ffmpeg7 intel-media-va-driver

ROOT="/tmp/ffmpeg-hw"
mkdir -p "${ROOT}/usr/lib/x86_64-linux-gnu/dri" "${ROOT}/usr/lib/jellyfin-ffmpeg/lib" "${ROOT}/lib64"
cp -a /usr/lib/jellyfin-ffmpeg/. "${ROOT}/usr/lib/jellyfin-ffmpeg/"
cp -a /usr/lib/x86_64-linux-gnu/dri/iHD_drv_video.so "${ROOT}/usr/lib/x86_64-linux-gnu/dri/" 2>/dev/null || true
cp -a /usr/lib/x86_64-linux-gnu/dri/i965_drv_video.so "${ROOT}/usr/lib/x86_64-linux-gnu/dri/" 2>/dev/null || true

collect_deps() {
    ldd "$1" 2>/dev/null | awk "/=> \//{print \$3} /^\t\//{print \$1}" | while read -r lib; do
        [ -f "$lib" ] || continue
        case "$lib" in
            /usr/lib/jellyfin-ffmpeg/*) continue ;;
        esac
        cp -aL "$lib" "${ROOT}/usr/lib/x86_64-linux-gnu/$(basename "$lib")" 2>/dev/null || true
    done
}

collect_deps /usr/lib/jellyfin-ffmpeg/ffmpeg
collect_deps /usr/lib/jellyfin-ffmpeg/ffprobe
for drv in "${ROOT}/usr/lib/x86_64-linux-gnu/dri/"*.so; do
    [ -f "$drv" ] && collect_deps "$drv"
done
cp -aL /lib64/ld-linux-x86-64.so.2 "${ROOT}/usr/lib/x86_64-linux-gnu/ld-linux-x86-64.so.2"
tar -czf /out/ffmpeg-hw-x86_64.tar.gz -C /tmp ffmpeg-hw
'

echo "==> Deploying hardware FFmpeg bundle to ${ROUTER}:/usr/lib/multicast-relay/ffmpeg-hw ..."
scp "${WORK_DIR}/ffmpeg-hw-x86_64.tar.gz" "${ROUTER}:/tmp/ffmpeg-hw-x86_64.tar.gz"
ssh "$ROUTER" '
mkdir -p /usr/lib/multicast-relay
rm -rf /usr/lib/multicast-relay/ffmpeg-hw
tar -xzf /tmp/ffmpeg-hw-x86_64.tar.gz -C /usr/lib/multicast-relay
rm -f /tmp/ffmpeg-hw-x86_64.tar.gz
ln -sfn /usr/lib/multicast-relay/ffmpeg-hw/usr/lib/jellyfin-ffmpeg /usr/lib/jellyfin-ffmpeg
/usr/bin/multicast-relay-ffmpeg -version | head -n 2
/etc/init.d/multicast-relay restart 2>/dev/null || true
'
echo "==> Done! Native VAAPI hardware FFmpeg installed on ${ROUTER}."
