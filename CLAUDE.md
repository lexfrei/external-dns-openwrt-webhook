# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

This is an external-dns webhook provider for OpenWrt routers. It manages dnsmasq records in `/etc/config/dhcp` over the router's ubus JSON-RPC endpoint (uhttpd-mod-ubus + rpcd).

**Key technologies:**

- Go (version in `go.mod`)
- OpenAPI code generation (oapi-codegen) with the standard library `net/http` router
- Own ubus JSON-RPC client in `internal/ubus` (no third-party router client)
- External DNS types: sigs.k8s.io/external-dns
- Structured logging with slog
- Prometheus metrics

## Build and Development Commands

### Building

```bash
# Build the webhook binary
go build -o webhook ./cmd/webhook

# Build with version information (used in the container build)
go build -ldflags "-s -w -X main.Version=v1.0.0 -X main.Gitsha=abc123" -trimpath ./cmd/webhook
```

### Testing

```bash
# Run all unit tests
go test ./...

# Run tests with race detection and coverage (CI standard)
go test -v -race -coverprofile=coverage.out -covermode=atomic ./...

# Run a specific test
go test -v -run TestApplyChanges_FailureRevertsStagedChanges ./internal/provider/

# End-to-end tests against OpenWrt booted in a container (needs docker)
./hack/e2e.sh
OPENWRT_VERSION=24.10.8 ./hack/e2e.sh
```

### Linting

CI pins golangci-lint v2.13.2 (see `.github/workflows/pr.yaml`). Run the same version locally, with the Go toolchain from `go.mod` and the `e2e` build tag so the e2e test is linted too. A newer golangci-lint enables linters the config does not account for, and an older one cannot read packages built by a newer Go.

```bash
GOTOOLCHAIN=go1.26.6 golangci-lint run --build-tags=e2e ./...
```

**CRITICAL:** ALL linting errors must be fixed before pushing. See `.golangci.yaml` for configuration. Notable settings:

- Function length limit: 60 lines/statements (funlen)
- Cyclomatic complexity: 15 (gocyclo, cyclop)
- Minimum variable name length: 3 characters (varnamelen)
- All linters are enabled by default; the disabled ones are listed at the top of `.golangci.yaml`

### Running Locally

```bash
export WEBHOOK_OPENWRT_HOST="https://192.0.2.1"
export WEBHOOK_OPENWRT_USERNAME="external-dns"
export WEBHOOK_OPENWRT_PASSWORD="YOUR_PASSWORD"
export WEBHOOK_LOGGING_LEVEL="debug"

go run ./cmd/webhook

# The webhook listens on:
# - localhost:8888 - webhook API endpoints
# - 0.0.0.0:8080 - health/metrics endpoints (/healthz, /readyz, /metrics)
```

### Container Operations

```bash
# Build container image (use podman, not docker)
podman build --tag external-dns-openwrt-webhook:local --file Containerfile .

# Run container locally
podman run --rm \
  --env WEBHOOK_OPENWRT_HOST="https://192.0.2.1" \
  --env WEBHOOK_OPENWRT_USERNAME="external-dns" \
  --env WEBHOOK_OPENWRT_PASSWORD="YOUR_PASSWORD" \
  --env WEBHOOK_SERVER_HOST="0.0.0.0" \
  --publish 8888:8888 \
  --publish 8080:8080 \
  external-dns-openwrt-webhook:local
```

## Git Workflow and Commit Standards

### Commit Message Format

Use **Semantic Commit Messages** with an attribution trailer:

**Format:**

```text
type(scope): brief description of changes

Optional longer explanation of what was changed and why.

Assisted-by: LLM
```

**IMPORTANT**: `Assisted-by: LLM` is the only attribution, and only in commit messages. No attribution in PR descriptions, comments, documentation or code.

**Types:**

- `feat`: New features
- `fix`: Bug fixes
- `docs`: Documentation changes
- `style`: Code style changes (formatting, etc.)
- `refactor`: Code refactoring
- `test`: Adding/updating tests
- `chore`: Maintenance tasks
- `ci`: CI/CD pipeline changes
- `perf`: Performance improvements
- `build`: Build system changes

**Level of Detail:**

- **Avoid excessive technical details** - the diff shows WHAT changed, commit/PR should explain WHY
- Focus on high-level changes and their purpose, not implementation specifics
- Bad example: "Modified jq command to output `-t` and tag on separate lines using `\"-t\", .` syntax"
- Good example: "Fix bash array construction in manifest creation"
- Bad example: "Replaced `find . -type f` with glob pattern `*` for cleaner digest file iteration"
- Good example: "Improve digest file handling"
- Excessive technical details increase cognitive load and obscure the actual purpose
- Code review shows implementation details - commit message should explain the change rationale

### Pull Request Standards

When creating Pull Requests, follow these strict guidelines:

1. **ALWAYS create PR in DRAFT mode by default**
   - Use `gh pr create --draft` flag to create draft PR
   - **ALWAYS show PR text to user BEFORE creating** - ask for approval
   - **ALL PR content MUST be in English** (title, description, all text)
   - Exception: User explicitly requests non-draft PR

2. **Search for PR template**
   - Before creating PR: search `.github/` directory for pull request templates
   - Templates may be: `pull_request_template.md`, `PULL_REQUEST_TEMPLATE.md`, or in `.github/PULL_REQUEST_TEMPLATE/`

3. **Verify template requirements**
   - Ensure ALL template requirements are actually fulfilled (tests, linters, documentation, etc.)
   - Do NOT check boxes that are not truly completed
   - If requirements cannot be met, explain why in PR description

4. **Create PR body from template**
   - Use the complete template structure
   - Do NOT remove sections from the template
   - Fill ALL sections completely and accurately
   - Keep all checkboxes and checklists from template

5. **PR Title format**
   - MUST follow semantic commit format: `type(scope): title`
   - Examples:
     - `feat(api): add user authentication endpoint`
     - `fix(ui): correct button alignment on mobile`
     - `ci(workflows): optimize container builds with native ARM64 runners`
   - Scope should be specific and meaningful
   - Title should be concise and descriptive

6. **PR Body content guidelines**
   - Do NOT mention specific commit hashes or commit messages
   - Focus on WHAT changed and WHY, not HOW (commits show HOW)
   - **Avoid excessive technical details** - diff shows implementation, PR explains purpose
   - Describe changes at a high level, not line-by-line code changes
   - Example: Instead of "Modified jq to output -t and tag separately", write "Fix manifest creation"
   - Avoid specific performance numbers unless essential (e.g., "A is 81% better than B" - too specific!)
   - Use general terms: "significantly faster", "improved performance", "reduced build time"
   - Be technical and factual, avoid marketing language
   - Exception: Specific numbers are OK for breaking changes, API changes, or when precision matters

7. **Technical accuracy**
   - Describe changes accurately and completely
   - Include all significant modifications
   - Mention breaking changes explicitly
   - Reference related issues if applicable

## Architecture

### Entry Point

- `cmd/webhook/main.go` - Application entry point, server initialization, graceful shutdown

### Core Components

**ubus client** (`internal/ubus/`)

- `client.go` - JSON-RPC client for `POST /ubus`. Logs in on demand and repeats a call once after a fresh login, because rpcd reports an expired session and a missing ACL the same way
- A non-zero ubus status is returned as `ubus.StatusError`; callers match `ErrNotFound`, `ErrNoData`, `ErrPermissionDenied` with `errors.Is`

**Provider Layer** (`internal/provider/`)

- `interface.go` - `DNSProvider` interface used by the HTTP servers
- `provider.go` - OpenWrt provider: `Records()`, `ApplyChanges()`, `AdjustEndpoints()`
- Depends only on the one-method `Caller` interface, so tests run against an in-memory emulation of the rpcd `uci` object

**Configuration** (`internal/config/`)

- `config.go` - Viper-based configuration with explicit environment variable binding
- All env vars are prefixed with `WEBHOOK_` (e.g. `openwrt.host` is `WEBHOOK_OPENWRT_HOST`)

**HTTP Servers** (`internal/webhookserver/`, `internal/healthserver/`)

- Separate servers for the webhook API (localhost:8888) and health/metrics (0.0.0.0:8080)
- OpenAPI-generated handlers from `api/webhook/openapi.yaml` and `api/health/openapi.yaml`
- Generated code in `api/*/generated.go` (do NOT edit manually)

**Metrics** (`internal/dnsmetrics/`)

- `metrics.go` - Prometheus metrics in the `external_dns_openwrt` namespace: `dns_operations_total`, `dns_operation_duration_seconds`, `dns_records_managed`, `dns_changes_applied`, `readiness_cache_hits_total`, `readiness_cache_misses_total`, `readiness_cache_age_seconds`

### Important Implementation Details

**Record model:**

- A and AAAA: one `config domain` section per target (`name`, `ip`). CNAME: one `config cname` section (`cname`, `target`)
- Nothing else is supported: no TXT/SRV/MX/NS, no wildcard names, no TTL, one target per CNAME, default dnsmasq instance only. `AdjustEndpoints` drops such endpoints with a warning and zeroes TTLs so external-dns does not plan the same change forever

**Ownership:**

- Every created section carries `option external_dns '<owner ID>'`; the provider reads and deletes only sections with its own owner ID
- There is no TXT registry: external-dns must run with `registry: noop`

**Applying changes:**

- rpcd stages `uci add`/`uci delete` per session. A batch is staged and then committed with one `uci apply` (`rollback: false`), so dnsmasq reloads once per batch
- On any failure the provider calls `uci revert`; a staged delta must not leak into the next batch
- `uci apply` with nothing staged returns "no data", which is treated as success
- The provider serializes batches with a mutex because the client shares one rpcd session
- `domain` sections end up in a hosts file, so an A/AAAA change costs dnsmasq a re-read. `cname` sections end up in the dnsmasq config file, so a CNAME change restarts dnsmasq

**Router ACL:**

- `hack/rpcd-acl.json` is the ACL the provider needs. The e2e script installs this same file and the docs quote it; change all of them together
- rpcd cannot narrow access below a config file, so the login can change any `dhcp` setting

**Error Handling:**

- Uses cockroachdb/errors for error wrapping with stack traces

**External-DNS Retry Behavior:**

- External-dns ONLY retries on 5xx (server errors) and 429 (Too Many Requests)
- 4xx errors (client errors) are NOT retried - considered permanent failures
- Request body limit: 5MB; larger requests get 413

**Negotiate response:**

- external-dns decodes the negotiate body into `endpoint.DomainFilter` (`include`/`exclude` keys), which differs from the `Filters` schema in `api/webhook/openapi.yaml`. The handler encodes the `DomainFilter` itself; a handler test pins this

## Code Generation

```bash
# API definitions are in api/*/openapi.yaml, generated code in api/*/generated.go.
# Run from the repository root; the output path in the config is relative to it.
go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.5.1 \
  --config api/health/.oapi-codegen.yaml api/health/openapi.yaml
```

## Configuration

**Required environment variables:**

- `WEBHOOK_OPENWRT_HOST` - Router URL, e.g. `https://192.0.2.1`
- `WEBHOOK_OPENWRT_USERNAME` - rpcd login name
- `WEBHOOK_OPENWRT_PASSWORD` - rpcd login password

**Optional environment variables:**

- `WEBHOOK_OPENWRT_SKIP_TLS_VERIFY` - Skip TLS verification (default: false)
- `WEBHOOK_OPENWRT_OWNER_ID` - Value of the `external_dns` marker option (default: "external-dns")
- `WEBHOOK_DOMAIN_FILTER` - Comma-separated domains to manage (default: all)
- `WEBHOOK_EXCLUDE_DOMAIN_FILTER` - Comma-separated domains to exclude
- `WEBHOOK_SERVER_HOST` - Webhook bind address (default: "localhost")
- `WEBHOOK_SERVER_PORT` - Webhook port (default: "8888")
- `WEBHOOK_HEALTH_HOST` - Health server bind address (default: "0.0.0.0")
- `WEBHOOK_HEALTH_PORT` - Health server port (default: "8080")
- `WEBHOOK_LOGGING_LEVEL` - Log level: debug, info, warn, error (default: "info")
- `WEBHOOK_LOGGING_FORMAT` - Log format: json, text (default: "json")
- `WEBHOOK_DEBUG_PPROF_ENABLED` - Enable pprof profiling (default: false, DO NOT use in production)
- `WEBHOOK_DEBUG_PPROF_PORT` - pprof port (default: "6060")

## CI/CD Workflows

**PR Workflow** (`.github/workflows/pr.yaml`):

1. Security scan, golangci-lint and markdownlint
2. Unit tests with race detection and coverage
3. End-to-end tests against OpenWrt 24.10 and 25.12 containers
4. Build multi-arch containers (linux/amd64, linux/arm64) on native runners
5. Push the PR image to `ttl.sh/external-dns-openwrt:pr-<number>-1d` (expires after a day) and comment on the PR

**Release Workflow** (`.github/workflows/release.yaml`):

- Triggered on version tags
- Builds, publishes and signs release containers at `ghcr.io/lexfrei/external-dns-openwrt-webhook`

**Docs Workflows** (`docs.yaml`, `docs-validate.yaml`):

- Validate with markdownlint and `mkdocs build --strict` on PRs; deploy the site from `master`

## Testing Strategy

- `internal/ubus/client_test.go` - Client tests against an `httptest` emulation of the ubus endpoint
- `internal/provider/provider_test.go` - Provider tests against an in-memory `uci` emulation with rpcd staging semantics
- `internal/webhookserver/server_test.go` - Handler tests that build requests and read responses with the external-dns types
- `internal/config/config_test.go` - Environment binding and validation
- `internal/healthserver/server_test.go` - Readiness cache
- `e2e/e2e_test.go` (build tag `e2e`) - Provider against a real OpenWrt in a container; resolves records through the router's dnsmasq

**Test conventions:**

- New tests go in external `_test` packages
- Fake the router at the wire level (HTTP or `Caller`), not with per-method mocks
- A behaviour the design relies on (no dnsmasq restart on address changes, ACL scope, untouched foreign sections) gets an e2e assertion

## Dependencies

**Key external dependencies:**

- `sigs.k8s.io/external-dns` - External DNS types and interfaces
- `github.com/oapi-codegen/runtime`, `github.com/getkin/kin-openapi` - Runtime for the generated HTTP handlers
- `github.com/prometheus/client_golang` - Prometheus metrics
- `github.com/spf13/viper` - Configuration management
- `github.com/cockroachdb/errors` - Enhanced error handling
- `golang.org/x/sync` - singleflight for the readiness cache

## Common Development Patterns

**Adding a new DNS record type:**

1. Check which `/etc/config/dhcp` section dnsmasq's init script turns into that record, and whether a change to it restarts dnsmasq
2. Parse it in `parseSection()` and create it in `sectionsToCreate()`; extend `supported()`
3. Add provider tests and an e2e assertion that the record resolves
4. Update the record documentation

**Adding new metrics:**

1. Define the metric in `internal/dnsmetrics/metrics.go`
2. Register it in `Register()`
3. Update it in the appropriate provider method

**Adding new configuration:**

1. Add a field to the config struct in `internal/config/config.go`
2. Add a `BindEnv()` call for the environment variable
3. Add a default in `setDefaults()`
4. Add validation in `validate()` if required
5. Add a case to `config_test.go` and document it in README.md and `docs/configuration/environment.md`

## Container Image

**Build process:**

- Multi-stage build using golang:1.26-alpine
- Binary compressed with UPX (--best --lzma)
- Final image FROM scratch (minimal attack surface)
- Runs as nobody (65534) for security
- Includes only binary and CA certificates

**Image location:**

- Releases: `ghcr.io/lexfrei/external-dns-openwrt-webhook:<version>` and `:latest`
- PR images: `ttl.sh/external-dns-openwrt:pr-<number>-1d`

## Release Process

### Versioning Strategy

Follow Semantic Versioning (semver) with pre-1.0 conventions:

**Version format: `v{MAJOR}.{MINOR}.{PATCH}`**

- **0.0.x → 0.0.(x+1)** - Patch releases (bug fixes, minor improvements)
- **0.0.x → 0.(y+1).0** - Minor releases (new features, significant improvements, dependency updates)
- **0.x.y → (x+1).0.0** - Major releases (breaking changes, significant API changes)

**Version decision criteria:**

- Bug fixes only → PATCH bump
- New features, performance improvements, or dependency updates → MINOR bump
- Breaking changes or major API changes → MAJOR bump

### Release Notes Style

Release notes must follow the established project format for consistency.

**Structure:**

```markdown
Brief introduction (1-2 sentences about the release focus)

## What's New

**Feature/Improvement Category 1**
- Bullet point describing improvement
- Another bullet point with details
- Focus on user-visible benefits

**Feature/Improvement Category 2**
- Similar format
- Group related changes together

**Dependency Updates**
- List dependency version changes
- Include key improvements from updated dependencies

## Breaking Changes
None. (or list specific breaking changes)

**Full Changelog**: https://github.com/lexfrei/external-dns-openwrt-webhook/compare/vX.Y.Z...vA.B.C
```

**Style guidelines:**

- **Introduction**: One brief sentence about the release theme/focus
- **Category headers**: Bold, descriptive (e.g., "Performance Optimizations", "Memory Leak Fix", "Enhanced Capacity")
- **Bullet points**: Focus on user-visible impact, not implementation details
- **Technical but accessible**: Explain WHAT changed and WHY, not HOW
- **Group by theme**: Performance, observability, reliability, capacity, etc.
- **Breaking changes section**: Always include, even if "None"
- **Full changelog link**: Always include comparison link to previous version
- **Language**: Professional, factual, avoid marketing language
- **Avoid specifics**: General terms like "significantly faster" instead of "81% faster"

**Example categories used:**

- Memory Leak Fix
- Performance Optimizations
- Enhanced Capacity
- Observability Improvements
- Reliability Improvements
- HTTP Request Logging
- Readiness Probe Optimization
- Batch Operation Performance
- Dependency Updates

### Release Workflow

**Prerequisites:**

- All changes merged to master branch
- All tests passing
- All linters passing
- GPG signing configured

**Steps:**

1. **Determine version number**

   ```bash
   # Check last tag
   git tag --list --sort=-v:refname | head -5

   # Analyze changes since last release
   git log v{LAST_VERSION}..HEAD --oneline
   gh pr view {PR_NUMBER} --json title,body,commits
   ```

2. **Prepare release notes**
   - Review merged PRs and commits
   - Follow release notes style (see above)
   - Group changes by category
   - Focus on user impact
   - Review previous releases for consistency: `gh release view v{VERSION}`

3. **Create signed tag**

   ```bash
   # CRITICAL: ALWAYS use --sign flag, NEVER use --annotate
   git tag --sign v{VERSION} --message "$(cat <<'EOF'
   v{VERSION} - Brief Release Title

   Brief introduction sentence about the release.
   EOF
   )"

   # Verify tag was created
   git tag --list v{VERSION} --format='%(refname:short) - %(subject)'
   ```

4. **Push tag**

   ```bash
   git push origin v{VERSION}
   ```

5. **Wait for CI**
   - Release workflow triggers automatically on tag push
   - Builds multi-arch containers (linux/amd64, linux/arm64)
   - Creates GitHub release with auto-generated notes
   - Monitor: `gh run list --workflow=release.yaml`

6. **Update release notes**

   ```bash
   # After CI creates release, update with prepared release notes
   gh release edit v{VERSION} --notes "$(cat <<'EOF'
   [Paste prepared release notes here]
   EOF
   )"

   # Verify release
   gh release view v{VERSION}
   ```

**Important reminders:**

- ALWAYS sign tags with `--sign` flag (GPG signing required)
- NEVER use `--annotate` or `-a` flags (creates unsigned tags)
- Release notes must be in English (public content requirement)
- Tag message can be brief, detailed notes go in GitHub release
- CI handles container building and initial release creation
- Final step is updating release text with proper formatted notes
