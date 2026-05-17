.PHONY: build build-openwrt test lint run clean

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -s -w -X main.version=$(VERSION)
BINARY := multicast-relay

build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/multicast-relay/

build-openwrt:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -trimpath -o $(BINARY) ./cmd/multicast-relay/

test:
	go test ./...

lint:
	go vet ./...

run: build
	./$(BINARY) -config ./openwrt/files/etc/config/multicast-relay

clean:
	rm -f $(BINARY)
