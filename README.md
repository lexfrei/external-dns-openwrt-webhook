# external-dns-openwrt-webhook

<div align="center">

[![Go Version](https://img.shields.io/github/go-mod/go-version/lexfrei/external-dns-openwrt-webhook)](go.mod)
[![License](https://img.shields.io/badge/license-BSD--3--Clause-blue.svg)](LICENSE)
[![GitHub Release](https://img.shields.io/github/v/release/lexfrei/external-dns-openwrt-webhook)](https://github.com/lexfrei/external-dns-openwrt-webhook/releases)

</div>

Webhook provider for [external-dns](https://github.com/kubernetes-sigs/external-dns) that manages local DNS records on an [OpenWrt](https://openwrt.org) router. It talks to the router over the ubus JSON-RPC endpoint and writes dnsmasq records into `/etc/config/dhcp`.

Full documentation: <https://openwrt-edns.lexfrei.dev>

## How it works

- A and AAAA records become `config domain` sections, one per target. CNAME records become `config cname` sections.
- Every section the webhook creates carries `option external_dns '<owner ID>'`. The webhook reads, changes and deletes only sections with its own owner ID, so records added by hand on the router are never touched.
- A batch of changes is staged in the rpcd session and committed with one `uci apply`. If staging fails, the staged changes are reverted. A network failure after apply is sent may leave its outcome unknown; the next sync reads actual state.

## Requirements

- OpenWrt 25.12.6 or newer with `dnsmasq`, `rpcd`, `uhttpd` and `uhttpd-mod-ubus`; the end-to-end tests run against 25.12.6. Older releases lack an rpcd security fix that matters for the webhook's own login, see [Security](docs/reference/security.md#supported-openwrt-versions).
- An rpcd login with access to the `dhcp` config, see [Router setup](#router-setup).
- external-dns running with `registry: noop` and an explicit `policy`. The webhook is built against external-dns v0.24.0, which chart 1.24.0 ships, and its tests drive the v0.24.0 webhook client.

## Limitations

- Only A, AAAA and CNAME records. TXT, SRV, MX and NS are not supported.
- No wildcard names: A and AAAA records are served from a hosts file, which cannot express them.
- No TTL: dnsmasq does not keep one per record.
- A CNAME has exactly one target, and dnsmasq only follows a CNAME to a name it serves itself.
- Requires one configured dnsmasq instance. Multi-instance routers are unsupported and rejected: records without an `instance` option would reach every daemon, not just a default one.
- An A or AAAA change makes dnsmasq re-read its hosts file without a restart. A CNAME change restarts dnsmasq, which interrupts DNS and DHCP for a moment.
- The webhook rejects requests larger than its independent 32 MiB resource limit with 413, which makes external-dns exit. Reduce the plan per instance or raise the webhook limit in a custom build; the client response-limit flag does not change it.
- A batch is committed whole, never in timed chunks. Install examples give external-dns 120 seconds per request; larger plans may need more. Staging 500 changes took 12.5 seconds on one consumer ARM router, with nonlinear cost growth. See [Batch size](docs/reference/dns-records.md#batch-size).

## Router setup

Run on the router. The ACL is the one in [`hack/rpcd-acl.json`](hack/rpcd-acl.json).

```sh
cat > /usr/share/rpcd/acl.d/external-dns.json <<'EOF'
{
    "external-dns": {
        "description": "external-dns: manage DNS records in the dhcp config",
        "read": {
            "ubus": { "uci": [ "get" ] },
            "uci": [ "dhcp" ]
        },
        "write": {
            "ubus": { "uci": [ "add", "delete", "apply", "revert" ] },
            "uci": [ "dhcp" ]
        }
    }
}
EOF

uci add rpcd login
uci set rpcd.@login[-1].username='external-dns'
uci set rpcd.@login[-1].password="$(uhttpd -m 'YOUR_PASSWORD')"
uci add_list rpcd.@login[-1].read='external-dns'
uci add_list rpcd.@login[-1].write='external-dns'
uci commit rpcd
/etc/init.d/rpcd restart
```

rpcd cannot limit a login to some sections of a config. Write access to `dhcp` covers every dnsmasq and DHCP setting, including options that run scripts, so treat this password like a root password.

## Installation

Deploy external-dns with the official Helm chart and this webhook as a sidecar.

```bash
helm repo add external-dns https://kubernetes-sigs.github.io/external-dns/
kubectl create namespace external-dns-openwrt
kubectl create secret generic openwrt-credentials \
  --namespace external-dns-openwrt \
  --from-literal=password=YOUR_PASSWORD
```

`values.yaml`:

```yaml
provider:
  name: webhook
  webhook:
    image:
      repository: ghcr.io/lexfrei/external-dns-openwrt-webhook
      tag: latest # pin a release tag in production
    env:
      - name: WEBHOOK_OPENWRT_HOST
        value: "https://192.0.2.1"
      - name: WEBHOOK_OPENWRT_USERNAME
        value: external-dns
      - name: WEBHOOK_OPENWRT_PASSWORD
        valueFrom:
          secretKeyRef:
            name: openwrt-credentials
            key: password
      # Only for routers with a self-signed certificate.
      - name: WEBHOOK_OPENWRT_SKIP_TLS_VERIFY
        value: "true"
    livenessProbe:
      httpGet:
        path: /healthz
        port: 8080
    readinessProbe:
      httpGet:
        path: /readyz
        port: 8080
      timeoutSeconds: 10

# Ownership is stored on the router, not in TXT records.
registry: noop
policy: sync
terminationGracePeriodSeconds: 160
extraArgs:
  webhook-provider-read-timeout: 60s
  webhook-provider-write-timeout: 60s
domainFilters:
  - example.com
```

```bash
helm upgrade --install external-dns-openwrt external-dns/external-dns \
  --version 1.24.0 \
  --namespace external-dns-openwrt \
  --values values.yaml
```

Do not set `txtOwnerId` or `txtPrefix`: the router cannot store TXT records, so the TXT registry does not work with this provider.

## Configuration

| Environment variable | Description | Default |
| --- | --- | --- |
| `WEBHOOK_OPENWRT_HOST` | Router URL, for example `https://192.0.2.1` | required |
| `WEBHOOK_OPENWRT_USERNAME` | rpcd login name | required |
| `WEBHOOK_OPENWRT_PASSWORD` | rpcd login password | required |
| `WEBHOOK_OPENWRT_SKIP_TLS_VERIFY` | Skip TLS certificate verification | `false` |
| `WEBHOOK_OPENWRT_OWNER_ID` | Value of the `external_dns` marker option | `external-dns` |
| `WEBHOOK_DOMAIN_FILTER` | Comma-separated domains to manage | all |
| `WEBHOOK_EXCLUDE_DOMAIN_FILTER` | Comma-separated domains to leave alone | none |
| `WEBHOOK_SERVER_HOST` | Webhook API bind address | `localhost` |
| `WEBHOOK_SERVER_PORT` | Webhook API port | `8888` |
| `WEBHOOK_SERVER_WRITE_TIMEOUT` | Longest time the webhook API may take to answer one request, a Go duration; must exceed the external-dns client's read plus write timeout, with margin | `150s` |
| `WEBHOOK_HEALTH_HOST` | Health and metrics bind address | `0.0.0.0` |
| `WEBHOOK_HEALTH_PORT` | Health and metrics port | `8080` |
| `WEBHOOK_LOGGING_LEVEL` | `debug`, `info`, `warn` or `error` | `info` |
| `WEBHOOK_LOGGING_FORMAT` | `json` or `text` | `json` |
| `WEBHOOK_DEBUG_PPROF_ENABLED` | Serve pprof on `127.0.0.1` (not for production) | `false` |
| `WEBHOOK_DEBUG_PPROF_PORT` | pprof port | `6060` |

Several external-dns instances can share one router when each uses its own `WEBHOOK_OPENWRT_OWNER_ID`.

## Development

```bash
go build -o webhook ./cmd/webhook
go test -race ./...
./hack/e2e.sh # boots OpenWrt in a container, needs docker
podman build --tag external-dns-openwrt-webhook:local --file Containerfile .
```

Run locally:

```bash
export WEBHOOK_OPENWRT_HOST="https://192.0.2.1"
export WEBHOOK_OPENWRT_USERNAME="external-dns"
export WEBHOOK_OPENWRT_PASSWORD="YOUR_PASSWORD"
go run ./cmd/webhook
```

## License

BSD-3-Clause, see [LICENSE](LICENSE).

## Author

Aleksei Sviridkin <<f@lex.la>>
