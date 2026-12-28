.PHONY: build check test itest openapi

VERSION ?= 0.0.0

build:
	go build ./...
	go build -ldflags "-X github.com/iRavenIO/odin/pkg/version.Release=$(VERSION)" -o bin/brokkr ./cmd/brokkr

check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "not formatted:"; echo "$$out"; exit 1; fi
	go vet ./...
	go vet -tags=integration ./...
	staticcheck ./...
	staticcheck -tags=integration ./...
	@out="$$(go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./bundle)"; \
	if [ "$$out" != github.com/iRavenIO/brokkr/bundle ]; then echo "bundle may import the standard library only:"; echo "$$out"; exit 1; fi

test:
	go test ./...

itest:
	go test -v -timeout 30m -tags=integration ./internal/app

openapi:
	go test -run OpenAPI ./...
