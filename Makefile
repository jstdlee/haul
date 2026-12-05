BIN := haul
VERSION ?= dev

.PHONY: build test vet release-tag
build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.Version=$(VERSION)" -o $(BIN) ./cmd/haul

test:
	go vet ./...
	go test ./...

# Push a tag to trigger the GitHub Actions release (multi-arch builds + release assets).
release-tag:
	@test -n "$(V)" || (echo "usage: make release-tag V=v0.1.2"; exit 1)
	git tag -f $(V) -m "Haul $(V)" && git push origin $(V)
