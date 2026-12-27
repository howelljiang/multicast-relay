#!/usr/bin/env bash
# Low-latency HLS wrapper for Jellyfin live IPTV streams from multicast-relay.
# Only rewrites parameters when BOTH:
#   1. Input URL matches the local multicast-relay live stream endpoint (192.168.1.1:8088/(ts|transcode|ffmpeg)/)
#   2. Output format is HLS (-f hls)
# All other calls (movies, TV shows, VOD replay, capability probes) pass through untouched.

set -euo pipefail

REAL_FFMPEG="/usr/lib/jellyfin-ffmpeg/ffmpeg"
IPTV_HOST_ANY="${IPTV_FAST_HOST_ANY:-192\.168\.1\.1:8088/}"
IPTV_HOST_PATTERN="${IPTV_FAST_HOST_PATTERN:-192\.168\.1\.1:8088/(ts|transcode|ffmpeg)/}"

is_iptv_any=0
is_iptv_live=0
is_hls_out=0
prev=""
for arg in "$@"; do
    if [[ "$arg" =~ $IPTV_HOST_ANY ]]; then
        is_iptv_any=1
    fi
    if [[ "$arg" =~ $IPTV_HOST_PATTERN ]]; then
        is_iptv_live=1
    fi
    if [[ "$prev" == "-f" && "$arg" == "hls" ]]; then
        is_hls_out=1
    fi
    prev="$arg"
done

# FFmpeg does not understand CIDR (192.168.0.0/16) in no_proxy, causing local IPTV
# streams to go through HTTP_PROXY (xray/v2rayN) and leak zombie connections that
# exhaust ISP concurrent IGMP multicast slots. Always bypass proxy for local router.
if [[ "$is_iptv_any" -eq 1 ]]; then
    unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY all_proxy ALL_PROXY
fi

if [[ "$is_iptv_live" -ne 1 || "$is_hls_out" -ne 1 ]]; then
    exec "$REAL_FFMPEG" "$@"
fi

new_args=()
args=("$@")
i=0
n=${#args[@]}
rewrote_audio=0
while (( i < n )); do
    a="${args[$i]}"
    case "$a" in
        -re)
            # Never artificially throttle live IPTV ingest.
            ((i+=1))
            continue
            ;;
        -codec:a:0|-c:a:0|-c:a)
            val="${args[$((i+1))]:-}"
            if [[ "$val" == "copy" ]]; then
                # Broadcast IPTV AAC (ADTS/LATM) often triggers Chrome fMP4 MSE mediaError
                # when stream-copied via aac_adtstoasc, causing Jellyfin Web to flicker/restart
                # 2-3 times before falling back to libfdk_aac. Re-encode cleanly on attempt #1.
                new_args+=("$a" "libfdk_aac" "-ac" "2" "-b:a" "192k" "-ar" "48000")
                rewrote_audio=1
                ((i+=2))
                continue
            fi
            new_args+=("$a" "$val")
            ((i+=2))
            continue
            ;;
        -bsf:a)
            val="${args[$((i+1))]:-}"
            if [[ "$rewrote_audio" -eq 1 && "$val" == "aac_adtstoasc" ]]; then
                ((i+=2))
                continue
            fi
            new_args+=("$a" "$val")
            ((i+=2))
            continue
            ;;
        -hls_time)
            new_args+=("-hls_time" "1")
            ((i+=2))
            continue
            ;;
        -analyzeduration)
            new_args+=("-analyzeduration" "1500000")
            ((i+=2))
            continue
            ;;
        -probesize)
            new_args+=("-probesize" "15000000")
            ((i+=2))
            continue
            ;;
        -max_delay)
            new_args+=("-max_delay" "1000000")
            ((i+=2))
            continue
            ;;
        -g:v:0|-g)
            val="${args[$((i+1))]:-50}"
            if [[ "$val" =~ ^[0-9]+$ ]] && (( val > 50 )); then
                val="50"
            fi
            new_args+=("$a" "$val")
            ((i+=2))
            continue
            ;;
        -keyint_min:v:0|-keyint_min)
            val="${args[$((i+1))]:-25}"
            if [[ "$val" =~ ^[0-9]+$ ]] && (( val > 25 )); then
                val="25"
            fi
            new_args+=("$a" "$val")
            ((i+=2))
            continue
            ;;
        *)
            new_args+=("$a")
            ((i+=1))
            ;;
    esac
done

exec "$REAL_FFMPEG" "${new_args[@]}"
