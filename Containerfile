FROM registry.fedoraproject.org/fedora:latest

ARG GOLANGCI_LINT_VERSION=v2.16.0

RUN dnf install -y \
        fzf \
        git \
        golang \
        jq \
        make \
        tmux \
    && dnf clean all

RUN GOBIN=/usr/local/bin GOCACHE=/tmp/go-cache GOMODCACHE=/tmp/go-mod \
        go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GOLANGCI_LINT_VERSION} \
    && chmod -R u+w /tmp/go-mod \
    && rm -rf /tmp/go-cache /tmp/go-mod
