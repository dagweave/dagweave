# Targets run inside the nix dev shell, which direnv loads on cd. Without direnv,
# use "nix develop --command make <target>" or "direnv exec . make <target>".

# At file scope so that it also refuses a single target such as "make test".
# make help is the one target that needs no tools, so it runs anywhere.
ifneq ($(MAKECMDGOALS),help)
ifeq ($(IN_NIX_SHELL)$(DAGWEAVE_CI_IMAGE),)
define NOT_IN_DEV_SHELL

IN_NIX_SHELL is unset, so go, node and shellcheck are whatever is on PATH rather
than the versions flake.lock pins. Run one of:

  direnv allow . && direnv exec . make <target>
  nix develop --command make <target>

A CI job that runs in a pinned image instead sets DAGWEAVE_CI_IMAGE to that image.
endef
$(error $(NOT_IN_DEV_SHELL))
endif
endif

.PHONY: help demo demo-down check check-shell check-go check-web all preflight test integration-test build tidy fmt fmt-check vet \
	shellcheck flake-check editor-split web-build lint e2e e2e-authed e2e-verify e2e-closed e2e-usage e2e-api e2e-dev e2e-pdf \
	scale loadtest security security-go security-web smoke proto-drift recipe-drift straight-quotes \
	space-before-comma prose-dash failopen failopen-baseline script-tests catalog-drift catalog-site catalog-pack sync-catalog catalog/bundle.json

CHECK_SHELL = shellcheck script-tests
CHECK_GO = fmt-check vet failopen straight-quotes space-before-comma prose-dash test
CHECK_WEB = web-build lint

# Lists the targets that carry a "##" comment.
help:
	@grep -hE '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | sed -E 's/^([a-zA-Z_-]+):.*## (.*)/  \1\t\2/' | expand -t 14

# A local k3d cluster with Argo Workflows, dagweave built from this checkout and a
# week of seeded history. Needs docker. See scripts/demo.sh.
demo: ## Run dagweave on a local k3d cluster with seeded runs and logs. Needs docker.
	./scripts/demo.sh up

demo-down: ## Remove the cluster make demo created.
	./scripts/demo.sh down

# The fast gate: formatting, vet, Go tests, the web build and lint. No browser.
check: flake-check editor-split $(CHECK_SHELL) $(CHECK_GO) $(CHECK_WEB) ## The fast gate: format, vet, Go tests, web build and lint. No browser.
check-shell: $(CHECK_SHELL)
check-go: $(CHECK_GO)
check-web: $(CHECK_WEB)

# Everything that needs a browser as well.
all: check e2e

# Run this before opening a pull request. integration-test needs docker.
preflight: check e2e integration-test security ## Everything to run before opening a pull request.

# govulncheck and npm audit --audit-level=high. Separate from check because new
# advisories fail it without any change here. See SECURITY.md.
security: catalog/bundle.json
	./scripts/security-scan.sh

security-go: catalog/bundle.json
	./scripts/security-scan.sh go

security-web:
	./scripts/security-scan.sh web

# Brings compose.yaml up and checks the README quickstart serves the app. Needs
# docker and the host's ports 8080 and 5173.
smoke: catalog/bundle.json ## docker compose up, curl the quickstart, tear down.
	./scripts/smoke-compose.sh

test: catalog/bundle.json ## go test ./...
	go test ./...

# The Postgres and OpenFGA suites. Needs docker, and fails rather than skips without it.
integration-test: catalog/bundle.json
	./scripts/integration-test.sh

build: catalog/bundle.json
	go build ./...
	cd web && npm run build

tidy:
	go mod tidy

fmt:
	go fmt ./...

# --others also catches files not yet added to git.
fmt-check:
	@unformatted="$$(git ls-files --cached --others --exclude-standard '*.go' | xargs gofmt -l)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt: not formatted:"; \
		echo "$$unformatted"; \
		echo "Fix with: make fmt"; \
		exit 1; \
	fi

INTEGRATION_TAGS = pg_integration,fga_integration
INTEGRATION_PKGS = ./api/ ./auth/ ./db/ ./store/ ./internal/pgtest/

vet: catalog/bundle.json
	go vet ./...
	@# Without the build tags vet never sees the integration suites.
	go vet -tags '$(INTEGRATION_TAGS)' $(INTEGRATION_PKGS)

# A clone of dagweave/connector next to this one, and the connector commit
# proto/dagweave was copied from. Move CONNECTOR_REF in the commit that copies.
CONNECTOR_DIR ?= $(dir $(shell git rev-parse --git-common-dir 2>/dev/null))../connector
CONNECTOR_REF ?= 69416068740ccff2aee843ee71ddb3e196566664

# The connector owns proto/dagweave/**, and the copy here must match it byte for
# byte. See proto/README.md.
proto-drift:
	@./scripts/proto-drift.sh "$(CONNECTOR_DIR)" "$(CONNECTOR_REF)"

# The Argo version the app tells a first-run user to install must be the one the
# connector's enrol test installs.
recipe-drift:
	@./scripts/recipe-drift.sh "$(CONNECTOR_DIR)" "$(CONNECTOR_REF)"

straight-quotes:
	@./scripts/straight-quotes.sh

space-before-comma:
	@./scripts/space-before-comma.sh

prose-dash:
	@./scripts/prose-dash.sh

failopen: catalog/bundle.json
	@./scripts/failopen.sh

# Rewrites the baseline of known fail-open sites. It should only ever shrink.
failopen-baseline: catalog/bundle.json
	@go run ./cmd/failopen ./... 2>&1 \
		| sed "s#^$$PWD/##" \
		| sed -n 's#^\(.*\.go\):[0-9]*:[0-9]*: failopen: \(.*\), and has no error result.*#\1: \2#p' \
		| sort > internal/failopen/baseline.txt
	@echo "failopen: baseline rewritten, $$(wc -l < internal/failopen/baseline.txt | tr -d ' ') sites"

shellcheck:
	shellcheck $$(git ls-files '*.sh')

# The self-tests for scripts that decide something. Each builds stub repos and drives its script through every branch.
script-tests:
	@./scripts/catalog-drift-test.sh
	@./scripts/cla-decide-test.sh
	@./scripts/release-chart-test.sh

# Not in check, because what it watches for happens in the catalog repo on its own
# schedule and no per-commit gate can see it. Behind is the normal state and prints
# a listing; only an unvendored security repin exits non-zero. The nightly workflow
# runs it. CATALOG_REPO=<clone> names the catalog clone, ../catalog by default.
catalog-drift:
	@./scripts/catalog-drift.sh

flake-check:
	@./scripts/flake-check.sh

editor-split:
	@./scripts/editor-split.sh

web/node_modules: web/package-lock.json
	cd web && npm ci

# make e2e serves from web/.next, so this refuses to rebuild under a running suite.
web-build: | web/node_modules
	@./scripts/free-e2e-ports.sh --check
	cd web && npm run build

lint: | web/node_modules
	cd web && npm run lint

# Playwright against a production Next build and the Go API, both started by the
# suite itself. Chromium and the fonts come from nixpkgs so every machine renders
# the same text. See web/playwright.config.ts and scripts/e2e-fonts.sh.
CHROMIUM = $${CHROMIUM_BIN:-$$(nix build --no-link --print-out-paths nixpkgs\#chromium)/bin/chromium}
FONTS = $${FONTCONFIG_FILE:-$$(../scripts/e2e-fonts.sh)}

e2e: e2e-authed e2e-verify e2e-closed e2e-usage ## Playwright against a production build and the Go API.
	./scripts/free-e2e-ports.sh
	cd web && CHROMIUM_BIN="$(CHROMIUM)" FONTCONFIG_FILE="$(FONTS)" npm run e2e

# Screens that need a signed-in user, against their own auth-enabled server pair.
e2e-authed: catalog/bundle.json
	./scripts/free-e2e-ports.sh
	cd web && CHROMIUM_BIN="$(CHROMIUM)" FONTCONFIG_FILE="$(FONTS)" npm run e2e-authed

# Flows with EMAIL_VERIFICATION_ENABLED on, which caps every new account, so they
# get a server pair of their own.
e2e-verify: catalog/bundle.json
	./scripts/free-e2e-ports.sh
	cd web && CHROMIUM_BIN="$(CHROMIUM)" FONTCONFIG_FILE="$(FONTS)" npm run e2e-verify

e2e-closed: catalog/bundle.json
	./scripts/free-e2e-ports.sh
	cd web && CHROMIUM_BIN="$(CHROMIUM)" FONTCONFIG_FILE="$(FONTS)" npm run e2e-closed

e2e-usage: catalog/bundle.json
	./scripts/free-e2e-ports.sh
	cd web && CHROMIUM_BIN="$(CHROMIUM)" FONTCONFIG_FILE="$(FONTS)" npm run e2e-usage

# A static API binary, for a browser image that has no Go.
e2e-api: catalog/bundle.json
	CGO_ENABLED=0 go build -o .e2e-api ./cmd/server

# For writing e2e tests: the dev server, reusing servers that are already up. Not
# deterministic, so it is no substitute for make e2e.
e2e-dev: catalog/bundle.json
	cd web && E2E_DEV=1 CHROMIUM_BIN="$(CHROMIUM)" FONTCONFIG_FILE="$(FONTS)" npm run e2e

# The untrusted-PDF viewer in Chromium, Firefox and WebKit. Not part of e2e:
# WebKit needs mesa's software EGL, and the browsers come from a nixpkgs whose
# Playwright matches web/'s @playwright/test.
e2e-pdf: catalog/bundle.json
	./scripts/free-e2e-ports.sh
	cd web && CHROMIUM_BIN="$(CHROMIUM)" FONTCONFIG_FILE="$(FONTS)" \
	  PLAYWRIGHT_BROWSERS_PATH="$${PLAYWRIGHT_BROWSERS_PATH:-$$(nix build --no-link --print-out-paths github:NixOS/nixpkgs/nixos-unstable#playwright-driver.browsers)}" \
	  __EGL_VENDOR_LIBRARY_DIRS="$$(nix build --no-link --print-out-paths nixpkgs#mesa)/share/glvnd/egl_vendor.d" \
	  LIBGL_ALWAYS_SOFTWARE=1 \
	  npx playwright test -c playwright.pdf.config.ts

# Measures how large a fan-out the browser can render. Not a pass/fail check.
scale: catalog/bundle.json
	./scripts/free-e2e-ports.sh
	cd web && CHROMIUM_BIN="$(CHROMIUM)" FONTCONFIG_FILE="$(FONTS)" npx playwright test -c playwright.scale.config.ts

# Load test against a running API. See loadtest/README.md.
BASE ?= http://localhost:8080
DURATION ?= 15s
CONCURRENCY ?= 8
loadtest:
	go run ./loadtest -base $(BASE) -duration $(DURATION) -concurrency $(CONCURRENCY)

# The catalog website as static files in catalog-site/. Older template versions
# are read from the history of the catalog clone. CATALOG_IMAGE_VERSIONS names the
# output of the catalog's hack/image-versions.sh, which the item pages show beside
# tags such as latest-dev.
CATALOG_SITE_URL ?= https://catalog.dagweave.com
catalog-site: catalog/bundle.json
	rm -rf catalog-site
	go run ./cmd/catalog-site -out catalog-site -base $(CATALOG_SITE_URL) \
		-history "$${CATALOG_REPO:-$$(git rev-parse --path-format=absolute --git-common-dir)/catalog}" \
		$(if $(CATALOG_IMAGE_VERSIONS),-image-versions $(CATALOG_IMAGE_VERSIONS))
	cp LICENSE catalog-site/LICENSE

# The catalog as a Helm chart and a kustomize directory in catalog-pack/.
CATALOG_PACK_VERSION ?= 0.1.0
catalog-pack: catalog/bundle.json
	rm -rf catalog-pack
	go run ./cmd/catalog-pack -out catalog-pack -version $(CATALOG_PACK_VERSION) -home $(CATALOG_SITE_URL)
	cp LICENSE catalog-pack/LICENSE
	cp LICENSE catalog-pack/helm/dagweave-catalog/LICENSE

# catalog/bundle.json is built from the dagweave/catalog commit in
# catalog/PINNED_SHA and is not committed, so a catalog bump only edits the pin.
# This is a no-op while the bundle matches the pin. CATALOG_REPO=<clone> reads
# another clone. sync-catalog rebuilds it unconditionally.
catalog/bundle.json:
	@./scripts/catalog-bundle.sh --if-stale

sync-catalog:
	@./scripts/catalog-bundle.sh
