VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST    := dist

.PHONY: all test build windows macos linux sdcpp-macos package clean

all: test build

test:
	go vet ./...
	go test -race ./...

# Binary for this machine.
build:
	go build -ldflags "$(LDFLAGS)" -o $(DIST)/dreambridge ./cmd/dreambridge

# Cross-compiled binaries. Pure Go (CGO_ENABLED=0), so no extra toolchain.
windows:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(DIST)/windows-amd64/dreambridge.exe ./cmd/dreambridge

macos:
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o $(DIST)/darwin-arm64/dreambridge ./cmd/dreambridge

linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(DIST)/linux-amd64/dreambridge ./cmd/dreambridge

# stable-diffusion.cpp with Metal, into third_party/ (needs cmake; ninja optional).
sdcpp-macos:
	./scripts/build-sdcpp-macos.sh

clean:
	rm -rf $(DIST)

# Ready-to-run zips for Windows and macOS into dist/packages (see scripts/package.sh).
package:
	VERSION=$(VERSION) ./scripts/package.sh
