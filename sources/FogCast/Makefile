# Explicit native image selection applies consistently to fetch/build/verify/QEMU.
export FES_PACKAGE_IDS FES_PONG_PACKAGE_DIR FES_PONG_PACKAGE_SELECTION FES_ZX81_PACKAGE_DIR FES_ZX81_PACKAGE_SELECTION FES_COLECO_PACKAGE_DIR FES_COLECO_PACKAGE_SELECTION FES_RAMTEST_PACKAGE_DIR FES_RAMTEST_PACKAGE_SELECTION

VERSION ?= 0.1.0
REVISION ?= $(shell git rev-parse --verify HEAD 2>/dev/null || printf unknown)
CONTAINER_RUNTIME ?= docker
LIBMISTER_RUNTIME_DIR ?= $(abspath ../libmister-runtime)
LDFLAGS = -s -w -X github.com/fes-system/fes/sources/software/internal/version.Version=$(VERSION)
FOGCAST_LDFLAGS = $(LDFLAGS) -X github.com/fes-system/fes/sources/software/internal/version.Revision=$(REVISION)
FOGCAST_GOOS ?= $(shell go env GOOS)
FOGCAST_GOARCH ?= $(shell go env GOARCH)
FOGCAST_OUTPUT ?= bin/fogcast
FOGCAST_API_OUTPUT ?= bin/fogcast-api
FOGCAST_HOST_OUTPUT ?= bin/FogCastHost.app

# The Darwin capture helper weak-links AVFoundation/CoreAudio. Keep the
# generic repository checks cgo-enabled on Darwin with the same deployment
# target and linker allow-list used by the signed host build, while leaving
# non-Darwin contributors on the ordinary Go toolchain defaults.
ifeq ($(shell uname -s),Darwin)
NATIVE_GO_ENV = MACOSX_DEPLOYMENT_TARGET=11.0 CGO_CFLAGS=-mmacosx-version-min=11.0 CGO_CXXFLAGS=-mmacosx-version-min=11.0 CGO_LDFLAGS=-mmacosx-version-min=11.0 CGO_LDFLAGS_ALLOW=-Wl,-weak_framework,.*
else
NATIVE_GO_ENV =
endif

# Per-package limit for the -race suite (DeanoC/fes#482). Routine runs pass
# -short, so the catalog query fixture uses its reduced 500-row library; the
# full 10k-row validation stays in scheduled/manual CI or an explicit
# GO_TEST_FLAGS= run.
GO_RACE_TIMEOUT ?= 30m
GO_TEST_FLAGS ?= -short

.PHONY: fmt test test-ui test-ui-boundary test-target-boundary test-target-contract-boundary test-target-boundary-rg-failure test-target-boundary-host-prefix test-kit-diagnostics vet check build build-fogcast build-fogcast-api build-fogcast-host build-fogcast-tenfoot tenfoot-cgo-env tenfoot-smoke build-cli build-fogcast-kit build-fogcast-tenfoot-kit build-agent build-target-image-lock build-target-image-lock-container target-package-smoke

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './.git/*')

test: build-agent test-ui test-target-boundary test-target-contract-boundary test-target-boundary-rg-failure test-target-boundary-host-prefix
	cd appliance && $(NATIVE_GO_ENV) go test -race -timeout $(GO_RACE_TIMEOUT) $(GO_TEST_FLAGS) ./...
	$(NATIVE_GO_ENV) go test -race -timeout $(GO_RACE_TIMEOUT) $(GO_TEST_FLAGS) ./...
	sh scripts/tests/fogcast-build_test.sh
	sh scripts/tests/native-development-rbf-support-truth_test.sh
	sh scripts/tests/package-runtime-smoke_test.sh
	sh scripts/tests/kit-diagnostics_test.sh

test-kit-diagnostics:
	sh scripts/tests/kit-diagnostics_test.sh

test-ui:
	$(MAKE) test-ui-boundary

test-ui-boundary:
	sh scripts/tests/ui-boundary_test.sh

test-target-boundary:
	sh scripts/tests/target-boundary_test.sh

test-target-contract-boundary:
	sh scripts/tests/target-contract-boundary_test.sh

test-target-boundary-rg-failure:
	sh scripts/tests/target-boundary-rg-failure_test.sh

test-target-boundary-host-prefix:
	sh scripts/tests/target-boundary-host-prefix_test.sh

vet:
	cd appliance && $(NATIVE_GO_ENV) go vet ./...
	$(NATIVE_GO_ENV) go vet ./...
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/fogcast

check: fmt test vet

build: build-fogcast build-fogcast-api build-cli build-fes-software build-agent build-target-image-lock build-target-image-lock-container

build-fogcast:
	mkdir -p "$(dir $(FOGCAST_OUTPUT))"
	CGO_ENABLED=0 GOOS=$(FOGCAST_GOOS) GOARCH=$(FOGCAST_GOARCH) go build -buildvcs=false -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o "$(FOGCAST_OUTPUT)" ./cmd/fogcast

build-fogcast-api:
	mkdir -p "$(dir $(FOGCAST_API_OUTPUT))"
	CGO_ENABLED=0 GOOS=$(FOGCAST_GOOS) GOARCH=$(FOGCAST_GOARCH) go build -buildvcs=false -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o "$(FOGCAST_API_OUTPUT)" ./cmd/fogcast-api

build-fogcast-host:
	FOGCAST_SIGNING_IDENTITY="$(FOGCAST_SIGNING_IDENTITY)" VERSION="$(VERSION)" REVISION="$(REVISION)" scripts/build-fogcast-host.sh "$(FOGCAST_HOST_OUTPUT)"

# Native SDL3 10-foot launcher. Requires pkg-config sdl3 and a C toolchain
# (Homebrew sdl3 on Darwin; distro SDL3 devel on Linux — see
# docs/native-tenfoot-launcher/LINUX.md). Host API client only.
ifndef TENFOOT_CGO_ENV
ifeq ($(shell uname -s),Darwin)
TENFOOT_CGO_ENV = MACOSX_DEPLOYMENT_TARGET=11.0 CGO_ENABLED=1 CGO_CFLAGS=-mmacosx-version-min=11.0 CGO_LDFLAGS=-mmacosx-version-min=11.0 CGO_LDFLAGS_ALLOW=-Wl,-.*
else
TENFOOT_CGO_ENV = CGO_ENABLED=1
endif
endif

build-fogcast-tenfoot:
	mkdir -p bin
	$(TENFOOT_CGO_ENV) go build -tags sdl3 -buildvcs=false -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o bin/fogcast-tenfoot ./cmd/fogcast-tenfoot

# Prints the CGO env the tenfoot target uses on this host (Darwin vs Linux).
tenfoot-cgo-env:
	@printf '%s\n' '$(TENFOOT_CGO_ENV)'

tenfoot-smoke: build-fogcast-tenfoot
	bin/fogcast-tenfoot -smoke -no-attract -api http://127.0.0.1:8787

build-cli:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/fogcast ./cmd/fogcast

build-fogcast-kit:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o bin/fogcast-kit-linux-armv7 ./cmd/fogcast-api

build-fogcast-tenfoot-kit:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o bin/fogcast-tenfoot-linux-armv7 ./cmd/fogcast-tenfoot

.PHONY: build-fes-update
build-fes-update:
	mkdir -p bin
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o bin/fes-update ./cmd/fes-update

# Stable storage helper stays in the base image; bundle builder runs in the
# linux/amd64 image builder, independently of the development host architecture.
.PHONY: build-fes-kit-data build-fes-kit-bundle-container
FES_KIT_DATA_ARCH ?= armv7
build-fes-kit-data:
	mkdir -p bin
	@case '$(FES_KIT_DATA_ARCH)' in \
	  armv7) set -- GOARCH=arm GOARM=7 ;; \
	  aarch64) set -- GOARCH=arm64 GOARM64=v8.0 ;; \
	  *) echo 'unsupported fes-kit-data architecture' >&2; exit 2 ;; \
	esac; \
	env -u GOARM -u GOARM64 CGO_ENABLED=0 GOOS=linux "$$@" go build -buildvcs=false -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o bin/fes-kit-data-linux-$(FES_KIT_DATA_ARCH) ./cmd/fes-kit-data

build-fes-kit-bundle-container:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o bin/fes-kit-bundle-linux-amd64 ./cmd/fes-kit-bundle
	printf '%s\n' '$(REVISION)' > bin/kit-software.revision
	rm -f bin/kit-software.committed
	TZ=UTC0 git show --no-patch --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd '$(REVISION)' > bin/kit-software.committed 2>/dev/null || rm -f bin/kit-software.committed

build-agent: build-fogcast-kit build-fogcast-tenfoot-kit build-fes-kit-data build-fes-kit-bundle-container
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -buildvcs=false -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o bin/mister-agent-linux-armv7 ./cmd/mister-agent

build-target-image-lock:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/target-image-lock ./cmd/target-image-lock

build-target-image-lock-container:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/target-image-lock-linux-amd64 ./cmd/target-image-lock

# Native Buildroot/rootfs assembly lives in the FES image/ recipe.
# These targets remain FogCast inputs: agent, kit, and the lock selector.

target-package-smoke:
	scripts/package-runtime-smoke.sh

.PHONY: build-fes-software
build-fes-software:
	mkdir -p bin
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags '$(FOGCAST_LDFLAGS)' -o bin/fes-software ./cmd/fes-software
