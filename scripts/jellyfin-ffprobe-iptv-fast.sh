#!/usr/bin/env bash
# Fast ffprobe wrapper for Jellyfin live IPTV streams from multicast-relay.
# Only reduces analyzeduration/probesize for local multicast-relay live stream URLs;
# all movies, TV shows, VOD replay, and local files pass through untouched.

set -euo pipefail

REAL_FFPROBE="/usr/lib/jellyfin-ffmpeg/ffprobe"
IPTV_HOST_ANY="${IPTV_FAST_HOST_ANY:-192\.168\.1\.1:8088/}"
IPTV_HOST_PATTERN="${IPTV_FAST_HOST_PATTERN:-192\.168\.1\.1:8088/(ts|transcode|ffmpeg)/}"

is_iptv_any=0
is_iptv_live=0
for arg in "$@"; do
    if [[ "$arg" =~ $IPTV_HOST_ANY ]]; then
        is_iptv_any=1
    fi
    if [[ "$arg" =~ $IPTV_HOST_PATTERN ]]; then
        is_iptv_live=1
    fi
done

# Always bypass HTTP_PROXY for local router (FFmpeg/ffprobe ignore CIDR in no_proxy).
if [[ "$is_iptv_any" -eq 1 ]]; then
    unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY all_proxy ALL_PROXY
fi

if [[ "$is_iptv_live" -ne 1 ]]; then
    exec "$REAL_FFPROBE" "$@"
fi

new_args=()
args=("$@")
i=0
n=${#args[@]}
while (( i < n )); do
    a="${args[$i]}"
    case "$a" in
        -analyzeduration)
            new_args+=("-analyzeduration" "2000000")
            ((i+=2))
            continue
            ;;
        -probesize)
            new_args+=("-probesize" "15000000")
            ((i+=2))
            continue
            ;;
        *)
            new_args+=("$a")
            ((i+=1))
            ;;
    esac
done

exec "$REAL_FFPROBE" "${new_args[@]}"
