BINARY := factory-brain
PKG := github.com/timholm/factory-brain
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -ldflags "-s -w -X main.version=$(VERSION)"

.PHONY: build test clean install lint

build:
	go build $(LDFLAGS) -o $(BINARY) .

test:
	go test ./... -v -count=1

clean:
	rm -f $(BINARY)
	go clean -testcache

install: build
	cp $(BINARY) /usr/local/bin/

lint:
	go vet ./...

docker:
	docker build -t $(BINARY):$(VERSION) .
