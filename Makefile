BINARY_PANEL ?= panel
BINARY_AGENT ?= panel-agent
GO ?= go
VERSION ?= $(shell git describe --tags --always 2>/dev/null || date -u +%Y%m%d)
AGENT_LDFLAGS = -s -w -X main.agentVersion=$(VERSION) $(AGENT_DIGEST_LDFLAGS)
PANEL_LDFLAGS = -s -w -X main.panelVersion=$(VERSION) $(PANEL_DIGEST_LDFLAGS)
DOWNLOAD_BASE ?= https://github.com/senhao-xu/vps-node/releases/latest/download
PANEL_IMAGE ?= vps-node-panel:latest
AGENT_IMAGE ?= vps-node-agent:latest
DOCKER_PLATFORM ?=
AGENT_TAGS ?= with_quic,with_utls,with_wireguard,with_gvisor,with_naive_outbound,with_musl,netgo,osusergo
UPDATE_LDFLAGS = -X vps-node/internal/agentupdate.publicKey=$(AGENT_UPDATE_PUBLIC_KEY)
# AGENT_DIGEST identifies the Agent code (deploy/agent-digest.sh). Both
# binaries embed it so the panel can tell whether an Agent runs the Agent code
# of this build without comparing version strings. It is evaluated lazily
# and only where a recipe uses it; an empty value (no toolchain, no modules)
# leaves the comparison on the build versions.
AGENT_DIGEST = $(shell GO="$(GO)" sh deploy/agent-digest.sh 2>/dev/null)
AGENT_DIGEST_LDFLAGS = -X main.agentDigest=$(AGENT_DIGEST)
PANEL_DIGEST_LDFLAGS = -X main.panelAgentDigest=$(AGENT_DIGEST)
AGENT_RELEASE_ARCHES ?= amd64 arm64 386
PANEL_RELEASE_ARCHES ?= amd64 arm64

.PHONY: all build agent panel ui embed-assets build-embed test test-race vet test-integration require-agent-digest release release-agent release-panel agent-updates docker-panel docker-agent clean

all: build

build: vet test agent panel

agent:
	GO="$(GO)" sh deploy/agent-go.sh $(GO) build -tags $(AGENT_TAGS) -trimpath -ldflags "$(AGENT_LDFLAGS)" -o $(BINARY_AGENT) ./cmd/agent

panel:
	$(GO) build -trimpath -ldflags "$(PANEL_LDFLAGS)" -o $(BINARY_PANEL) ./cmd/panel

ui:
	cd web && npm ci && npm run build

# embed-assets refreshes the UI copy compiled into panel builds tagged embed_ui.
embed-assets: ui
	rm -rf internal/webui/dist
	cp -r web/dist internal/webui/dist

build-embed: embed-assets
	$(GO) build -trimpath -tags embed_ui -ldflags "$(PANEL_LDFLAGS)" -o $(BINARY_PANEL) ./cmd/panel

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

test-integration:
	GO="$(GO)" sh deploy/agent-go.sh $(GO) test ./... -tags integration,$(AGENT_TAGS)

# Release builds must carry the Agent code digest; a failed digest would
# silently fall back to comparing version strings on every installed Agent.
require-agent-digest:
	@test -n "$(AGENT_DIGEST)" || { echo 'deploy/agent-digest.sh returned no digest' >&2; exit 1; }

# Linux release archives. VERSION is the tag without its "v" (e.g. 1.2.3):
#   dist/panel-agent-$(VERSION)-linux-{amd64,arm64,386}.tar.gz
#   dist/panel-$(VERSION)-linux-{amd64,arm64}.tar.gz
# plus the standalone installers and a SHA256SUMS covering every archive.
release: require-agent-digest release-agent release-panel
	cp deploy/install-agent.sh deploy/install-panel.sh dist/
	set -e; cd dist; sha256sum panel-*.tar.gz > SHA256SUMS

release-agent:
	rm -f dist/panel-agent-[0-9]*.tar.gz
	set -e; for arch in $(AGENT_RELEASE_ARCHES); do \
		mkdir -p dist/panel-agent-linux-$$arch; \
		GOARCH=$$arch GO="$(GO)" sh deploy/agent-go.sh $(GO) build -tags $(AGENT_TAGS) -trimpath -ldflags "$(AGENT_LDFLAGS) $(if $(AGENT_UPDATE_PUBLIC_KEY),$(UPDATE_LDFLAGS))" \
			-o dist/panel-agent-linux-$$arch/panel-agent ./cmd/agent; \
		cp deploy/panel-agent.service deploy/install-agent.sh dist/panel-agent-linux-$$arch/; \
		tar -czf dist/panel-agent-$(VERSION)-linux-$$arch.tar.gz -C dist/panel-agent-linux-$$arch \
			panel-agent panel-agent.service install-agent.sh; \
	done
	(cd dist && sha256sum panel-agent-$(VERSION)-linux-*.tar.gz > SHA256SUMS)
	@echo "release tarballs in dist/ (set DOWNLOAD_BASE/VERSION when installing)"

# The panel archive embeds the web UI, so it always rebuilds web/dist first.
release-panel: embed-assets
	rm -f dist/panel-[0-9]*.tar.gz
	set -e; for arch in $(PANEL_RELEASE_ARCHES); do \
		mkdir -p dist/panel-linux-$$arch; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -tags embed_ui -trimpath -ldflags "$(PANEL_LDFLAGS) $(if $(AGENT_UPDATE_PUBLIC_KEY),$(UPDATE_LDFLAGS))" \
			-o dist/panel-linux-$$arch/panel ./cmd/panel; \
		cp deploy/panel.service deploy/panel.example.yaml deploy/install-panel.sh dist/panel-linux-$$arch/; \
		tar -czf dist/panel-$(VERSION)-linux-$$arch.tar.gz -C dist/panel-linux-$$arch \
			panel panel.service panel.example.yaml install-panel.sh; \
	done

agent-updates: require-agent-digest
	@test -n "$(AGENT_UPDATE_PUBLIC_KEY)" || (echo 'Missing AGENT_UPDATE_PUBLIC_KEY' >&2; exit 1)
	mkdir -p dist
	$(GO) build -ldflags "$(UPDATE_LDFLAGS)" -o dist/sign-agent-update ./cmd/sign-agent-update
	set -e; for arch in amd64 arm64; do \
		GOARCH=$$arch GO="$(GO)" sh deploy/agent-go.sh $(GO) build -tags $(AGENT_TAGS) -trimpath -ldflags "$(AGENT_LDFLAGS) $(UPDATE_LDFLAGS)" \
			-o dist/update-$$arch ./cmd/agent; \
		dist/sign-agent-update "$(VERSION)" $$arch dist/update-$$arch deploy/agent-updates/$$arch; \
	done

docker-panel:
	docker build $(if $(strip $(DOCKER_PLATFORM)),--platform $(strip $(DOCKER_PLATFORM)) )-f deploy/Dockerfile.panel \
		--build-arg APP_VERSION=$$(git rev-parse --short HEAD 2>/dev/null || echo dev) \
		-t $(PANEL_IMAGE) .

docker-agent:
	docker build $(if $(strip $(DOCKER_PLATFORM)),--platform $(strip $(DOCKER_PLATFORM)) )-f deploy/Dockerfile.agent \
		--build-arg APP_VERSION=$$(git describe --tags --always 2>/dev/null || echo dev) \
		-t $(AGENT_IMAGE) .

clean:
	rm -rf dist $(BINARY_PANEL) $(BINARY_AGENT)
	rm -f deploy/agent-updates/*.gz deploy/agent-updates/*.json
