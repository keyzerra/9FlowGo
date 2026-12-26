# 9FlowGo build. The dashboard is the original 9router UI (web-ui/, Next.js),
# exported as static files and embedded in the binary.

WEBUI_EMBED := internal/adapter/inbound/http/webui
VERSION := $(shell sed -n 's/^  "version": "\(.*\)",$$/\1/p' web-ui/package.json)

.PHONY: build webui webui-clean dev-ui test

build: webui
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o 9flow-go ./cmd/9flow-go

# Build web-ui and copy its export into the embed folder.
webui:
	cd web-ui && npm ci --no-audit --no-fund && npm run build
	find $(WEBUI_EMBED) -mindepth 1 ! -name README.md -exec rm -rf {} +
	cp -R web-ui/out/. $(WEBUI_EMBED)/

# Back to the placeholder: the binary then serves only a "not built" notice at /.
webui-clean:
	find $(WEBUI_EMBED) -mindepth 1 ! -name README.md -exec rm -rf {} +

# UI development: run Go (go run ./cmd/9flow-go) in another terminal, then open
# http://localhost:20127. /api and /v1 are proxied to GO_API_URL (default :20128).
dev-ui:
	cd web-ui && npm run dev

test:
	go test ./...
