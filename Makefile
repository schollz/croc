BINARY := croc
WEB_BINARY := croc-web
UPDATE_BINARY := croc-update
LINUX_ARCH ?= amd64
AIR_VERSION := v1.65.1
BUILD_FLAGS := -buildvcs=false -trimpath -tags netgo,osusergo
LDFLAGS := -s -w -buildid=
STORE_DIR ?= ./tmp/store
STORE_DOWNLOADS ?= 100
TEST_WEB_URL ?= http://localhost:9014
TEST_FILE ?= README.md
TEST_OUT_DIR ?= ./tmp/receive-test

.PHONY: build build-linux web-assets build-web serve check-test-server send-test receive-test

build:
	CGO_ENABLED=0 go build $(BUILD_FLAGS) -ldflags="$(LDFLAGS)" -o $(BINARY) .
	CGO_ENABLED=0 go build $(BUILD_FLAGS) -ldflags="$(LDFLAGS)" -o $(UPDATE_BINARY) ./cmd/croc-update

# Override LINUX_ARCH to build for another Linux architecture (e.g. arm64).
build-linux:
	GOOS=linux GOARCH=$(LINUX_ARCH) $(MAKE) build

web/node_modules/.package-lock.json: web/package.json web/package-lock.json
	cd web && npm ci --no-audit --no-fund

web-assets: web/node_modules/.package-lock.json
	cd web && npm run embed

build-web: web-assets
	CGO_ENABLED=0 go build $(BUILD_FLAGS) -ldflags="$(LDFLAGS)" -o $(WEB_BINARY) ./cmd/croc-web

serve:
	go run github.com/air-verse/air@$(AIR_VERSION) -c .air.toml -- --bind 0.0.0.0:9014 --store-dir "$(STORE_DIR)" --store-downloads "$(STORE_DOWNLOADS)"

check-test-server:
	@curl --fail --silent --show-error --max-time 5 "$(TEST_WEB_URL)/healthz" > /dev/null || { \
		printf 'Start make serve in another terminal first (expected %s).\n' "$(TEST_WEB_URL)" >&2; \
		exit 1; \
	}

send-test: check-test-server
	@mkdir -p ./tmp/send-test-config
	CROC_SECRET= CROC_STORE_TOKEN= CROC_CONFIG_DIR="$(CURDIR)/tmp/send-test-config" \
		go run . --confirm --no-update-check --web-url "$(TEST_WEB_URL)" \
		send --no-local --transport relay "$(TEST_FILE)"

receive-test: check-test-server
	@mkdir -p ./tmp/receive-test-config "$(TEST_OUT_DIR)"
	CROC_SECRET= CROC_STORE_TOKEN= CROC_CONFIG_DIR="$(CURDIR)/tmp/receive-test-config" \
		go run . --confirm --no-update-check --out "$(TEST_OUT_DIR)" --yes
