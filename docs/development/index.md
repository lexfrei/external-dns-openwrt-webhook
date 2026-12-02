# Development

- [Development Setup](setup.md): build, test and run locally.
- [Architecture](architecture.md): how the pieces fit together.
- [Testing](testing.md): running the tests, and the contracts they pin.
- [Contributing](contributing.md): what a pull request needs.

```bash
git clone https://github.com/lexfrei/external-dns-openwrt-webhook.git
cd external-dns-openwrt-webhook
go build -o webhook ./cmd/webhook
go test -race ./...
./hack/e2e.sh
```

You need the Go version from `go.mod`, and docker for the end-to-end tests. A router is not required: the end-to-end tests boot OpenWrt in a container.
