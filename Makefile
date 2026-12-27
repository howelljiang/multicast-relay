.PHONY: build build-openwrt deploy-openwrt package test lint run clean

VERSION ?= 2.0.0
LDFLAGS := -s -w -X main.version=$(VERSION)
BINARY := multicast-relay
ROUTER ?= root@192.168.1.1

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/multicast-relay/

build-openwrt:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS) -extldflags '-static'" -trimpath -o $(BINARY) ./cmd/multicast-relay/

package:
	VERSION=$(VERSION) ./scripts/build-openwrt-packages.sh

deploy-openwrt: build-openwrt
	scp $(BINARY) $(ROUTER):/usr/bin/multicast-relay.new
	scp openwrt/files/usr/bin/multicast-relay-ffmpeg openwrt/files/usr/bin/multicast-relay-ffprobe $(ROUTER):/usr/bin/
	scp openwrt/files/etc/init.d/multicast-relay $(ROUTER):/etc/init.d/multicast-relay
	ssh $(ROUTER) "mkdir -p /etc/multicast-relay/providers/default /www/luci-static/resources/view/multicast-relay /usr/libexec/rpcd /usr/share/rpcd/acl.d /usr/share/luci/menu.d"
	scp openwrt/files/etc/multicast-relay/providers/default/provider.js openwrt/files/etc/multicast-relay/providers/default/metadata.json $(ROUTER):/etc/multicast-relay/providers/default/
	ssh $(ROUTER) "[ -f /etc/multicast-relay/providers/default/models.json ] || cat > /etc/multicast-relay/providers/default/models.json" < openwrt/files/etc/multicast-relay/providers/default/models.json
	scp openwrt/luci/applications/luci-app-multicast-relay/root/usr/libexec/rpcd/luci.multicast-relay $(ROUTER):/usr/libexec/rpcd/luci.multicast-relay
	scp openwrt/luci/applications/luci-app-multicast-relay/root/usr/share/rpcd/acl.d/luci-app-multicast-relay.json $(ROUTER):/usr/share/rpcd/acl.d/luci-app-multicast-relay.json
	scp openwrt/luci/applications/luci-app-multicast-relay/root/usr/share/luci/menu.d/luci-app-multicast-relay.json $(ROUTER):/usr/share/luci/menu.d/luci-app-multicast-relay.json
	scp openwrt/luci/applications/luci-app-multicast-relay/root/www/luci-static/resources/view/multicast-relay/*.js $(ROUTER):/www/luci-static/resources/view/multicast-relay/
	ssh $(ROUTER) "chown root:root /usr/share/rpcd/acl.d/luci-app-multicast-relay.json /usr/share/luci/menu.d/luci-app-multicast-relay.json /usr/libexec/rpcd/luci.multicast-relay /www/luci-static/resources/view/multicast-relay/*.js && chmod 0644 /usr/share/rpcd/acl.d/luci-app-multicast-relay.json /usr/share/luci/menu.d/luci-app-multicast-relay.json /www/luci-static/resources/view/multicast-relay/*.js && chmod +x /usr/bin/multicast-relay.new /usr/bin/multicast-relay-ffmpeg /usr/bin/multicast-relay-ffprobe /etc/init.d/multicast-relay /usr/libexec/rpcd/luci.multicast-relay && /etc/init.d/multicast-relay stop || true; mv /usr/bin/multicast-relay.new /usr/bin/multicast-relay && /etc/init.d/rpcd restart && /etc/init.d/multicast-relay start && rm -rf /tmp/luci-indexcache* /tmp/luci-modulecache"

test:
	go test ./...

lint:
	go vet ./...

run: build
	./$(BINARY) -config ./openwrt/files/etc/config/multicast-relay

clean:
	rm -rf $(BINARY) dist
