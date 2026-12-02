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
| `internal/webhookserver` | The external-dns webhook API; bodies are the external-dns endpoint and plan types as JSON |
| `internal/healthserver` | Liveness, cached readiness, metrics |
| `internal/provider` | The mapping between DNS records and uci sections |
| `internal/ubus` | JSON-RPC client for the router's ubus endpoint |
| `internal/dnsmetrics` | Prometheus metrics |
| `api/` | OpenAPI specs and the handlers generated from them |

## ubus client

The router exposes ubus over HTTP at `/ubus` (uhttpd-mod-ubus), and rpcd authorizes each call against the ACLs of the session. For reading records the client logs in on the first call and keeps the session; rpcd answers an expired session and a missing permission the same way, so on a permission error it logs in again and repeats the call once. A batch of changes instead gets a session of its own that is never replaced: if rpcd drops it, the remaining calls fail instead of moving to a new session. The ACL does not let the login close a session, so a batch session stays until rpcd drops it for being idle; it asks for a 60-second idle timeout instead of rpcd's default of 300, so a batch session outlives its batch by at most a minute.

## Record model

| DNS record | uci section | Options |
| --- | --- | --- |
| A, AAAA | `config domain`, one per target | `name`, `ip` |
| CNAME | `config cname` | `cname`, `target` |

Each section also carries `external_dns` with the owner ID. Reading records means reading the whole `dhcp` config once, keeping the sections with the right owner ID, and grouping them by name and type.

## Supported dnsmasq topology

Deploy with one configured dnsmasq instance. OpenWrt includes `domain` and `cname` sections without an `instance` option in every configured daemon, so multi-instance routers are unsupported. Each config read rejects more than one `dnsmasq` section: Records diagnoses this through readiness, and ApplyChanges checks before opening a batch and again inside its session before staging. A topology rejection stages nothing and calls no revert or apply. Zero sections means no configured daemon, not multiple daemons; the inert config is allowed but serves no DNS until an instance is configured.

These checks validate the configuration observed by the application; they do not lock out LuCI or other external writers. An unrelated writer can change the topology after the check. Do not change dnsmasq topology concurrently with reconciliation.

## Applying changes

rpcd does not write uci changes straight to the config. It stages them per session, and `uci apply` commits everything the session staged. The provider runs each batch in a new session of its own:

1. Read `dhcp` through the shared session and decide what the batch writes. If it writes nothing, stop here: no session is opened and `uci apply` is not called.
2. Log in to a new session, read `dhcp` again in it, and decide again.
3. Stage a `uci delete` for every section that belongs to a deleted or updated record.
4. Stage a `uci add` for every target of a created or updated record.
5. Commit with one `uci apply`, unless nothing was staged because the sections to delete were already gone.

If staging or the apply fails, the provider calls `uci revert` in the batch's session and returns the error, so nothing of the batch reaches the router config. If rpcd drops the session in the middle of the batch, the staged changes go with it and the batch fails the same way; it never continues in another session, which would commit only part of it. An apply that answers "no data" after changes were staged is an error for the same reason. external-dns retries on its next sync. An update is a delete and an add in the same batch. Records are matched by name and type, and a section someone else deleted in the meantime counts as deleted.

Batches of one instance are serialized: each checks its CNAMEs against the committed config, so two at once could each pass the check and together commit a duplicate alias. Nothing serializes writers outside the process: another instance of this webhook, LuCI or the uci CLI writing at the same moment can complete a CNAME loop or duplicate alias that neither batch would alone, so instances sharing a router must not publish CNAMEs that name each other's records. Reading records does not wait for a batch; it sees only committed sections through the shared session, so a long batch does not make `/readyz` fail.

## What a batch writes

`ApplyChanges` is the only place that decides what reaches the router, inside the batch's session and against the config as it will be after the batch's deletions:

- A record the router cannot serve, outside the domain filter, or a CNAME that would repeat an alias or close a loop with any `cname` section in `dhcp`, hand-made ones included, is left out with a warning and counted in `external_dns_openwrt_records_refused_total`. The rest of the batch is written, so one record cannot block the others.
- Among CNAMEs of the same batch that conflict with each other, the first in batch order wins: updated records come before created ones, each in the order external-dns sent them.
- An update is atomic per record: if the new version is refused, the old one is not deleted either. Plain deletions are always performed.
- All admitted changes are staged and applied together. Stopping between updates could commit a CNAME loop even though the full final graph is safe. Staging or cancellation failure triggers a revert in the same session. Once apply has been sent, a network failure can leave its outcome unknown; the next read reconciles actual state, and revert cannot undo an apply that already committed.

## What dnsmasq does with it

The commit makes procd reload dnsmasq. What that costs depends on the section:

- `domain` sections are written to a hosts file. dnsmasq re-reads it on reload and keeps running.
- `cname` sections are written to the dnsmasq configuration file, which dnsmasq reads only at startup, so it is restarted.

The end-to-end tests assert that an address change leaves the dnsmasq process running.

## Adjusting endpoints

Before external-dns computes its plan it lets the provider adjust the desired records. The provider drops the ones the router cannot serve or the domain filter excludes, and clears what the router does not store: TTLs, provider-specific properties and the trailing dot of a CNAME target. It decides from each endpoint alone: what the router holds, which policy external-dns runs and which of several endpoints for one name its planner keeps are not known at this point. Every field external-dns compares then matches what the router reports, so after the first sync the plan is empty. A test runs the external-dns planner in a loop to check this.

## Health

`/readyz` reads the records from the router. The result is cached for 30 seconds and concurrent checks share one router call, so probes do not load the router.
