# Development Setup

## Build

```bash
go build -o webhook ./cmd/webhook
```

The container build injects the version:

```bash
go build -ldflags "-X main.Version=1.2.3 -X main.Gitsha=abc123" ./cmd/webhook
```

## Unit tests

```bash
go test -race ./...
```

Unit tests need nothing but Go. The router is emulated: the ubus client is tested against an HTTP server that speaks the ubus JSON-RPC protocol, and the provider against an in-memory `uci` object that stages changes the way rpcd does.

## End-to-end tests

```bash
./hack/e2e.sh
```

The default is OpenWrt 25.12.6, the oldest supported release. `OPENWRT_VERSION` selects another release for a one-off check; 24.10 is not supported, see [Security](../reference/security.md#supported-openwrt-versions).

The script starts the official `openwrt/rootfs` image in a privileged container, installs the ACL from `hack/rpcd-acl.json`, creates an rpcd login and runs the tests in `e2e/` against it. The tests create, update and delete records through the provider and resolve them through the router's dnsmasq. It needs docker and picks the x86-64 or arm64 image for your machine.

## Lint

CI runs golangci-lint v2.15.0. Use the same version, with the Go toolchain from `go.mod` and the `e2e` build tag:

```bash
GOTOOLCHAIN=go1.27.4 golangci-lint run --build-tags=e2e ./...
```

Markdown is checked with markdownlint:

```bash
npx markdownlint-cli2 "**/*.md"
```

## Run against a router

```bash
export WEBHOOK_OPENWRT_HOST="https://192.0.2.1"
export WEBHOOK_OPENWRT_USERNAME="external-dns"
export WEBHOOK_OPENWRT_PASSWORD="YOUR_PASSWORD"
export WEBHOOK_OPENWRT_OWNER_ID="dev"
export WEBHOOK_LOGGING_LEVEL="debug"
export WEBHOOK_LOGGING_FORMAT="text"
go run ./cmd/webhook
```

Use an owner ID of your own so that you never touch records of a real deployment. Then talk to the webhook the way external-dns does:

```bash
media='application/external.dns.webhook+json;version=1'

curl --silent --header "Accept: $media" http://localhost:8888/records

curl --silent --request POST http://localhost:8888/records \
  --header "Content-Type: $media" \
  --data '{"create":[{"dnsName":"test.example.com","recordType":"A","targets":["192.0.2.10"]}]}'

curl --silent --request POST http://localhost:8888/records \
  --header "Content-Type: $media" \
  --data '{"delete":[{"dnsName":"test.example.com","recordType":"A","targets":["192.0.2.10"]}]}'
```

## Container image

```bash
podman build --tag external-dns-openwrt-webhook:local --file Containerfile .
```

## Documentation

```bash
python3 -m venv .venv
.venv/bin/pip install --requirement requirements-docs.txt
.venv/bin/mkdocs serve
```

The `Documentation` workflow deploys GitHub Pages only from `master`, so the `github-pages` environment must allow deployments from `master`; tags need no policy there. A release tag builds its version into the `gh-pages` branch and dispatches a run on `master` to publish it, because Pages does not serve a deployment made from a tag for a commit it has already deployed. A release takes the `latest` alias, the default version of the site, only when no published release is newer; a pre-release (`v1.0.0-rc1`) is published under its own version without an alias. A manual run of the workflow on `master` with `version` set to a release rebuilds that release from its tag `v<version>` and fails if the tag does not exist; `dev` builds `master`.

## Generated code

`api/*/generated.go` is generated from the OpenAPI specs next to it with oapi-codegen, the version pinned as a tool in `go.mod`. Regenerate both files with:

```bash
./hack/generate.sh
```

The output depends on the generator's version and on the Go toolchain that builds it, which is why both come from `go.mod`. CI runs the script and fails if the committed files differ.
