# DNS Record Types

## Supported

| Type | Stored as | Change costs |
| --- | --- | --- |
| A | `config domain` with an IPv4 `ip`, one section per target | dnsmasq re-reads its hosts file |
| AAAA | `config domain` with an IPv6 `ip`, one section per target | dnsmasq re-reads its hosts file |
| CNAME | `config cname` | dnsmasq restarts |

### A and AAAA

A record with several targets becomes several sections, and dnsmasq answers with all of the addresses.

```text
config domain
    option name 'app.example.com'
    option ip '192.0.2.10'
    option external_dns 'external-dns'

config domain
    option name 'app.example.com'
    option ip '2001:db8::10'
    option external_dns 'external-dns'
```

### CNAME

```text
config cname
    option cname 'alias.example.com'
    option target 'app.example.com'
    option external_dns 'external-dns'
```

dnsmasq limits what a CNAME can do:

- The target must be a name dnsmasq serves itself: another record on the router, a hosts entry or a DHCP lease. A CNAME to a name that only an upstream server knows does not resolve.
- A CNAME has exactly one target.
- dnsmasq does not start, and the network loses DNS and DHCP, when the `cname` sections form a loop (a CNAME to itself included) or two of them have the same alias, comparing names without regard to case. The webhook refuses a CNAME that would cause either, counting every `cname` section in `dhcp`, hand-made ones included, and reading a hand-made section with several aliases or a TTL (`option cname 'a.example.com,b.example.com'`, `option target 'app.example.com,300'`) the way dnsmasq does, and logs `refusing record` with `reason=cname_conflict`. The check covers the sections committed when the batch starts; concurrent writers (another instance of this webhook, LuCI, the uci CLI) can together still commit a loop or duplicate alias, see [Several instances on one router](../guides/external-dns.md#several-instances-on-one-router). An alias that is also a `domain` or host name and a target that does not exist are accepted by dnsmasq.
- Creating, changing or deleting a CNAME restarts dnsmasq, which interrupts DNS and DHCP for a moment. Leases survive the restart.

## Not supported

| What | Why |
| --- | --- |
| TXT, SRV, MX, NS and other types | Not implemented. The webhook drops them with a warning. |
| Wildcard names (`*.example.com`) | A and AAAA records are served from a hosts file, which has no wildcards. |
| TTL | dnsmasq does not keep a TTL per record. TTLs requested by external-dns are ignored. |
| CNAME with several targets | dnsmasq allows one target per alias. |
| Non-default dnsmasq instances | Sections are created without an `instance` option. |
| Names that are not host names | Names and CNAME targets must be letters, digits, `-` and `_` in dot-separated labels. dnsmasq's init script copies them into its configuration, where other characters could add directives. |
| Set identifiers | dnsmasq has no routing policies. Records with a set identifier are dropped with a warning. |
| Provider-specific properties | Ignored. A record with `alias=true` and a host name target is an A record with a target that is not an address, and is dropped. |

Because TXT records are not supported, the TXT registry of external-dns cannot be used. See [external-dns Integration](../guides/external-dns.md#registry).

## Batch size

A batch stages one uci call per section, so its duration grows with the number of changes. Measured on a consumer ARM router over the LAN: creating 200 A records in one batch took 2.6 seconds and deleting them 2.7 seconds, about 13 milliseconds per record; reading 200 records took 0.03 seconds. external-dns abandons a webhook request after its read and write timeouts, 15 seconds in all by default (`--webhook-provider-read-timeout`, `--webhook-provider-write-timeout`), so on such hardware about a thousand changes in one batch is the practical ceiling. These figures are a measurement on one router, not a guarantee; slower routers and busier networks lower the ceiling.

## Ownership

The `external_dns` option holds the owner ID of the webhook instance that created the section (`WEBHOOK_OPENWRT_OWNER_ID`, default `external-dns`). dnsmasq ignores the option.

- Sections without the option, such as records added in LuCI, are never returned to external-dns and never changed.
- Sections with a different owner ID belong to another instance and are treated the same way.
- If you add the option to a hand-made `domain` or `cname` section, the webhook adopts it, and external-dns with `policy: sync` deletes it unless a Kubernetes resource asks for that record.

## Matching

Records are matched by name and type. Deleting the A record of a name leaves its AAAA record alone. A record that external-dns asks to delete and that is already gone is not an error.
