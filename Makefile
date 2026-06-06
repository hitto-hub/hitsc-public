GO ?= go
INSTALL ?= install

BINARY ?= hitsc
PKG ?= ./cmd/hitsc

PREFIX ?= /usr/local
BINDIR ?= $(PREFIX)/bin
USER_BINDIR ?= $(HOME)/.local/bin

.PHONY: help build test script-syntax check install install-worker install-user install-completion clean

help:
	@printf '%s\n' 'HITSC make targets:'
	@printf '%s\n' '  make build                    build ./hitsc'
	@printf '%s\n' '  make test                     run go tests'
	@printf '%s\n' '  make script-syntax            run bash syntax checks for tools/*.sh'
	@printf '%s\n' '  make check                    run tests, script syntax, and diff whitespace check'
	@printf '%s\n' '  sudo make install             install hitsc to $(BINDIR)'
	@printf '%s\n' '  sudo make install-worker      install hitsc to /usr/bin for HITSC worker sudo usage'
	@printf '%s\n' '  make install-user             install hitsc to $(USER_BINDIR)'
	@printf '%s\n' '  make install-completion       install bash completion block'
	@printf '%s\n' '  make clean                    remove local build artifacts'
	@printf '%s\n' ''
	@printf '%s\n' 'Examples:'
	@printf '%s\n' '  sudo make install PREFIX=/usr'
	@printf '%s\n' '  make install-user install-completion'

build:
	$(GO) build -o $(BINARY) $(PKG)

test:
	$(GO) test ./...

script-syntax:
	@find tools -type f -name '*.sh' -print | sort | while IFS= read -r script; do \
		printf 'bash -n %s\n' "$$script"; \
		bash -n "$$script" || exit $$?; \
	done

check: test script-syntax
	git diff --check

install: build
	$(INSTALL) -d -m 0755 "$(DESTDIR)$(BINDIR)"
	$(INSTALL) -m 0755 "$(BINARY)" "$(DESTDIR)$(BINDIR)/hitsc"

install-worker:
	$(MAKE) install PREFIX=/usr

install-user: build
	$(INSTALL) -d -m 0755 "$(USER_BINDIR)"
	$(INSTALL) -m 0755 "$(BINARY)" "$(USER_BINDIR)/hitsc"

install-completion:
	tools/install-completion.sh

clean:
	rm -f "$(BINARY)" coverage.out
