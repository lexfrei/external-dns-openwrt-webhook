# Contributing

## Workflow

1. Fork the repository and create a branch such as `feat/srv-records` or `fix/session-expiry`.
2. Write a failing test first, then the change.
3. Run the checks below.
4. Open a pull request and fill in the template.

## Checks

```bash
go test -race ./...
./hack/e2e.sh
GOTOOLCHAIN=go1.26.6 golangci-lint run --build-tags=e2e ./...
npx markdownlint-cli2 "**/*.md"
```

All of them run in CI and all must pass. Fix lint findings in the code; change the lint configuration only with a reason written next to the change.

## Commits

Use [Conventional Commits](https://www.conventionalcommits.org/): `type(scope): description`, with a body that explains why the change is needed. The diff already shows what changed.

| Type | Use for |
| --- | --- |
| `feat` | New features |
| `fix` | Bug fixes |
| `docs` | Documentation |
| `refactor` | Restructuring without behavior change |
| `test` | Tests |
| `ci`, `build`, `chore` | Tooling and maintenance |

Sign off your commits (`git commit --signoff`).

## Tests

- Fake the router at the wire level: an HTTP server for the ubus client, the one-method `Caller` interface for the provider. Do not add per-method mocks.
- A change that relies on router behavior needs an assertion in `e2e/`. The emulation in the unit tests only knows what we taught it.
- If you change the calls the provider makes, update `hack/rpcd-acl.json`, and the copies of it in the documentation, in the same pull request.

## Adding a record type

1. Find the `/etc/config/dhcp` section that dnsmasq's init script turns into that record, and whether changing it restarts dnsmasq.
2. Parse it in `parseSection`, create it in `sectionsToCreate`, allow it in `supported`.
3. Add unit tests and an end-to-end assertion that the record resolves.
4. Document it in [DNS Record Types](../reference/dns-records.md).

## Reporting issues

Include the webhook version, the OpenWrt version, the external-dns version, and the webhook log. Report security problems privately, see [Security](../reference/security.md#reporting).
