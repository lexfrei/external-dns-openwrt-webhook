# Troubleshooting

Start with the webhook log:

```bash
kubectl logs --namespace external-dns-openwrt deployment/external-dns-openwrt --container webhook
```

Set `WEBHOOK_LOGGING_LEVEL=debug` for more detail.

## The pod is not ready

Readiness reads the records from the router, so a pod that never becomes ready cannot talk to the router. The log says why.

| Log message contains | Meaning |
| --- | --- |
| `WEBHOOK_OPENWRT_... is required` | A required variable is missing or empty. |
| `ubus login failed` with `ubus status 6` | Wrong user name or password, or rpcd was not restarted after the login was added. |
| `failed to read dhcp config` with `ubus status 6` | The login works but the ACL does not allow `uci get` on `dhcp`. Check the ACL file and the `read` list of the login. |
| `unexpected HTTP status 404` | Nothing answers at `/ubus`: `uhttpd-mod-ubus` is not installed or the URL is wrong. |
| `x509: certificate signed by unknown authority` or `x509: cannot validate certificate` | The router certificate cannot be verified, see [TLS](../configuration/openwrt.md#tls). |
| `connection refused`, `i/o timeout`, `no route to host` | The pod cannot reach the router. Check the address, the port and network policies. |

Test the login by hand with the `curl` command from [Router Setup](../configuration/openwrt.md#verify).

## Changes are rejected

| Log message contains | Meaning |
| --- | --- |
| `failed to add ... section` or `failed to delete ... record` with `ubus status 6` | The ACL lacks `add` or `delete` in the `write` list, or the login lacks the `write` entry. |
| `failed to apply dhcp config` with `ubus status 6` | The ACL lacks `apply`. |
| `failed to revert staged uci changes` | The ACL lacks `revert`. The failed batch's changes stay staged in its own session; later batches use new sessions and do not commit them. |
| `multiple dnsmasq instances are unsupported` | The router has more than one configured `dnsmasq` section. This topology is unsupported: unscoped records would reach every daemon. Use one configured dnsmasq instance; no records are written while this error is reported. |
| `refusing record` | The webhook left one record out and wrote the rest of the batch. The `reason` field says why; see below. Each refusal is counted in `external_dns_openwrt_records_refused_total`. |
| dnsmasq does not start after a sync, logging `CNAME loop` or `duplicate CNAME` | Two writers committed CNAMEs at the same moment that together loop or repeat an alias; each webhook instance checks only the config committed when its batch starts. Remove one of the sections, and keep instances sharing a router from publishing CNAMEs that name each other's records. |

A staging failure commits nothing; the provider reverts the staged changes. A network failure after apply is sent can leave its outcome unknown: revert cannot undo a commit that already happened. external-dns reads actual state on the next sync.

## external-dns restarts once at start

external-dns v0.24.0 asks the webhook for its domain filter when it starts, tries five times within a few seconds, and exits with `failed to connect to webhook` if nothing listens on the webhook port. The kubelet starts the containers of a pod without waiting for one to listen before the next, so this happens when the webhook container starts late, typically while its image is still being pulled on a node that does not have it yet. Kubernetes restarts external-dns, and the second start finds the webhook listening. One such restart is harmless and needs no action.

The external-dns chart 1.24.0 offers no way to make external-dns wait: it renders the webhook as an ordinary container with no startup probe, and it cannot run the webhook as a native sidecar, because its `provider.webhook` block is required for the `webhook` provider. If the restart shows on every start, the webhook itself starts slowly or fails; its log says why.

## external-dns restarts over and over

external-dns v0.24.0 exits when the webhook answers a request with anything but success or a 500 to 510, or does not answer within the client's read plus write timeout (`--webhook-provider-read-timeout`, `--webhook-provider-write-timeout`, 15 seconds in all by default). Kubernetes restarts it, and it sends the same request again. Its log ends with `failed to do run once`. Install examples set both client timeouts to 60s, giving a 120s request budget. The webhook write timeout, `WEBHOOK_SERVER_WRITE_TIMEOUT`, is 150s by default. If a batch exceeds those budgets, increase both client timeouts and set `WEBHOOK_SERVER_WRITE_TIMEOUT` above their sum, with margin; otherwise the webhook cuts off the answer external-dns is still waiting for. A 413 means the request exceeded the webhook's independent 32 MiB resource limit: reduce the plan per instance or raise that limit in a custom build. The external-dns `--webhook-provider-max-body-size` flag limits responses, not requests, and does not change this limit. Measure the largest plan, including a single endpoint with many targets: per-call cost grows with the staged delta, so a linear extrapolation is unsafe. The webhook does not split a plan: a prefix of otherwise safe CNAME updates could stop dnsmasq.

A stop signal to the webhook alone, such as a restart of its container after a failed liveness probe, does not break a request in flight: the webhook answers it, for up to `WEBHOOK_SERVER_WRITE_TIMEOUT`, before it exits. The kubelet kills the container `terminationGracePeriodSeconds` after the signal, 30 seconds by default; set the chart's top-level `terminationGracePeriodSeconds` above the write timeout, as the [installation example](../getting-started/installation.md) does. When the whole pod stops, external-dns receives the signal too and cancels its own request; a batch cancelled before its commit is reverted.

## A record is not created

A refused record does not fail the sync: the webhook answers external-dns with success, so external-dns plans the record again on every sync and logs nothing about it. It shows only in the webhook's log and in `external_dns_openwrt_records_refused_total`; see [Monitoring](monitoring.md#alert-example) for an alert.

- `refusing record` with `reason=unsupported` in the log: the record is a type other than A, AAAA or CNAME, its name or CNAME target is not a host name (a wildcard, for example), it has a set identifier, an A or AAAA target is not an address of that family, or it is a CNAME with more than one target. See [DNS Record Types](../reference/dns-records.md).
- `refusing record` with `reason=domain_filter`: the name is outside `WEBHOOK_DOMAIN_FILTER`.
- `refusing record` with `reason=cname_conflict`: the CNAME points to itself, completes a loop with other `cname` sections, or uses an alias that another `cname` section on the router already has, possibly one made by hand or by another instance of this webhook, one the webhook keeps because external-dns runs with `policy: upsert-only` or `create-only`, or another CNAME for the same alias earlier in the same batch, which is written instead. dnsmasq would not start with it. external-dns plans the record again on every sync, so the warning repeats once per sync until one of the two is removed.
- Nothing in the log: external-dns did not ask for it. Check the external-dns container log, its `sources` and `domainFilters`.
- external-dns runs with the TXT registry: set `registry: noop`.

## A record exists but does not resolve

On the router:

```sh
uci show dhcp | grep external_dns
nslookup app.example.com 127.0.0.1
logread -e dnsmasq | tail
```

- A CNAME resolves only when dnsmasq itself serves the target name, for example from another record on the router or a DHCP lease. A CNAME to a name on the internet does not work.
- A client may be using another resolver, or DNS over HTTPS in the browser.

## Records stay after uninstalling

The records live in the router config. To remove everything one owner created, run on the router:

```sh
for section in $(uci -X show dhcp | sed -n "s/^\(dhcp\.[^.]*\)\.external_dns='external-dns'$/\1/p"); do
    uci delete "$section"
done
uci commit dhcp
/etc/init.d/dnsmasq reload
```

## DNS drops for a moment

A CNAME change restarts dnsmasq, which interrupts DNS and DHCP briefly. A and AAAA changes do not. If this matters, publish IP targets instead of hostnames.
