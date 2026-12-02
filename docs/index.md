# external-dns-openwrt-webhook

Webhook provider for [external-dns](https://github.com/kubernetes-sigs/external-dns) that manages local DNS records on an [OpenWrt](https://openwrt.org) router. It talks to the router over the ubus JSON-RPC endpoint and writes dnsmasq records into `/etc/config/dhcp`.

## What it does

- Creates A, AAAA and CNAME records on the router from Kubernetes resources.
- Marks every section it creates with an owner ID and never touches anything else in the router config.
- Commits a batch of changes with one `uci apply` and reverts the batch if any step fails.
- Exposes health probes and Prometheus metrics.

## Where to go

- [Quick Start](getting-started/quickstart.md): a working setup from scratch.
- [Router Setup](configuration/openwrt.md): the rpcd ACL and login the webhook needs.
- [Environment Variables](configuration/environment.md): every setting.
- [DNS Record Types](reference/dns-records.md): what is supported and how it is stored.
- [Troubleshooting](guides/troubleshooting.md): errors and what they mean.

## Requirements

| Component | Version | Notes |
| --- | --- | --- |
| OpenWrt | 25.12.6 or newer | The end-to-end tests run against 25.12.6; older releases lack an rpcd security fix, see [Security](reference/security.md#supported-openwrt-versions) |
| external-dns | v0.24.0 (chart 1.24.0) | The version the webhook is built against and whose webhook client its tests drive; must run with `registry: noop` and an explicit `policy` |

## Limitations

- Only A, AAAA and CNAME records.
- No wildcard names and no TTLs.
- A CNAME change restarts dnsmasq; an A or AAAA change does not.

Details are in [DNS Record Types](reference/dns-records.md).

## License

[BSD-3-Clause](https://github.com/lexfrei/external-dns-openwrt-webhook/blob/master/LICENSE).
