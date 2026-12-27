include $(TOPDIR)/rules.mk

PKG_NAME:=multicast-relay
PKG_VERSION:=2.0.0
PKG_RELEASE:=1

PKG_SOURCE_PROTO:=git
PKG_SOURCE_URL:=https://github.com/howelljiang/multicast-relay.git
PKG_SOURCE_VERSION:=v$(PKG_VERSION)
PKG_MIRROR_HASH:=skip

PKG_LICENSE:=MIT
PKG_MAINTAINER:=howelljiang

PKG_BUILD_DEPENDS:=golang/host
PKG_BUILD_PARALLEL:=1

include $(INCLUDE_DIR)/package.mk
include ../../lang/golang/golang-package.mk

GO_PKG:=multicast-relay
GO_PKG_BUILD_PKG:=./cmd/multicast-relay/
CGO_ENABLED:=0
GO_PKG_LDFLAGS:=-s -w
GO_PKG_LDFLAGS_X:=main.version=$(PKG_VERSION)

define Package/multicast-relay
  SECTION:=multimedia
  CATEGORY:=Multimedia
  TITLE:=IPTV Multicast Relay, STB IGMP Proxy & Native Hardware Transcoder
  URL:=https://github.com/howelljiang/multicast-relay
  DEPENDS:=+tcpdump $(GO_ARCH_DEPENDS)
endef

define Package/multicast-relay/description
  All-in-one OpenWrt IPTV plugin:
  - Native Linux kernel IGMPv1/v2/v3 proxy for official STB coexistence
  - Passive TCP-reassembling STB HTTP sniffer with automatic credential extraction
  - Pluggable Provider JS runtime for live channels, XMLTV EPG, and 7-day replay/catchup proxy
  - Native Intel VAAPI/QSV hardware decode & transcode (zero Docker) with smart 4K HEVC passthrough
  - Jellyfin M3U + XMLTV + STRM replay library & VLC playlist support
endef

define Package/multicast-relay/conffiles
/etc/config/multicast-relay
/etc/multicast-relay/providers/default/models.json
endef

define Build/Compile
	$(call GoPackage/Build/Compile)
endef

define Package/multicast-relay/install
	$(INSTALL_DIR) $(1)/usr/bin
	$(INSTALL_BIN) $(GO_PKG_BUILD_DIR)/bin/multicast-relay $(1)/usr/bin/
	$(INSTALL_BIN) ./files/usr/bin/multicast-relay-ffmpeg $(1)/usr/bin/
	$(INSTALL_BIN) ./files/usr/bin/multicast-relay-ffprobe $(1)/usr/bin/

	$(INSTALL_DIR) $(1)/etc/init.d
	$(INSTALL_BIN) ./files/etc/init.d/multicast-relay $(1)/etc/init.d/

	$(INSTALL_DIR) $(1)/etc/config
	$(INSTALL_CONF) ./files/etc/config/multicast-relay $(1)/etc/config/

	$(INSTALL_DIR) $(1)/etc/uci-defaults
	$(INSTALL_BIN) ./files/etc/uci-defaults/99-multicast-relay $(1)/etc/uci-defaults/

	$(INSTALL_DIR) $(1)/etc/multicast-relay/providers/default
	$(INSTALL_DATA) ./files/etc/multicast-relay/providers/default/provider.js $(1)/etc/multicast-relay/providers/default/
	$(INSTALL_DATA) ./files/etc/multicast-relay/providers/default/models.json $(1)/etc/multicast-relay/providers/default/
	$(INSTALL_DATA) ./files/etc/multicast-relay/providers/default/metadata.json $(1)/etc/multicast-relay/providers/default/
endef

$(eval $(call GoBinPackage,multicast-relay))
$(eval $(call BuildPackage,multicast-relay))
