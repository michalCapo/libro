SHELL := /usr/bin/bash
.SHELLFLAGS := -euo pipefail -c
.DEFAULT_GOAL := help
.ONESHELL:

# Go module folders, relative to this file. Example: . app tools
GO_MODULES := .
# Target systems for vet, lint, dead code and build. Example: linux windows
# Tests run only when this machine's system is in the list.
GO_OSES := linux darwin windows
# app: dead code fails check. lib: dead code is a warning, exported API can look unused.
GO_KIND := app
LINT_CONFIG := $(CURDIR)/.golangci.yml

.PHONY: help dev check check-extra check-security tools install release release-dry-run

help: ## Show available commands
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

dev: ## Run an isolated development instance on port 8101
	go run . --dev

check: ## Run all checks without changing files
	@set +e
	status=0
	run() {
	  echo "==> $$*"
	  if ! "$$@"; then
	    status=1
	    echo "!! failed: $$*" >&2
	  fi
	  echo
	}

	for tool in go gofmt staticcheck deadcode golangci-lint; do
	  if ! command -v "$$tool" >/dev/null 2>&1; then
	    status=1
	    echo "!! missing tool: $$tool (run make tools)" >&2
	  fi
	done
	[[ $$status -eq 0 ]] || exit 1

	echo "==> gofmt -l"
	go_files=()
	while IFS= read -r -d '' file; do
	  go_files+=("$$file")
	done < <(find . -name '*.go' -not -path '*/vendor/*' -not -path '*/third_party/*' -not -path '*/node_modules/*' -not -path '*/testdata/*' -print0)
	if ! unformatted=$$(gofmt -l "$${go_files[@]}"); then
	  status=1
	  echo "!! failed: gofmt" >&2
	fi
	if [[ -n $$unformatted ]]; then
	  status=1
	  printf 'Not formatted:\n%s\n' "$$unformatted" >&2
	fi
	echo

	for mod in $(GO_MODULES); do
	  pushd "$$mod" >/dev/null
	  echo "### module $$mod"
	  echo
	  run go mod tidy -diff
	  run go fix -diff ./...

	  # Code is dead only when no target system uses it.
	  dead=""
	  first=1
	  for os in $(GO_OSES); do
	    run env GOOS="$$os" go vet ./...
	    run env GOOS="$$os" staticcheck ./...
	    run env GOOS="$$os" golangci-lint run --config "$(LINT_CONFIG)" ./...
	    run env GOOS="$$os" go build -o /dev/null ./...

	    echo "==> GOOS=$$os deadcode -test ./..."
	    if ! found=$$(GOOS="$$os" deadcode -test ./...); then
	      status=1
	      echo "!! failed: deadcode" >&2
	    fi
	    echo
	    if [[ $$first -eq 1 ]]; then
	      dead=$$found
	      first=0
	    else
	      dead=$$(comm -12 <(sort <<<"$$dead") <(sort <<<"$$found"))
	    fi
	  done
	  if [[ -n $$dead ]]; then
	    if [[ "$(GO_KIND)" == lib ]]; then
	      printf 'Warning, unused code (check before removing public API):\n%s\n\n' "$$dead"
	    else
	      status=1
	      printf 'Dead code:\n%s\n\n' "$$dead" >&2
	    fi
	  fi

	  if [[ " $(GO_OSES) " == *" $$(go env GOOS) "* ]]; then
	    run go test ./...
	  else
	    printf '==> go test skipped: %s is not in GO_OSES\n\n' "$$(go env GOOS)"
	  fi
	  popd >/dev/null
	done

	run "$(MAKE)" --no-print-directory check-extra

	if [[ $$status -eq 0 ]]; then
	  echo "All checks passed."
	else
	  echo "Checks finished with errors." >&2
	fi
	exit "$$status"

check-extra: ## Project-only checks, run by make check
	@set +e
	status=0
	run() {
	  echo "==> $$*"
	  if ! "$$@"; then
	    status=1
	    echo "!! failed: $$*" >&2
	  fi
	  echo
	}

	if command -v gopls >/dev/null 2>&1; then
	  go_files=()
	  while IFS= read -r -d '' file; do
	    go_files+=("$$file")
	  done < <(find . -name '*.go' -not -path './third_party/*' -not -path '*/node_modules/*' -print0)
	  echo "==> gopls check"
	  if ! gopls check -severity=hint "$${go_files[@]}"; then
	    status=1
	    echo "!! failed: gopls check" >&2
	  fi
	  echo
	else
	  printf '==> gopls check skipped: gopls not found\n\n'
	fi
	run node --test electron/*.test.js electron/*.test.cjs
	run node scripts/build-css.cjs --check
	exit "$$status"

check-security: ## Find known security problems in dependencies (needs internet)
	@set +e
	status=0
	for mod in $(GO_MODULES); do
	  for os in $(GO_OSES); do
	    echo "==> $$mod GOOS=$$os govulncheck ./..."
	    (cd "$$mod" && GOOS="$$os" govulncheck ./...) || status=1
	    echo
	  done
	done
	exit "$$status"

tools: ## Install the check tools
	go install honnef.co/go/tools/cmd/staticcheck@latest
	go install golang.org/x/tools/cmd/deadcode@latest
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest
	go install golang.org/x/vuln/cmd/govulncheck@latest

install: ## Build and install Libro locally
	@set -euo pipefail
	
	# ---------------------------------------------------------------------------
	# install — Build Libro from source and install it locally.
	#
	# This path is for repo-based installs. It installs the Go binary plus the
	# Electron app files under ~/.local/share/libro and links the launcher into
	# ~/.local/bin. Release downloads are self-contained and do not use this flow.
	# ---------------------------------------------------------------------------
	
	SCRIPT_DIR="$(CURDIR)"
	VERSION_FILE="$$SCRIPT_DIR/VERSION"
	MODULE="libro"
	
	# ---------------------------------------------------------------------------
	# Helpers
	# ---------------------------------------------------------------------------
	
	info() { echo -e "\033[1;34m==>\033[0m $$*"; }
	ok() { echo -e "\033[1;32m==>\033[0m $$*"; }
	err() { echo -e "\033[1;31m==>\033[0m $$*" >&2; }
	
	copy_if_changed() {
	    local source="$$1"
	    local target="$$2"
	    mkdir -p "$$(dirname "$$target")"
	    if [[ -f "$$target" ]] && cmp -s "$$source" "$$target"; then
	        return 1
	    fi
	    cp "$$source" "$$target"
	    return 0
	}
	
	# ---------------------------------------------------------------------------
	# Detect OS and set install directory + binary name
	# ---------------------------------------------------------------------------
	
	OS="$$(uname -s)"
	ARCH="$$(uname -m)"
	
	case "$$ARCH" in
	x86_64) GOARCH="amd64" ;;
	aarch64) GOARCH="arm64" ;;
	arm64) GOARCH="arm64" ;;
	*) GOARCH="$$ARCH" ;;
	esac
	
	BIN_NAME="libro"
	INSTALL_DIR="$$HOME/.local/bin"
	
	case "$$OS" in
	Linux)
	    GOOS="linux"
	    ;;
	Darwin)
	    GOOS="darwin"
	    ;;
	MINGW* | MSYS* | CYGWIN*)
	    GOOS="windows"
	    BIN_NAME="libro.exe"
	    INSTALL_DIR="$$USERPROFILE/.local/bin"
	    # Fallback if USERPROFILE is not set
	    if [[ -z "$$INSTALL_DIR" || "$$INSTALL_DIR" == "/.local/bin" ]]; then
	        INSTALL_DIR="$$HOME/.local/bin"
	    fi
	    ;;
	*)
	    err "Unsupported OS: $$OS"
	    exit 1
	    ;;
	esac
	
	info "OS: $$GOOS/$$GOARCH"
	info "Install directory: $$INSTALL_DIR"
	
	# ---------------------------------------------------------------------------
	# Read version
	# ---------------------------------------------------------------------------
	
	VERSION="dev"
	if [[ -f "$$VERSION_FILE" ]]; then
	    VERSION=$$(cat "$$VERSION_FILE" | tr -d '[:space:]')
	fi
	
	LDFLAGS="-X $${MODULE}/internal/version.Version=$${VERSION}"
	
	# ---------------------------------------------------------------------------
	# Cleanup
	# ---------------------------------------------------------------------------
	
	info "Cleaning up..."
	rm -f "$$SCRIPT_DIR/libro" "$$SCRIPT_DIR/libro.exe"
	go clean -cache -testcache 2>/dev/null || true
	go mod tidy
	# Fingerprint of the code the holder runs (terminals, agent integration,
	# bundled tools); a reload cannot load a change to it. Taken after tidy.
	HOLDER_FILES=("$$SCRIPT_DIR"/go.mod "$$SCRIPT_DIR"/go.sum "$$SCRIPT_DIR"/internal/holder*.go "$$SCRIPT_DIR"/internal/backend_control.go "$$SCRIPT_DIR"/internal/cli_tools.go "$$SCRIPT_DIR"/internal/port.go "$$SCRIPT_DIR"/internal/terminals.go "$$SCRIPT_DIR"/internal/desktop*.go "$$SCRIPT_DIR"/internal/components/terminal*.go "$$SCRIPT_DIR"/internal/components/managed_terminal.go "$$SCRIPT_DIR"/internal/components/agent_*.go "$$SCRIPT_DIR"/internal/components/process_*.go "$$SCRIPT_DIR"/internal/components/ids.go "$$SCRIPT_DIR"/internal/components/util.go "$$SCRIPT_DIR"/tools/*)
	HOLDER=$$(for file in "$${HOLDER_FILES[@]}"; do [[ "$$file" == *_test.go || ! -f "$$file" ]] || cat "$$file"; done | { command -v sha256sum >/dev/null && sha256sum || shasum -a 256; } | cut -c1-12)
	LDFLAGS="$$LDFLAGS -X $${MODULE}/internal/version.Holder=$${HOLDER}"
	ok "Clean"
	
	# ---------------------------------------------------------------------------
	# Embed Windows resources (icon + version info)
	# ---------------------------------------------------------------------------
	
	if [[ "$$GOOS" == "windows" ]]; then
	    if command -v go-winres &>/dev/null; then
	        info "Embedding Windows resources..."
	        (cd "$$SCRIPT_DIR" && go-winres make --product-version="$${VERSION}" --file-version="$${VERSION}")
	        ok "Windows resources generated"
	    else
	        info "go-winres not found — skipping icon embedding (install: go install github.com/tc-hib/go-winres@latest)"
	    fi
	fi
	
	# ---------------------------------------------------------------------------
	# Build from the current repo checkout
	# ---------------------------------------------------------------------------
	
	# Pack the ide tools (vime, vimg, vimd, nvim, ...) published into tools/.
	CLI_TOOLS_DIR="$$SCRIPT_DIR/internal/desktopbundledata/cli-tools"
	rm -f "$$CLI_TOOLS_DIR"/*.tar.gz
	trap 'rm -f "$$CLI_TOOLS_DIR"/*.tar.gz' EXIT
	CLI_TOOLS="nvim-linux-$${ARCH/aarch64/arm64}.tar.gz"
	if [[ "$$GOOS" == "linux" && -f "$$SCRIPT_DIR/tools/$$CLI_TOOLS" ]]; then
	    (cd "$$SCRIPT_DIR/tools" && sha256sum --quiet -c --ignore-missing SHA256SUMS)
	    cp "$$SCRIPT_DIR/tools/$$CLI_TOOLS" "$$CLI_TOOLS_DIR/"
	    ok "Packed CLI tools $$CLI_TOOLS"
	else
	    info "No CLI tools in tools/; run 'make publish' in the ide project to add them"
	fi
	
	info "Building libro v$${VERSION}..."
	GOOS="$$GOOS" GOARCH="$$GOARCH" go build -ldflags "$$LDFLAGS" -o "$$SCRIPT_DIR/$$BIN_NAME" .
	ok "Built $$BIN_NAME"
	
	# Cleanup .syso files from go-winres
	rm -f "$$SCRIPT_DIR/"*.syso
	
	# ---------------------------------------------------------------------------
	# Install the source-built app bundle
	# ---------------------------------------------------------------------------
	
	LIBRO_DIR="$$HOME/.local/share/libro"
	
	mkdir -p "$$INSTALL_DIR" "$$LIBRO_DIR/electron" "$$LIBRO_DIR/winres"
	
	# Copy Go binary
	mv "$$SCRIPT_DIR/$$BIN_NAME" "$$LIBRO_DIR/$$BIN_NAME"
	chmod +x "$$LIBRO_DIR/$$BIN_NAME"
	
	# Copy Electron app files used by repo-based installs
	APP_FILES_CHANGED=false
	if copy_if_changed "$$SCRIPT_DIR/package.json" "$$LIBRO_DIR/package.json"; then APP_FILES_CHANGED=true; fi
	if copy_if_changed "$$SCRIPT_DIR/package-lock.json" "$$LIBRO_DIR/package-lock.json"; then APP_FILES_CHANGED=true; fi
	if copy_if_changed "$$SCRIPT_DIR/electron/main.js" "$$LIBRO_DIR/electron/main.js"; then APP_FILES_CHANGED=true; fi
	if copy_if_changed "$$SCRIPT_DIR/electron/linux-theme.js" "$$LIBRO_DIR/electron/linux-theme.js"; then APP_FILES_CHANGED=true; fi
	if copy_if_changed "$$SCRIPT_DIR/electron/page-area.js" "$$LIBRO_DIR/electron/page-area.js"; then APP_FILES_CHANGED=true; fi
	if copy_if_changed "$$SCRIPT_DIR/electron/preload.js" "$$LIBRO_DIR/electron/preload.js"; then APP_FILES_CHANGED=true; fi
	if copy_if_changed "$$SCRIPT_DIR/electron/webview-preload.js" "$$LIBRO_DIR/electron/webview-preload.js"; then APP_FILES_CHANGED=true; fi
	if copy_if_changed "$$SCRIPT_DIR/winres/icon.png" "$$LIBRO_DIR/winres/icon.png"; then APP_FILES_CHANGED=true; fi
	
	# Install or refresh the local Electron runtime only when needed
	if [[ ! -d "$$LIBRO_DIR/node_modules/electron" || "$$APP_FILES_CHANGED" == true ]]; then
	    info "Installing Electron..."
	    (cd "$$LIBRO_DIR" && npm install --no-fund --no-audit --omit=dev 2>&1 | tail -1)
	    ok "Electron installed"
	else
	    ok "Electron already installed"
	fi
	
	# Create launcher symlink in bin dir
	ln -sf "$$LIBRO_DIR/$$BIN_NAME" "$$INSTALL_DIR/$$BIN_NAME"
	ok "Installed to $$LIBRO_DIR (symlink at $$INSTALL_DIR/$$BIN_NAME)"

	# A running Libro loads the new build; its terminals and agents keep running.
	# Named and --dev instances are left alone.
	if reload_output=$$(env -u LIBRO_INSTANCE -u LIBRO_PORT "$$LIBRO_DIR/$$BIN_NAME" reload 2>&1); then
	    ok "Running Libro reloaded with the new build"
	    if [[ "$$APP_FILES_CHANGED" == true ]]; then
	        info "Desktop files changed; run 'libro restart' to use them (stops terminals and agents)"
	    fi
	    if [[ "$$reload_output" != *'"restartNeeded":false'* ]]; then
	        info "Running Libro keeps its earlier terminal and agent code; run 'libro restart' to use the new one (stops terminals and agents)"
	    fi
	elif [[ "$$reload_output" != *"start Libro first"* ]]; then
	    info "Running Libro kept its build: $$reload_output"
	fi

	# ---------------------------------------------------------------------------
	# Desktop integration (Linux)
	# ---------------------------------------------------------------------------
	
	if [[ "$$GOOS" == "linux" ]]; then
	    ICON_DIR="$$HOME/.local/share/icons"
	    DESKTOP_DIR="$$HOME/.local/share/applications"
	
	    mkdir -p "$$ICON_DIR" "$$DESKTOP_DIR"
	    cp "$$SCRIPT_DIR/assets/logo.svg" "$$ICON_DIR/libro.svg"
	
	    # Keep the backend and Electron helpers alive when the app launcher restarts.
	    DESKTOP_EXEC="\"$$LIBRO_DIR/libro\""
	    if command -v systemd-run >/dev/null && systemctl --user is-active --quiet default.target; then
	        DESKTOP_EXEC="systemd-run --user --scope --collect --quiet $$DESKTOP_EXEC"
	    fi

	    cat >"$$DESKTOP_DIR/libro.desktop" <<DESKTOP
	[Desktop Entry]
	Name=Libro
	Comment=Application Manager
	Exec=$$DESKTOP_EXEC
	Icon=$$ICON_DIR/libro.svg
	Type=Application
	Categories=Utility;Development;
	DESKTOP
	
	    # Set custom icon on the binary itself (shown in file managers)
	    gio set "$$LIBRO_DIR/$$BIN_NAME" metadata::custom-icon "file://$$ICON_DIR/libro.svg" 2>/dev/null || true
	
	    ok "Desktop entry installed"
	fi
	
	# ---------------------------------------------------------------------------
	# Check PATH
	# ---------------------------------------------------------------------------
	
	if ! echo "$$PATH" | tr ':' '\n' | grep -qx "$$INSTALL_DIR"; then
	    echo ""
	    echo "  NOTE: $$INSTALL_DIR is not in your PATH."
	    echo "  Add this to your shell profile:"
	    echo ""
	    echo "    export PATH=\"\$$HOME/.local/bin:\$$PATH\""
	    echo ""
	fi
	
	echo ""
	echo "  Installed source build. Run 'libro' to start,"
	echo "  or 'libro --no-desktop' for server-only mode."
	echo ""

release-dry-run: RELEASE_ARGS := --dry-run
release-dry-run: release ## Preview a release without changes

release: ## Bump, build, tag, push, and publish a release
	@set -- $(RELEASE_ARGS)
	set -euo pipefail
	
	# ---------------------------------------------------------------------------
	# release — Version-bump, build self-contained cross-platform release binaries,
	#           tag, push, and create a GitHub Release with attached assets
	#
	# Usage:
	#   make release           # bump patch, build, tag, push, create release
	#   make release-dry-run   # preview without making any changes
	# ---------------------------------------------------------------------------
	
	SCRIPT_DIR="$(CURDIR)"
	VERSION_FILE="$$SCRIPT_DIR/VERSION"
	MODULE="libro"
	BUILD_DIR="$$SCRIPT_DIR/dist"
	BUNDLE_DIR="$$SCRIPT_DIR/internal/desktopbundledata"
	BUNDLE_APP_DIR="$$BUNDLE_DIR/electron-app"
	BUNDLE_RUNTIME_DIR="$$BUNDLE_DIR/electron-runtime"
	DOWNLOAD_CACHE_DIR="$$SCRIPT_DIR/.cache/electron"
	CLI_TOOLS_DIR="$$BUNDLE_DIR/cli-tools"
	
	DRY_RUN=false
	
	# Parse flags
	for arg in "$$@"; do
	    case "$$arg" in
	    "--dry-run")
	            DRY_RUN=true
	            ;;
	        *)
	            echo "Unknown flag: $$arg"
	            echo "Usage: make release or make release-dry-run"
	            exit 1
	            ;;
	    esac
	done
	
	# ---------------------------------------------------------------------------
	# Helpers
	# ---------------------------------------------------------------------------
	
	info()  { echo -e "\033[1;34m==>\033[0m $$*"; }
	ok()    { echo -e "\033[1;32m==>\033[0m $$*"; }
	warn()  { echo -e "\033[1;33m==>\033[0m $$*"; }
	err()   { echo -e "\033[1;31m==>\033[0m $$*" >&2; }
	
	electron_version() {
	    sed -nE 's/.*"electron"[[:space:]]*:[[:space:]]*"[^0-9]*([0-9][^"]*)".*/\1/p' "$$SCRIPT_DIR/package.json" | head -n 1
	}
	
	electron_platform_id() {
	    local os="$$1"
	    local arch="$$2"
	    case "$${os}/$${arch}" in
	        linux/amd64) echo "linux-x64" ;;
	        linux/arm64) echo "linux-arm64" ;;
	        darwin/amd64) echo "darwin-x64" ;;
	        darwin/arm64) echo "darwin-arm64" ;;
	        windows/amd64) echo "win32-x64" ;;
	        *)
	            err "Unsupported Electron platform: $${os}/$${arch}"
	            exit 1
	            ;;
	    esac
	}
	
	reset_embedded_bundle_dirs() {
	    rm -rf "$$BUNDLE_APP_DIR" "$$BUNDLE_RUNTIME_DIR"
	    rm -f "$$CLI_TOOLS_DIR"/*.tar.gz
	    mkdir -p "$$BUNDLE_APP_DIR/electron" "$$BUNDLE_APP_DIR/winres" "$$BUNDLE_RUNTIME_DIR"
	    printf '%s\n' "Generated release-time desktop app files live here." > "$$BUNDLE_APP_DIR/README.md"
	    printf '%s\n' "Generated release-time Electron runtime zips live here." > "$$BUNDLE_RUNTIME_DIR/README.md"
	}
	
	stage_embedded_app_files() {
	    mkdir -p "$$BUNDLE_APP_DIR/electron" "$$BUNDLE_APP_DIR/winres"
	    rm -f "$$BUNDLE_APP_DIR/README.md"
	    cp "$$SCRIPT_DIR/package.json" "$$BUNDLE_APP_DIR/package.json"
	    cp "$$SCRIPT_DIR/package-lock.json" "$$BUNDLE_APP_DIR/package-lock.json"
	    cp "$$SCRIPT_DIR/electron/main.js" "$$BUNDLE_APP_DIR/electron/main.js"
	    cp "$$SCRIPT_DIR/electron/linux-theme.js" "$$BUNDLE_APP_DIR/electron/linux-theme.js"
	    cp "$$SCRIPT_DIR/electron/page-area.js" "$$BUNDLE_APP_DIR/electron/page-area.js"
	    cp "$$SCRIPT_DIR/electron/preload.js" "$$BUNDLE_APP_DIR/electron/preload.js"
	    cp "$$SCRIPT_DIR/electron/webview-preload.js" "$$BUNDLE_APP_DIR/electron/webview-preload.js"
	    cp "$$SCRIPT_DIR/winres/icon.png" "$$BUNDLE_APP_DIR/winres/icon.png"
	}
	
	cache_electron_zip() {
	    local zip_name="$$1"
	    local url="$$2"
	    local cached_zip="$$DOWNLOAD_CACHE_DIR/$$zip_name"
	
	    mkdir -p "$$DOWNLOAD_CACHE_DIR"
	    if [[ -s "$$cached_zip" ]]; then
	        info "Using cached Electron runtime $$zip_name" >&2
	        printf '%s\n' "$$cached_zip"
	        return 0
	    fi
	
	    info "Downloading Electron runtime $$zip_name..." >&2
	    curl -L "$$url" -o "$$cached_zip"
	    printf '%s\n' "$$cached_zip"
	}
	
	prepare_embedded_runtime() {
	    local os="$$1"
	    local arch="$$2"
	    local platform_id
	    local zip_name
	    local url
	    local cached_zip
	
	    platform_id="$$(electron_platform_id "$$os" "$$arch")"
	    zip_name="electron-v$${ELECTRON_VERSION}-$${platform_id}.zip"
	    url="https://github.com/electron/electron/releases/download/v$${ELECTRON_VERSION}/$${zip_name}"
	
	    reset_embedded_bundle_dirs
	    stage_embedded_app_files
	
	    cached_zip="$$(cache_electron_zip "$$zip_name" "$$url")"
	    cp "$$cached_zip" "$$BUNDLE_RUNTIME_DIR/$$zip_name"
	    # The ide tools exist only for Linux.
	    if [[ "$$os" == "linux" ]]; then
	        cp "$$SCRIPT_DIR/tools/$$(cli_tools_archive "$$arch")" "$$CLI_TOOLS_DIR/"
	    fi
	    ok "Embedded desktop payload staged for $${os}/$${arch}"
	}
	
	cli_tools_archive() {
	    case "$$1" in
	        amd64) echo "nvim-linux-x86_64.tar.gz" ;;
	        *) echo "nvim-linux-$$1.tar.gz" ;;
	    esac
	}
	
	cleanup_generated_bundle() {
	    reset_embedded_bundle_dirs
	    rm -f "$$SCRIPT_DIR/"*.syso
	}
	
	cleanup_old_releases() {
	    local current_tag="$$1"
	    local old_tag
	    local deleted=0
	
	    info "Removing older GitHub releases and matching remote tags..."
	
	    while IFS=$$'\t' read -r old_tag _; do
	        [[ -z "$$old_tag" || "$$old_tag" == "$$current_tag" ]] && continue
	
	        info "Deleting $${old_tag}..."
	        gh release delete "$$old_tag" --yes --cleanup-tag
	        deleted=$$((deleted + 1))
	    done < <(gh release list --limit 1000)
	
	    if [[ "$$deleted" -eq 0 ]]; then
	        ok "No older releases found"
	    else
	        ok "Removed $${deleted} older release(s)"
	    fi
	}
	
	# ---------------------------------------------------------------------------
	# Pre-flight checks
	# ---------------------------------------------------------------------------
	
	if [[ ! -f "$$VERSION_FILE" ]]; then
	    err "VERSION file not found at $$VERSION_FILE"
	    exit 1
	fi
	
	if ! command -v gh &>/dev/null; then
	    err "GitHub CLI (gh) is required. Install: https://cli.github.com"
	    exit 1
	fi
	
	if ! command -v curl &>/dev/null; then
	    err "curl is required to download Electron runtimes"
	    exit 1
	fi
	
	if [[ ! -f "$$SCRIPT_DIR/package.json" ]]; then
	    err "package.json not found at $$SCRIPT_DIR/package.json"
	    exit 1
	fi
	
	ELECTRON_VERSION="$$(electron_version)"
	if [[ -z "$$ELECTRON_VERSION" ]]; then
	    err "Unable to determine Electron version from package.json"
	    exit 1
	fi
	
	for arch in amd64 arm64; do
	    if [[ ! -f "$$SCRIPT_DIR/tools/$$(cli_tools_archive "$$arch")" ]]; then
	        err "Missing tools/$$(cli_tools_archive "$$arch"); run 'make publish' in the ide project first"
	        exit 1
	    fi
	done
	if ! (cd "$$SCRIPT_DIR/tools" && sha256sum --quiet -c SHA256SUMS); then
	    err "CLI tools in tools/ do not match tools/SHA256SUMS"
	    exit 1
	fi
	
	trap cleanup_generated_bundle EXIT
	
	# ---------------------------------------------------------------------------
	# Read current version and auto-bump patch
	# ---------------------------------------------------------------------------
	
	CURRENT_VERSION=$$(cat "$$VERSION_FILE" | tr -d '[:space:]')
	info "Current version: $$CURRENT_VERSION"
	info "Electron version: $$ELECTRON_VERSION"
	
	IFS='.' read -r MAJOR MINOR PATCH <<< "$$CURRENT_VERSION"
	PATCH=$$((PATCH + 1))
	NEW_VERSION="$${MAJOR}.$${MINOR}.$${PATCH}"
	TAG="v$${NEW_VERSION}"
	
	info "New version:     $$NEW_VERSION"
	
	# ---------------------------------------------------------------------------
	# Build matrix
	# ---------------------------------------------------------------------------
	
	PLATFORMS=(
	    "linux/amd64"
	    "linux/arm64"
	    "darwin/amd64"
	    "darwin/arm64"
	    "windows/amd64"
	)
	
	LDFLAGS="-X $${MODULE}/internal/version.Version=$${NEW_VERSION}"
	
	# ---------------------------------------------------------------------------
	# Dry-run mode
	# ---------------------------------------------------------------------------
	
	if [[ "$$DRY_RUN" == true ]]; then
	    warn "DRY RUN — no changes will be made"
	    echo ""
	    echo "  Version bump:   $$CURRENT_VERSION → $$NEW_VERSION"
	    echo "  Electron:       $$ELECTRON_VERSION"
	    echo "  VERSION file:   $$VERSION_FILE"
	    echo ""
	    echo "  Builds:"
	    for platform in "$${PLATFORMS[@]}"; do
	        OS="$${platform%/*}"
	        ARCH="$${platform#*/}"
	        EXT=""
	        [[ "$$OS" == "windows" ]] && EXT=".exe"
	        TOOLS=""
	        [[ "$$OS" == "linux" ]] && TOOLS=", tools/$$(cli_tools_archive "$$ARCH")"
	        echo "    $${MODULE}-$${OS}-$${ARCH}$${EXT} (self-contained desktop runtime$${TOOLS})"
	    done
	    echo ""
	    echo "  Git commit:     git add VERSION && git commit -m \"$$TAG\""
	    echo "  Git tag:        git tag $$TAG"
	    echo "  Git push:       git push && git push --tags"
	    echo ""
	    echo "  GitHub release: gh release create $$TAG --generate-notes <binaries...>"
	    echo "  Cleanup:        delete older GitHub releases and matching remote tags"
	    echo ""
	    exit 0
	fi
	
	# ---------------------------------------------------------------------------
	# Bump version (first real action)
	# ---------------------------------------------------------------------------
	
	echo "$$NEW_VERSION" > "$$VERSION_FILE"
	ok "VERSION file updated to $$NEW_VERSION"
	
	# ---------------------------------------------------------------------------
	# Cleanup & tidy
	# ---------------------------------------------------------------------------
	
	info "Cleaning up..."
	rm -f "$$SCRIPT_DIR/libro"
	go mod tidy
	# Fingerprint of the code the holder runs (terminals, agent integration,
	# bundled tools); a reload cannot load a change to it. Taken after tidy.
	HOLDER_FILES=("$$SCRIPT_DIR"/go.mod "$$SCRIPT_DIR"/go.sum "$$SCRIPT_DIR"/internal/holder*.go "$$SCRIPT_DIR"/internal/backend_control.go "$$SCRIPT_DIR"/internal/cli_tools.go "$$SCRIPT_DIR"/internal/port.go "$$SCRIPT_DIR"/internal/terminals.go "$$SCRIPT_DIR"/internal/desktop*.go "$$SCRIPT_DIR"/internal/components/terminal*.go "$$SCRIPT_DIR"/internal/components/managed_terminal.go "$$SCRIPT_DIR"/internal/components/agent_*.go "$$SCRIPT_DIR"/internal/components/process_*.go "$$SCRIPT_DIR"/internal/components/ids.go "$$SCRIPT_DIR"/internal/components/util.go "$$SCRIPT_DIR"/tools/*)
	HOLDER=$$(for file in "$${HOLDER_FILES[@]}"; do [[ "$$file" == *_test.go || ! -f "$$file" ]] || cat "$$file"; done | { command -v sha256sum >/dev/null && sha256sum || shasum -a 256; } | cut -c1-12)
	LDFLAGS="$$LDFLAGS -X $${MODULE}/internal/version.Holder=$${HOLDER}"
	ok "Clean"
	
	# ---------------------------------------------------------------------------
	# Build all release targets. Each binary embeds its own Electron runtime zip.
	# ---------------------------------------------------------------------------
	
	rm -rf "$$BUILD_DIR"
	mkdir -p "$$BUILD_DIR"
	
	for platform in "$${PLATFORMS[@]}"; do
	    OS="$${platform%/*}"
	    ARCH="$${platform#*/}"
	    EXT=""
	    [[ "$$OS" == "windows" ]] && EXT=".exe"
	
	    OUTPUT="$${BUILD_DIR}/$${MODULE}-$${OS}-$${ARCH}$${EXT}"
	    info "Building $${OS}/$${ARCH}..."
	
	    prepare_embedded_runtime "$$OS" "$$ARCH"
	
	    # Embed Windows resources if building for Windows and go-winres is available
	    if [[ "$$OS" == "windows" ]] && command -v go-winres &>/dev/null; then
	        (cd "$$SCRIPT_DIR" && go-winres make --product-version="$${NEW_VERSION}" --file-version="$${NEW_VERSION}")
	    fi
	
	    CGO_ENABLED=0 GOOS="$$OS" GOARCH="$$ARCH" \
	        go build -ldflags "$$LDFLAGS" -o "$$OUTPUT" .
	
	    if [[ "$$OS" == "windows" ]]; then
	        rm -f "$$SCRIPT_DIR/"*.syso
	        # Windows then shows the publisher instead of "Unknown publisher"
	        "$$SCRIPT_DIR/scripts/sign-windows.sh" "$$OUTPUT"
	    fi
	done
	
	reset_embedded_bundle_dirs
	ok "All self-contained binaries built in $$BUILD_DIR"
	
	# ---------------------------------------------------------------------------
	# Git commit, tag, and push
	# ---------------------------------------------------------------------------
	
	info "Committing version bump..."
	git add "$$VERSION_FILE"
	git commit -m "$${TAG}"
	git tag "$${TAG}"
	ok "Committed and tagged $${TAG}"
	
	info "Pushing to remote..."
	git push
	git push --tags
	ok "Pushed"
	
	# ---------------------------------------------------------------------------
	# Create GitHub Release
	# ---------------------------------------------------------------------------
	
	info "Creating GitHub release $${TAG}..."
	
	ASSETS=()
	for f in "$$BUILD_DIR"/*; do
	    ASSETS+=("$$f")
	done
	
	gh release create "$${TAG}" "$${ASSETS[@]}" \
	    "--title" "$${TAG}" \
	    "--generate-notes"
	
	ok "GitHub release created: $${TAG}"
	
	cleanup_old_releases "$${TAG}"
	
	# ---------------------------------------------------------------------------
	# Cleanup
	# ---------------------------------------------------------------------------
	
	rm -rf "$$BUILD_DIR"
	ok "Build artifacts cleaned up"
	
	echo ""
	echo "============================================"
	echo "  Release complete"
	echo "  $$CURRENT_VERSION → $$NEW_VERSION"
	echo "  https://github.com/michalCapo/libro/releases/tag/$${TAG}"
	echo "============================================"
	echo ""
