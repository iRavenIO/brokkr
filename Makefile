.PHONY: check test

check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "not formatted:"; echo "$$out"; exit 1; fi
	go vet ./...
	staticcheck ./...
	@out="$$(go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./bundle)"; \
	if [ "$$out" != github.com/iRavenIO/brokkr/bundle ]; then echo "bundle may import the standard library only:"; echo "$$out"; exit 1; fi

test:
	go test ./...
