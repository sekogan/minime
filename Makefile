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

export PREFIX

.PHONY: check-prefix
check-prefix:
	@case "$$PREFIX" in ''|*[!A-Za-z0-9_./-]*) \
		echo "PREFIX \"$$PREFIX\" is empty or holds a character outside A-Z a-z 0-9 _ . / -. \"mm tmux setup\" accepts only such paths." >&2; \
		exit 1;; \
	esac

.PHONY: install
install: check-prefix build
	install -d $(PREFIX)/bin
	install -m 0755 $(BINARY) $(PREFIX)/bin/.mm.new
	mv -f $(PREFIX)/bin/.mm.new $(PREFIX)/bin/mm
	@echo
	@echo 'Next steps. Do them once.'
	@echo
	@echo '1. Run "$(PREFIX)/bin/mm config init". Then fill in the jira keys in the file that it prints.'
	@echo '   That file is $$XDG_CONFIG_HOME/minime/config.yaml, or ~/.config/minime/config.yaml if XDG_CONFIG_HOME is unset.'
	@echo '   minime keeps its data in $$XDG_DATA_HOME/minime, or in ~/.local/share/minime if XDG_DATA_HOME is unset.'
	@echo
	@echo '2. Add this line to ~/.tmux.conf:'
	@echo '   run-shell "$(PREFIX)/bin/mm tmux setup"'
	@echo
	@echo '3. Run "$(PREFIX)/bin/mm" in a terminal outside tmux. It opens the picker.'
	@echo '   The sessions run in the tmux server "minime". The key tmux.server in the config file changes the name.'
	@echo
	@echo '4. Optional. Fill in the watchers keys in the config file. Then run "$(PREFIX)/bin/mm watcher install".'
	@echo '   It installs a systemd user timer that adds new Jira tickets and starts sessions for them.'

.PHONY: uninstall
uninstall: check-prefix
	if $(PREFIX)/bin/mm --help 2>/dev/null | grep -q 'mm watcher uninstall'; then $(PREFIX)/bin/mm watcher uninstall; fi
	rm -f $(PREFIX)/bin/mm

.PHONY: clean
clean:
	rm -rf bin

.PHONY: dev-image
dev-image:
	podman build --no-cache --pull=always --tag $(DEV_IMAGE) - < Containerfile
	@echo 'Run "curb claude --rebuild" once to put curb on top of the new image.'
