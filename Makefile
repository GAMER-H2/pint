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

.PHONY: test install uninstall
