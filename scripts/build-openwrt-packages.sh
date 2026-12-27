#!/usr/bin/env bash
# Build standard OpenWrt .ipk packages and universal OpenWrt (opkg/apk) install bundles.
# Outputs into ./dist/:
#   - multicast-relay_<ver>_x86_64.ipk
#   - multicast-relay_<ver>_aarch64_generic.ipk
#   - luci-app-multicast-relay_<ver>_all.ipk
#   - multicast-relay-openwrt-<ver>-x86_64.tar.gz   (includes LuCI + install.sh, works on OpenWrt 25.12 apk too)
#   - multicast-relay-openwrt-<ver>-aarch64.tar.gz
#   - SHA256SUMS

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION="${VERSION:-2.0.0}"
RELEASE="${RELEASE:-1}"
FULL_VER="${VERSION}-${RELEASE}"
DIST_DIR="${ROOT_DIR}/dist"
WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT

mkdir -p "$DIST_DIR"

make_ipk() {
    local pkg_name="$1"
    local pkg_arch="$2"
    local data_dir="$3"
    local ctrl_dir="$4"
    local out_ipk="${DIST_DIR}/${pkg_name}_${FULL_VER}_${pkg_arch}.ipk"

    local stage="${WORK_DIR}/ipk_${pkg_name}_${pkg_arch}"
    mkdir -p "$stage"
    printf '2.0\n' > "${stage}/debian-binary"

    local installed_size
    installed_size=$(du -sk "$data_dir" | awk '{print $1}')
    sed -i "s|@@INSTALLED_SIZE@@|${installed_size}|g" "${ctrl_dir}/control"

    (cd "$ctrl_dir" && tar --numeric-owner --owner=0 --group=0 -czf "${stage}/control.tar.gz" .)
    (cd "$data_dir" && tar --numeric-owner --owner=0 --group=0 -czf "${stage}/data.tar.gz" .)
    (cd "$stage" && tar --numeric-owner --owner=0 --group=0 -czf "$out_ipk" ./debian-binary ./control.tar.gz ./data.tar.gz)
    echo "Built: ${out_ipk}"
}

build_core_arch() {
    local goarch="$1"
    local owrt_arch="$2"
    local tar_arch="$3"

    echo "==> Compiling multicast-relay for linux/${goarch} (${owrt_arch})..."
    local bin_path="${WORK_DIR}/multicast-relay-${goarch}"
    (
        cd "$ROOT_DIR"
        CGO_ENABLED=0 GOOS=linux GOARCH="$goarch" go build \
            -ldflags "-s -w -X main.version=${VERSION} -extldflags '-static'" \
            -trimpath \
            -o "$bin_path" \
            ./cmd/multicast-relay/
    )

    local data="${WORK_DIR}/data_${owrt_arch}"
    local ctrl="${WORK_DIR}/ctrl_${owrt_arch}"
    mkdir -p \
        "${data}/usr/bin" \
        "${data}/etc/init.d" \
        "${data}/etc/config" \
        "${data}/etc/uci-defaults" \
        "${data}/etc/multicast-relay/providers/default" \
        "$ctrl"

    install -m 0755 "$bin_path" "${data}/usr/bin/multicast-relay"
    install -m 0755 "${ROOT_DIR}/openwrt/files/usr/bin/multicast-relay-ffmpeg" "${data}/usr/bin/multicast-relay-ffmpeg"
    install -m 0755 "${ROOT_DIR}/openwrt/files/usr/bin/multicast-relay-ffprobe" "${data}/usr/bin/multicast-relay-ffprobe"
    install -m 0755 "${ROOT_DIR}/openwrt/files/etc/init.d/multicast-relay" "${data}/etc/init.d/multicast-relay"
    install -m 0644 "${ROOT_DIR}/openwrt/files/etc/config/multicast-relay" "${data}/etc/config/multicast-relay"
    install -m 0755 "${ROOT_DIR}/openwrt/files/etc/uci-defaults/99-multicast-relay" "${data}/etc/uci-defaults/99-multicast-relay"
    install -m 0644 "${ROOT_DIR}/openwrt/files/etc/multicast-relay/providers/default/provider.js" "${data}/etc/multicast-relay/providers/default/provider.js"
    install -m 0644 "${ROOT_DIR}/openwrt/files/etc/multicast-relay/providers/default/models.json" "${data}/etc/multicast-relay/providers/default/models.json"
    install -m 0644 "${ROOT_DIR}/openwrt/files/etc/multicast-relay/providers/default/metadata.json" "${data}/etc/multicast-relay/providers/default/metadata.json"

    cat > "${ctrl}/control" <<EOF
Package: multicast-relay
Version: ${FULL_VER}
Depends: libc, tcpdump
Section: multimedia
Architecture: ${owrt_arch}
Installed-Size: @@INSTALLED_SIZE@@
Maintainer: howelljiang
License: MIT
Description: All-in-one OpenWrt IPTV multicast relay, built-in IGMP proxy, passive STB token sniffer, EPG/replay proxy, and native VAAPI hardware transcoder.
EOF

    cat > "${ctrl}/conffiles" <<EOF
/etc/config/multicast-relay
/etc/multicast-relay/providers/default/models.json
EOF

    cat > "${ctrl}/postinst" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT}" ] && exit 0
[ -x /etc/uci-defaults/99-multicast-relay ] && /etc/uci-defaults/99-multicast-relay && rm -f /etc/uci-defaults/99-multicast-relay
/etc/init.d/multicast-relay enable
/etc/init.d/multicast-relay restart >/dev/null 2>&1 || true
exit 0
EOF
    chmod 0755 "${ctrl}/postinst"

    cat > "${ctrl}/prerm" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT}" ] && exit 0
/etc/init.d/multicast-relay stop >/dev/null 2>&1 || true
/etc/init.d/multicast-relay disable >/dev/null 2>&1 || true
exit 0
EOF
    chmod 0755 "${ctrl}/prerm"

    make_ipk "multicast-relay" "$owrt_arch" "$data" "$ctrl"

    # Also build an all-in-one universal OpenWrt tarball (works on OpenWrt 25.12 apk & older opkg).
    local bundle="${WORK_DIR}/bundle_${tar_arch}/multicast-relay-openwrt-${VERSION}-${tar_arch}"
    mkdir -p "${bundle}/rootfs"
    cp -a "${data}/." "${bundle}/rootfs/"
    cp -a "${ROOT_DIR}/openwrt/luci/applications/luci-app-multicast-relay/root/." "${bundle}/rootfs/"
    cat > "${bundle}/install.sh" <<'EOF'
#!/bin/sh
set -eu
DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
echo "Installing multicast-relay + LuCI UI..."
# Preserve existing user config & credentials on upgrade
if [ -f /etc/config/multicast-relay ]; then
    cp -a /etc/config/multicast-relay /etc/config/multicast-relay.bak
fi
if [ -f /etc/multicast-relay/providers/default/models.json ]; then
    cp -a /etc/multicast-relay/providers/default/models.json /tmp/multicast-relay-models.json.keep
fi

/etc/init.d/multicast-relay stop 2>/dev/null || true
cp -a "${DIR}/rootfs/." /

if [ -f /etc/config/multicast-relay.bak ]; then
    mv /etc/config/multicast-relay.bak /etc/config/multicast-relay
    echo "Preserved existing /etc/config/multicast-relay"
fi
if [ -f /tmp/multicast-relay-models.json.keep ]; then
    mv /tmp/multicast-relay-models.json.keep /etc/multicast-relay/providers/default/models.json
    echo "Preserved existing /etc/multicast-relay/providers/default/models.json"
fi

chown root:root /usr/share/rpcd/acl.d/luci-app-multicast-relay.json /usr/share/luci/menu.d/luci-app-multicast-relay.json /usr/libexec/rpcd/luci.multicast-relay /www/luci-static/resources/view/multicast-relay/*.js
chmod 0644 /usr/share/rpcd/acl.d/luci-app-multicast-relay.json /usr/share/luci/menu.d/luci-app-multicast-relay.json /www/luci-static/resources/view/multicast-relay/*.js
chmod 0755 /usr/bin/multicast-relay /usr/bin/multicast-relay-ffmpeg /usr/bin/multicast-relay-ffprobe /etc/init.d/multicast-relay /usr/libexec/rpcd/luci.multicast-relay

[ -x /etc/uci-defaults/99-multicast-relay ] && /etc/uci-defaults/99-multicast-relay && rm -f /etc/uci-defaults/99-multicast-relay
/etc/init.d/multicast-relay enable
/etc/init.d/rpcd restart 2>/dev/null || true
/etc/init.d/multicast-relay start
rm -rf /tmp/luci-indexcache* /tmp/luci-modulecache
echo "Done! Open LuCI -> Services -> IPTV Multicast Relay."
EOF
    chmod 0755 "${bundle}/install.sh"
    local out_tar="${DIST_DIR}/multicast-relay-openwrt-${VERSION}-${tar_arch}.tar.gz"
    (cd "${WORK_DIR}/bundle_${tar_arch}" && tar --numeric-owner --owner=0 --group=0 -czf "$out_tar" "multicast-relay-openwrt-${VERSION}-${tar_arch}")
    echo "Built: ${out_tar}"
}

build_luci_ipk() {
    local data="${WORK_DIR}/data_luci"
    local ctrl="${WORK_DIR}/ctrl_luci"
    mkdir -p "$data" "$ctrl"
    cp -a "${ROOT_DIR}/openwrt/luci/applications/luci-app-multicast-relay/root/." "${data}/"
    chmod 0644 "${data}/usr/share/rpcd/acl.d/luci-app-multicast-relay.json" \
               "${data}/usr/share/luci/menu.d/luci-app-multicast-relay.json" \
               "${data}/www/luci-static/resources/view/multicast-relay/"*.js
    chmod 0755 "${data}/usr/libexec/rpcd/luci.multicast-relay"

    cat > "${ctrl}/control" <<EOF
Package: luci-app-multicast-relay
Version: ${FULL_VER}
Depends: libc, luci-base, multicast-relay
Section: luci
Architecture: all
Installed-Size: @@INSTALLED_SIZE@@
Maintainer: howelljiang
License: MIT
Description: LuCI web interface for IPTV Multicast Relay (status, channels, EPG guide, replay, STB sniffer, settings).
EOF

    cat > "${ctrl}/postinst" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT}" ] && exit 0
rm -rf /tmp/luci-indexcache* /tmp/luci-modulecache
[ -x /etc/init.d/rpcd ] && /etc/init.d/rpcd restart >/dev/null 2>&1 || true
exit 0
EOF
    chmod 0755 "${ctrl}/postinst"

    cat > "${ctrl}/prerm" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT}" ] && exit 0
rm -rf /tmp/luci-indexcache* /tmp/luci-modulecache
exit 0
EOF
    chmod 0755 "${ctrl}/prerm"

    make_ipk "luci-app-multicast-relay" "all" "$data" "$ctrl"
}

build_core_arch "amd64" "x86_64" "x86_64"
build_core_arch "arm64" "aarch64_generic" "aarch64"
build_luci_ipk

(cd "$DIST_DIR" && sha256sum *.ipk *.tar.gz > SHA256SUMS)
echo "==> All packages built in ${DIST_DIR}:"
ls -lh "$DIST_DIR"
