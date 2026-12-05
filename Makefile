MODULE := github.com/slashformotion/mktik-bkp

BINARY := mktik-bkp
DESTDIR ?=
PREFIX ?= /usr/local
BIN_DIR := $(DESTDIR)$(PREFIX)/bin
CONFIG_DIR := $(DESTDIR)/etc/mktik-bkp
LIB_DIR := $(DESTDIR)/var/lib/mktik-bkp

.PHONY: build test vet fmt install uninstall

build:
	go build -trimpath -ldflags="-s -w" -o $(BINARY) ./cmd/mktik-bkp

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

install: build
	install -Dm755 $(BINARY) $(BIN_DIR)/$(BINARY)
	install -d $(CONFIG_DIR) $(CONFIG_DIR)/keys $(LIB_DIR)
	[ -f $(CONFIG_DIR)/mktik-bkp.toml ] || \
		install -m644 packaging/mktik-bkp.toml $(CONFIG_DIR)/mktik-bkp.toml
	install -Dm644 -t $(DESTDIR)$(PREFIX)/share/man/man1 docs/mktik-bkp.1
	install -Dm644 -t $(DESTDIR)$(PREFIX)/share/man/man5 docs/mktik-bkp.toml.5
	@echo "systemd units are in packaging/ - copy them to /etc/systemd/system/ and run:"
	@echo "  systemctl daemon-reload && systemctl enable --now mktik-bkp.timer"

uninstall:
	rm -f $(BIN_DIR)/$(BINARY)
