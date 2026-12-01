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
| `unsupported record` | external-dns asked for a record the router cannot serve. See below. |
| `refusing CNAME ...: another cname section has the same alias` or `...: the CNAME chain leads back to its alias` | The CNAME would stop dnsmasq from starting. A `cname` section on the router, possibly made by hand, already uses the alias or completes a loop. Remove one of the two. |

A failed batch changes nothing on the router. external-dns retries it on the next sync.

## A record is not created

- `skipping record the router cannot serve or the domain filter excludes` in the log: the record is a type other than A, AAAA or CNAME, its name or CNAME target is not a host name (a wildcard, for example), its name is outside `WEBHOOK_DOMAIN_FILTER`, it has a set identifier, an A or AAAA target is not an address of that family, or it is a CNAME with more than one target. See [DNS Record Types](../reference/dns-records.md).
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
