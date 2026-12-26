GO ?= go
BUILD_DIR ?= build
DIST_DIR ?= dist
VERSION ?= dev

override CGO_ENABLED := 0
export CGO_ENABLED VERSION

TARGETS := linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64 windows-arm64
CROSS_TARGETS := $(addprefix build-,$(TARGETS))
HOST := $(shell $(GO) env GOOS)-$(shell $(GO) env GOARCH)
HOST_EXE := $(shell $(GO) env GOEXE)
BUILD_FLAGS := -mod=readonly -trimpath -buildvcs=false

.PHONY: all dev deps build run test vet fmt-check lint check ci cross-build release $(CROSS_TARGETS)

all: build

dev: deps build

deps:
	$(GO) mod download

build:
	mkdir -p "$(BUILD_DIR)/$(HOST)"
	$(GO) build $(BUILD_FLAGS) -ldflags "-s -w -X main.version=$$VERSION" -o "$(BUILD_DIR)/$(HOST)/flacdownloader$(HOST_EXE)" ./cmd/flacdownloader

run: build
	"$(BUILD_DIR)/$(HOST)/flacdownloader$(HOST_EXE)"

test:
	$(GO) test -mod=readonly ./...

vet:
	$(GO) vet -mod=readonly ./...

fmt-check:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "Unformatted Go files:"; echo "$$out"; exit 1; fi

lint:
	golangci-lint run ./...

check: fmt-check test vet

ci: check cross-build

cross-build: $(CROSS_TARGETS)

$(CROSS_TARGETS): build-%:
	mkdir -p "$(BUILD_DIR)/$*"
	GOOS="$(word 1,$(subst -, ,$*))" GOARCH="$(word 2,$(subst -, ,$*))" \
		$(GO) build $(BUILD_FLAGS) -ldflags "-s -w -X main.version=$$VERSION" \
		-o "$(BUILD_DIR)/$*/flacdownloader$(if $(filter windows-%,$*),.exe)" ./cmd/flacdownloader

release: check cross-build
	mkdir -p "$(DIST_DIR)"
	@set -eu; \
	version=$$(printf '%s' "$$VERSION" | LC_ALL=C tr -c 'a-zA-Z0-9._-' '_'); \
	dist_dir=$$(cd "$(DIST_DIR)" && pwd); \
	stage=$$(mktemp -d "$$dist_dir/.release-XXXXXXXX"); \
	trap 'rm -f "$$stage"/flacdownloader-* "$$stage/SHA256SUMS"; rmdir "$$stage"' EXIT HUP INT TERM; \
	for target in $(TARGETS); do \
		base="flacdownloader-$$version-$$target"; \
		case "$$target" in \
			windows-*) (cd "$(BUILD_DIR)/$$target" && zip -q "$$stage/$$base.zip" flacdownloader.exe) ;; \
			*) tar -czf "$$stage/$$base.tar.gz" -C "$(BUILD_DIR)/$$target" flacdownloader ;; \
		esac; \
	done; \
	(cd "$$stage" && if command -v sha256sum >/dev/null; then sha256sum flacdownloader-*; else shasum -a 256 flacdownloader-*; fi > SHA256SUMS); \
	for asset in "$$stage"/flacdownloader-* "$$stage/SHA256SUMS"; do mv -f "$$asset" "$$dist_dir/"; done
