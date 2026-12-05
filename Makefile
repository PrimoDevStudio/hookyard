VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo dev)

.PHONY: build web test run clean

build: web
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/hookyard ./cmd/hookyard

web:
	cd dashboard && npm ci && npm run build

test:
	go test -race ./...

run: build
	HOOKYARD_TOKEN=dev ./bin/hookyard serve

clean:
	rm -rf bin dashboard/.output dashboard/.nuxt
	find web/dist -mindepth 1 ! -name .gitkeep -delete
