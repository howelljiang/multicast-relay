include $(TOPDIR)/rules.mk

PKG_NAME:=multicast-relay
PKG_VERSION:=1.0.0
PKG_RELEASE:=1

PKG_SOURCE_PROTO:=git
PKG_SOURCE_URL:=https://github.com/example/multicast-relay.git
PKG_SOURCE_VERSION:=v$(PKG_VERSION)
PKG_MIRROR_HASH:=skip

PKG_LICENSE:=MIT
PKG_MAINTAINER:=Your Name <you@example.com>

PKG_BUILD_DEPENDS:=golang/host
PKG_BUILD_PARALLEL:=1

include $(INCLUDE_DIR)/package.mk
include ../../lang/golang/golang-package.mk

GO_PKG:=multicast-relay
GO_PKG_BUILD_PKG:=./cmd/multicast-relay/
CGO_ENABLED:=1
GO_PKG_LDFLAGS:=-s -w
GO_PKG_LDFLAGS_X:=$(GO_PKG)/cmd/multicast-relay.version=$(PKG_VERSION)

define Package/multicast-relay
  SECTION:=multimedia
  CATEGORY:=Multimedia
  TITLE:=IPTV Multicast to Unicast Relay
  URL:=https://github.com/example/multicast-relay
  DEPENDS:=+libc +libpcap $(GO_ARCH_DEPENDS)
endef

define Package/multicast-relay/description
  Low-latency IPTV multicast-to-unicast relay.
  Directly ingests UDP/RTP multicast MPEG-TS and serves:
  - WebSocket + fMP4 for sub-second MSE playback in browsers
  - LL-HLS for Safari/iOS/VLC fallback
  - M3U playlist from optional UCI channel mappings
  - Embedded web player with H.264/H.265 support

  Replaces udpxy + threadfin + jellyfin with a single efficient binary.
endef

define Build/Compile
	$(call GoPackage/Build/Compile)
endef

define Package/multicast-relay/install
	$(INSTALL_DIR) $(1)/usr/bin
	$(INSTALL_BIN) $(GO_PKG_BUILD_DIR)/bin/multicast-relay $(1)/usr/bin/

	$(INSTALL_DIR) $(1)/etc/init.d
	$(INSTALL_BIN) ./files/etc/init.d/multicast-relay $(1)/etc/init.d/

	$(INSTALL_DIR) $(1)/etc/config
	$(INSTALL_CONF) ./files/etc/config/multicast-relay $(1)/etc/config/

	$(INSTALL_DIR) $(1)/etc/uci-defaults
	$(INSTALL_BIN) ./files/etc/uci-defaults/99-multicast-relay $(1)/etc/uci-defaults/

	$(INSTALL_DIR) $(1)/usr/share/multicast-relay
	$(INSTALL_BIN) ../getChannelsList.sh $(1)/usr/share/multicast-relay/
	$(INSTALL_BIN) ../getPlaybillsByChannelId.sh $(1)/usr/share/multicast-relay/
endef

$(eval $(call GoBinPackage,multicast-relay))
$(eval $(call BuildPackage,multicast-relay))
