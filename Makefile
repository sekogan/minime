DEV_IMAGE ?= localhost/minime-dev
PREFIX ?= $(HOME)/.local
TEST_TIMEOUT ?= 300s

export CGO_ENABLED := 0

BINARY := bin/mm

.PHONY: build
build:
	go build -trimpath -o $(BINARY) ./cmd/mm
	@if ! go version -m $(BINARY) | grep -q -E '^[[:space:]]+build[[:space:]]+CGO_ENABLED=0$$'; then \
		rm -f $(BINARY); \
		echo 'The build used cgo. "mm" must be a static binary. Build it with CGO_ENABLED=0.' >&2; \
		exit 1; \
	fi

.PHONY: test
test:
	go test -count=1 -timeout $(TEST_TIMEOUT) ./...

.PHONY: lint
lint:
	golangci-lint run ./...

.PHONY: install
install: build
	install -d $(PREFIX)/bin
	install -m 0755 $(BINARY) $(PREFIX)/bin/.mm.new
	mv -f $(PREFIX)/bin/.mm.new $(PREFIX)/bin/mm

.PHONY: uninstall
uninstall:
	rm -f $(PREFIX)/bin/mm

.PHONY: clean
clean:
	rm -rf bin

.PHONY: dev-image
dev-image:
	podman build --no-cache --pull=always --tag $(DEV_IMAGE) --file .config/Containerfile .config
	@echo 'Run "curb claude --rebuild" once to put curb on top of the new image.'
