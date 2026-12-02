# AGENTS.md

Guidance for AI coding agents working in this repository. Commits and pull requests follow [CONTRIBUTING.md](CONTRIBUTING.md); read it before committing.

## Working principles

- **A causal claim needs a mechanism.** A failure that appeared after a commit, a bump or a rerun was not thereby caused by it, and matching symptoms prove nothing. Back a root cause with a log line, a reproducer, a bisect or a ruled-out alternative; without one, name at least two hypotheses and what would tell them apart. Check whether a problem predates the change before tying it to the change.
- **Verify, do not recall.** Versions, CLI flags, API fields, rpcd and uci behaviour and defaults drift faster than a model's training data. Check the upstream source, the documentation at the pinned version, or `--help` before writing code or advice that depends on them. When a problem is not solved after two attempts, stop and research it instead of trying a third variation.
- **Long flag names.** Commands in docs, scripts, CI and PR text spell options out (`--request`, `--header`, `--file`), so that a reader does not need to know what a short flag means to that tool. An option with no long form is the only exception.
- **Respect the reader's time.** Lead with the answer or decision. Cut formalities, filler and repeated conclusions; put necessary detail after a short summary.
- **Public text.** Everything that reaches GitHub (commits, PR and issue bodies, review comments, code comments, docs) is in English. It names no private infrastructure (router addresses, hostnames, internal domains) and none of an agent's private tooling.
- **A bug fix comes with a regression test** that fails without the fix and exercises the behaviour, not just a single field.

## Project overview

A webhook provider for [external-dns](https://github.com/kubernetes-sigs/external-dns) that manages dnsmasq records on OpenWrt routers. It talks to the router's ubus JSON-RPC endpoint (uhttpd-mod-ubus and rpcd) and edits `/etc/config/dhcp` through the rpcd `uci` object.

| Path | Contents |
| --- | --- |
| `cmd/webhook/` | Entry point: configuration, servers, graceful shutdown |
| `internal/ubus/` | ubus JSON-RPC client: login, session renewal, `StatusError` with `ErrNotFound`, `ErrNoData`, `ErrPermissionDenied` |
| `internal/provider/` | `Records`, `ApplyChanges`, `AdjustEndpoints`; depends only on the `Router` interface (`Call` plus `Session` for a batch) |
| `internal/webhookserver/` | external-dns webhook API, `localhost:8888` by default |
| `internal/healthserver/` | `/healthz`, `/readyz`, `/metrics`, `0.0.0.0:8080` by default |
| `internal/config/` | Viper configuration, every variable prefixed with `WEBHOOK_` |
| `internal/dnsmetrics/` | Prometheus metrics |
| `internal/middleware/` | HTTP request logging |
| `api/webhook/`, `api/health/` | OpenAPI specs and the oapi-codegen output `generated.go` |
| `e2e/` | End-to-end tests (build tag `e2e`) against OpenWrt in a container |
| `hack/` | `e2e.sh`, `generate.sh` and the rpcd ACL `rpcd-acl.json` |
| `docs/` | Documentation site (MkDocs); `docs/development/` covers setup and architecture |

## Commands

```bash
go build -o webhook ./cmd/webhook
go test -race ./...
./hack/e2e.sh                          # needs docker; runs OpenWrt 25.12.6, OPENWRT_VERSION overrides it
GOTOOLCHAIN=go1.27.4 go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run --build-tags=e2e ./...
npx --yes markdownlint-cli2 "**/*.md"
```

Lint with the golangci-lint version pinned in `.github/workflows/pr.yaml` and the Go toolchain from `go.mod`; a different version reports a different set of findings. Fix findings in the code; change `.golangci.yaml` only with the reason written next to the change. There is no Makefile.

Regenerate both `api/*/generated.go` files after changing an `api/*/openapi.yaml`. The generator is the oapi-codegen tool pinned in `go.mod`, so its version and the toolchain that builds it are fixed; CI runs the same script and fails on any difference:

```bash
./hack/generate.sh
```

## Invariants

- **Ownership.** Every section the provider creates carries `option external_dns '<owner ID>'`. The provider returns, updates and deletes only sections with its own owner ID and never writes anything else in `dhcp`. It reads the other `cname` sections only to refuse a CNAME that would conflict with them.
- **One commit per batch.** `ApplyChanges` stages all `uci delete` and `uci add` calls in the rpcd session and commits them with a single `uci apply` (`rollback: false`), so dnsmasq reloads once per batch. When staging or the apply fails it calls `uci revert`, so a staged delta never leaks into the next batch. Each batch runs in its own rpcd session and never logs in again inside it: losing the session mid-batch is an error, not a retry. A batch that would write nothing opens no session, and `uci apply` is never called with nothing staged.
- **Record types.** Only A, AAAA (one `domain` section per target) and CNAME (one `cname` section, one target) are supported. No TXT or other types, no wildcards, no TTL. Names and CNAME targets are RFC 1123 host names plus `_`; records with a set identifier are not supported. `AdjustEndpoints` drops anything else with a warning and clears TTLs and provider-specific properties.
- **One place decides what is written.** `AdjustEndpoints` filters each endpoint on its own and never reads the router. `ApplyChanges` decides everything else inside the batch session: it leaves out a record it will not write, logs it and counts it in `records_refused_total`, and commits the rest; among conflicting CNAMEs of one batch the first wins; a refused update keeps its old record. It fails a batch only when the router or the session does.
- **dnsmasq keeps starting.** A batch never adds a `cname` section that forms a loop or repeats an alias among the `cname` sections committed when it reads `dhcp`, read the way dnsmasq reads them; dnsmasq refuses to start with either. This holds per instance: concurrent writers (another instance of this webhook, LuCI, the uci CLI) can together commit a loop or duplicate alias that neither would alone, so instances sharing a router must not publish CNAMEs whose alias or target is a name another instance manages.
- **Single-instance scope.** Deploy on a router with one configured dnsmasq instance. Records and ApplyChanges reject a config with more than one `dnsmasq` section, rechecking inside the mutation session before staging. Unscoped records belong to every daemon, not a default one. Zero sections is an inert config, not multiple instances, and is allowed but serves no DNS. This is validation, not isolation from unrelated writers.
- **No TXT registry.** external-dns must run with `registry: noop`; ownership lives on the router.
- **Minimal ACL.** `hack/rpcd-acl.json` is the minimum the provider needs. `hack/e2e.sh` installs that file and the docs quote it; a change to the calls the provider makes updates all of them in the same pull request.
- **Error contract.** The external-dns v0.24.0 webhook client retries only 500 to 510, on its next sync. Any other status, 429 and 413 included, and a request that outlives its read plus write timeout make external-dns exit, and it sends the same request again after the restart. Return a 4xx only for a request that can never succeed, enforce the webhook's independent 32 MiB request resource limit, and stage and commit the entire admitted batch together. Install examples set each external-dns client timeout to 60s (120s combined); the webhook write timeout, `WEBHOOK_SERVER_WRITE_TIMEOUT`, defaults to 150s and must exceed the sum of the client's read and write timeouts, with margin. Larger plans require sizing both budgets, not partial commits.
- **Generated code.** Do not edit `api/*/generated.go` by hand.

## Tests

- New tests go in external `_test` packages.
- Fake the router at the wire level: an `httptest` server for the ubus client, the `Router` interface with the in-memory `uci` emulation for the provider. No per-method mocks.
- Behaviour the design relies on (records resolve through dnsmasq, foreign sections stay untouched, ACL scope) gets an assertion in `e2e/`, because the unit-test emulation only knows what it was taught.

## Prose formatting

Markdown files and everything published to GitHub (PR bodies, issue bodies, review comments, release notes) use one continuous line per paragraph and per list item; the renderer wraps. Line breaks stay where they carry meaning: code fences, list items, tables, headings. Commit messages are the exception: wrap the body at about 72 columns.

## What not to do

- Do not edit `api/*/generated.go` or `go.sum` by hand; use `./hack/generate.sh` and `go get` / `go mod tidy`.
- Do not add a third-party router or OpenWrt client library; `internal/ubus` is the client.
- Do not widen `hack/rpcd-acl.json` beyond what the provider calls.
- Do not disable a linter or a test to make CI pass.
- Do not push to `master` or force-push it.
- Do not credit an AI model or vendor by name, or add a session URL, anywhere; see [CONTRIBUTING.md](CONTRIBUTING.md#ai-attribution).
- Do not hard-wrap prose in markdown or on GitHub.
