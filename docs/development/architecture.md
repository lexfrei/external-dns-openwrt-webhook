# Architecture

```mermaid
flowchart LR
    ED[external-dns] -->|webhook API, localhost:8888| WS[webhookserver]
    K[kubelet, Prometheus] -->|:8080| HS[healthserver]
    WS --> P[provider]
    HS --> P
    P --> U[ubus client]
    U -->|POST /ubus| R[rpcd on the router]
    R --> UCI["/etc/config/dhcp"]
    UCI --> D[dnsmasq]
```

## Packages

| Package | Role |
| --- | --- |
| `cmd/webhook` | Wiring, the two HTTP servers, graceful shutdown |
| `internal/config` | Settings from environment variables and an optional config file |
| `internal/webhookserver` | The external-dns webhook API; converts between wire types and external-dns types |
| `internal/healthserver` | Liveness, cached readiness, metrics |
| `internal/provider` | The mapping between DNS records and uci sections |
| `internal/ubus` | JSON-RPC client for the router's ubus endpoint |
| `internal/dnsmetrics` | Prometheus metrics |
| `api/` | OpenAPI specs and the handlers generated from them |

## ubus client

The router exposes ubus over HTTP at `/ubus` (uhttpd-mod-ubus), and rpcd authorizes each call against the ACLs of the session. The client logs in on the first call and keeps the session. rpcd answers an expired session and a missing permission the same way, so on a permission error the client logs in again and repeats the call once.

## Record model

| DNS record | uci section | Options |
| --- | --- | --- |
| A, AAAA | `config domain`, one per target | `name`, `ip` |
| CNAME | `config cname` | `cname`, `target` |

Each section also carries `external_dns` with the owner ID. Reading records means reading the whole `dhcp` config once, keeping the sections with the right owner ID, and grouping them by name and type.

## Applying changes

rpcd does not write uci changes straight to the config. It stages them per session, and `uci apply` commits everything staged. The provider uses that to make a batch atomic:

1. Read the owned sections.
2. Stage a `uci delete` for every section that belongs to a deleted or updated record.
3. Stage a `uci add` for every target of a created or updated record.
4. Commit with one `uci apply`.

If any step fails, the provider calls `uci revert` and returns the error; nothing has reached the router config. external-dns retries on its next sync. An update is a delete and an add in the same batch. Records are matched by name and type.

Batches are serialized, because the client shares one rpcd session and concurrent batches would commit or revert each other's staged changes.

## What dnsmasq does with it

The commit makes procd reload dnsmasq. What that costs depends on the section:

- `domain` sections are written to a hosts file. dnsmasq re-reads it on reload and keeps running.
- `cname` sections are written to the dnsmasq configuration file, which dnsmasq reads only at startup, so it is restarted.

The end-to-end tests assert that an address change leaves the dnsmasq process running.

## Adjusting endpoints

Before external-dns computes its plan it lets the provider adjust the desired records. The provider drops the ones the router cannot serve and clears TTLs. Without that, external-dns would see a difference between what it wants and what the router reports on every sync and plan the same change forever.

## Health

`/readyz` reads the records from the router. The result is cached for 30 seconds and concurrent checks share one router call, so probes do not load the router.
