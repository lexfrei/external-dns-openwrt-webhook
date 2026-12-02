# Prerequisites

## Router

- OpenWrt 25.12.6 or newer. The end-to-end tests run against 25.12.6. Older releases, 24.10 included, lack an rpcd security fix that matters for the webhook's login; see [Security](../reference/security.md#supported-openwrt-versions).
- The packages `dnsmasq` (or `dnsmasq-full`), `rpcd`, `uhttpd` and `uhttpd-mod-ubus`. An image with LuCI has all of them. Check with:

    ```sh
    ubus list | grep -E '^(uci|session)$'
    uci get uhttpd.main.ubus_prefix
    ```

    The first command must print `session` and `uci`, the second `/ubus`.

- One configured dnsmasq instance as the DNS server for your clients. Multi-instance routers are unsupported and rejected: unscoped records reach every configured daemon, not just a default one.
- An rpcd login for the webhook, see [Router Setup](../configuration/openwrt.md).

## Network

The webhook pod must reach the router's web port (443 or 80). Nothing else is needed: the webhook never accepts connections from the router.

## Kubernetes

- A cluster with [Helm](https://helm.sh).
- external-dns deployed from the [official chart](https://github.com/kubernetes-sigs/external-dns/tree/master/charts/external-dns). The webhook is built against external-dns v0.24.0, which chart 1.24.0 ships, and its tests drive the v0.24.0 webhook client. Since v0.22.0 external-dns requires `policy` to be set and reads annotations with the `external-dns.kubernetes.io/` prefix.

## What you cannot do

Check [DNS Record Types](../reference/dns-records.md) before you start: TXT, SRV and MX records, wildcard names and TTLs are not supported.
