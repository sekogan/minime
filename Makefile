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
	@echo '1. Set these environment variables before tmux starts.'
	@echo '   The tmux hooks and the popup get the environment of the tmux server.'
	@echo '   MINIME_JIRA_URL         https://api.atlassian.com/ex/jira/<cloud ID>'
	@echo '   MINIME_JIRA_USER        the email of your Atlassian account'
	@echo '   MINIME_JIRA_TOKEN_PATH  a file with a scoped Jira API token. The scope "read:jira-work" is enough.'
	@echo '   Optional: MINIME_PROJECT_MASKS  the project masks, separated by ":". The default is "*.git". See README.md.'
	@echo '   Optional: MINIME_TICKET_SESSION_PROMPT_<N>  "name=text", the first message of a new session of a ticket. See README.md.'
	@echo '   minime keeps its data in $$XDG_DATA_HOME/minime, or in ~/.local/share/minime if XDG_DATA_HOME is unset.'
	@echo
	@echo '2. Add this line to ~/.tmux.conf:'
	@echo '   run-shell "$(PREFIX)/bin/mm tmux setup"'
	@echo
	@echo '3. Restart the tmux server. The prefix key and then "j" open the picker.'

.PHONY: uninstall
uninstall: check-prefix
	rm -f $(PREFIX)/bin/mm

.PHONY: clean
clean:
	rm -rf bin

.PHONY: dev-image
dev-image:
	podman build --no-cache --pull=always --tag $(DEV_IMAGE) - < Containerfile
	@echo 'Run "curb claude --rebuild" once to put curb on top of the new image.'
