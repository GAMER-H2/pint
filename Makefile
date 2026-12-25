# Homebrew's bin is already on your PATH and needs no sudo.
PREFIX ?= $(or $(shell brew --prefix 2>/dev/null),/usr/local)

pint: $(wildcard *.go) go.mod
	go build -trimpath -ldflags "-s -w" -o pint .

test:
	go vet ./... && go test ./...

install: pint
	install -d $(PREFIX)/bin
	install -m 755 pint $(PREFIX)/bin/pint

uninstall:
	rm -f $(PREFIX)/bin/pint

# dist/pint-macos.tar.gz, for Apple silicon and Intel.
release:
	rm -rf dist && mkdir dist
	for a in arm64 amd64; do CGO_ENABLED=0 GOOS=darwin GOARCH=$$a go build -trimpath -ldflags "-s -w" -o dist/pint-$$a . || exit 1; done
	lipo -create dist/pint-arm64 dist/pint-amd64 -output dist/pint
	codesign --force --sign - dist/pint
	tar --no-xattrs --uid 0 --gid 0 --uname root --gname wheel -czf dist/pint-macos.tar.gz -C dist pint -C .. LICENSE

.PHONY: release test install uninstall
