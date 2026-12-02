# external-dns Integration

## Registry

Run external-dns with `registry: noop`.

external-dns normally records which DNS records it owns in companion TXT records. dnsmasq sections on OpenWrt have no place for those, so the webhook keeps ownership on the router instead: every section it creates has `option external_dns '<owner ID>'`, and the webhook only ever returns sections with its own owner ID. From the point of view of external-dns, every record it sees is its own.

Consequences:

- `txtOwnerId` and `txtPrefix` have no effect and should not be set.
- The owner is chosen with `WEBHOOK_OPENWRT_OWNER_ID` on the webhook, not on external-dns.
- With the default TXT registry nothing works: the webhook drops TXT records, so external-dns never finds an ownership record.

## Policy

external-dns requires `policy` to be set; it has no default since v0.22.0. Every policy is safe, because records created by hand on the router are invisible to external-dns.

| Policy | Behavior |
| --- | --- |
| `sync` | Creates, updates and deletes records. Recommended. |
| `upsert-only` | Creates and updates, never deletes. Stale records stay on the router. |
| `create-only` | Creates records, never updates or deletes them. |

With `upsert-only` and `create-only` the webhook's own records stay on the router after external-dns stops asking for them, and a new CNAME that would close a loop with one of them is left out with a warning; see [Troubleshooting](troubleshooting.md).

## Sources and record types

Any external-dns source works. What matters is the record type that comes out of it:

- A source with IP targets (LoadBalancer Services, Ingresses and Gateways with addresses) gives A and AAAA records. These are cheap: dnsmasq re-reads its hosts file.
- A source with a hostname target gives a CNAME. Each CNAME change restarts dnsmasq, and dnsmasq only resolves a CNAME whose target it serves itself. Prefer IP targets.
- Wildcard hostnames such as `*.example.com` and records with a set identifier are skipped with a warning in the webhook log.
- TTL annotations are ignored.

## Domain filter

Set `domainFilters` on external-dns to the zones it should manage. If you also set `WEBHOOK_DOMAIN_FILTER` on the webhook, keep the two identical.

## Example values

```yaml title="values.yaml"
provider:
  name: webhook
  webhook:
    image:
      repository: ghcr.io/lexfrei/external-dns-openwrt-webhook
      tag: latest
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
    readinessProbe:
      httpGet:
        path: /readyz
        port: 8080
      timeoutSeconds: 10

registry: noop
policy: sync
terminationGracePeriodSeconds: 160
extraArgs:
  webhook-provider-read-timeout: 60s
  webhook-provider-write-timeout: 60s
interval: 1m
sources:
  - service
  - ingress
domainFilters:
  - example.com
```

## Several instances on one router

Give each instance its own owner ID. Each one then sees and manages only its own sections.

```yaml
env:
  - name: WEBHOOK_OPENWRT_OWNER_ID
    value: cluster-a
```

Two instances with different owner IDs must not publish the same name: neither sees the other's record, so nothing stops both from creating it.

They must also not publish CNAMEs whose alias or target is a name the other instance manages. Each instance checks a CNAME against the `cname` sections committed when its batch starts, and the two batches can run at the same moment: instance A writing `a → b` while instance B writes `b → a` both pass the check and together leave a loop with which dnsmasq does not start. A and AAAA records are not affected.

## Next to another DNS provider

A common setup is one external-dns instance for a public DNS provider and a second one, with this webhook, for the same names inside the network. Run them as separate Helm releases. To pick which resources go to which instance, use the external-dns options for that, such as `--annotation-prefix` or `--label-filter`, passed through `extraArgs`.
