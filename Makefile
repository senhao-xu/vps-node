BINARY_PANEL ?= panel
BINARY_AGENT ?= panel-agent
GO ?= go
VERSION ?= $(shell git describe --tags --always 2>/dev/null || date -u +%Y%m%d)
AGENT_LDFLAGS = -s -w -X main.agentVersion=$(VERSION)
PANEL_LDFLAGS = -s -w -X main.panelVersion=$(VERSION)
DOWNLOAD_BASE ?= https://github.com/senhao-xu/vps-node/releases/latest/download
PANEL_IMAGE ?= vps-node-panel:latest
AGENT_IMAGE ?= vps-node-agent:latest
DOCKER_PLATFORM ?=
AGENT_TAGS ?= with_quic,with_utls,with_wireguard,with_gvisor
UPDATE_LDFLAGS = -X vps-node/internal/agentupdate.publicKey=$(AGENT_UPDATE_PUBLIC_KEY)

.PHONY: all build agent panel ui build-embed test test-race vet test-integration release-agent agent-updates docker-panel docker-agent clean

all: build

build: vet test agent panel

agent:
	$(GO) build -tags $(AGENT_TAGS) -trimpath -ldflags "$(AGENT_LDFLAGS)" -o $(BINARY_AGENT) ./cmd/agent

panel:
	$(GO) build -trimpath -ldflags "$(PANEL_LDFLAGS)" -o $(BINARY_PANEL) ./cmd/panel

ui:
	cd web && npm ci && npm run build

build-embed: ui
	rm -rf internal/webui/dist
	cp -r web/dist internal/webui/dist
	$(GO) build -trimpath -tags embed_ui -ldflags "$(PANEL_LDFLAGS)" -o $(BINARY_PANEL) ./cmd/panel

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

test-integration:
	$(GO) test ./... -tags integration,$(AGENT_TAGS)

release-agent:
	set -e; for arch in amd64 arm64 386; do \
		mkdir -p dist/panel-agent-linux-$$arch; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -tags $(AGENT_TAGS) -trimpath -ldflags "$(AGENT_LDFLAGS)" \
			-o dist/panel-agent-linux-$$arch/panel-agent ./cmd/agent; \
		cp deploy/panel-agent.service deploy/install-agent.sh dist/panel-agent-linux-$$arch/; \
		tar -czf dist/panel-agent-$(VERSION)-linux-$$arch.tar.gz -C dist/panel-agent-linux-$$arch \
			panel-agent panel-agent.service install-agent.sh; \
	done
	(cd dist && sha256sum panel-agent-$(VERSION)-linux-*.tar.gz > SHA256SUMS)
	@echo "release tarballs in dist/ (set DOWNLOAD_BASE/VERSION when installing)"

agent-updates:
	@test -n "$(AGENT_UPDATE_PUBLIC_KEY)" || (echo 'Missing AGENT_UPDATE_PUBLIC_KEY' >&2; exit 1)
	mkdir -p dist
	$(GO) build -ldflags "$(UPDATE_LDFLAGS)" -o dist/sign-agent-update ./cmd/sign-agent-update
	set -e; for arch in amd64 arm64; do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -tags $(AGENT_TAGS) -trimpath -ldflags "$(AGENT_LDFLAGS) $(UPDATE_LDFLAGS)" \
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
