# Security

## What the webhook can do on the router

The webhook holds an rpcd login whose ACL allows `uci get`, `add`, `delete`, `apply` and `revert` on the `dhcp` config and nothing else. It cannot read or change other configs, run commands or read files.

That is still a lot. rpcd grants access per config file, not per section, and `dhcp` contains every dnsmasq and DHCP setting: upstream servers, static leases, and options that make dnsmasq run a script. Someone who has the password can redirect DNS for the whole network and, through those options, run code on the router.

**Treat the password like a root password.**

- Keep it in a Kubernetes secret and reference it with `secretKeyRef`.
- Use it for nothing else.
- Limit who can read secrets in the namespace and who can exec into the pod.

## Supported OpenWrt versions

Use OpenWrt 25.12.6 or newer. Its rpcd fixes GHSA-r2w2-q7cw-cfp2: a session with restricted rights could obtain the token of a more privileged session, such as root's from LuCI. The webhook's dedicated login is exactly such a restricted session, so on a router without the fix its password is worth as much as root's. OpenWrt 24.10.8 does not have the fix, and the 24.10 branch receives security fixes only; it is not supported and not tested.

## Transport

The password is sent to the router at every login, and the session ID with every call.

- Use an `https://` URL.
- Leave certificate verification on (`WEBHOOK_OPENWRT_SKIP_TLS_VERIFY=false`, the default) when you can give the router a verifiable certificate, see [TLS](../configuration/openwrt.md#tls). With verification off, an attacker between the cluster and the router can read the password.

## The webhook API

The API on port 8888 has no authentication: whoever can reach it can create records inside the domain filter and delete the records this instance owns. By default it listens on `localhost`, reachable only from containers of the same pod. Leave `WEBHOOK_SERVER_HOST` alone.

The health server on port 8080 exposes only probes and metrics.

## What a compromised cluster cannot do

Whoever controls external-dns or the Kubernetes resources it watches can create A, AAAA and CNAME records for names inside the domain filter, including names that shadow hosts on the LAN, and delete records this instance created. The webhook writes only plain host names and addresses: a name or CNAME target with a newline, a comma or any other character outside a host name is refused, so it cannot add directives to the dnsmasq configuration. They cannot change or delete sections made by hand on the router or by an instance with another owner ID: the webhook never returns those and never deletes or rewrites a section without its own marker. They can add records for the same names as those sections, which adds to or changes what dnsmasq answers for those names. Through this instance alone they cannot stop dnsmasq: before it adds a CNAME, the webhook checks it against every `cname` section committed in `dhcp`, hand-made ones included, and refuses a CNAME loop or a second section for an alias, the two CNAME configurations with which dnsmasq does not start. The check does not cover a concurrent writer: another instance of this webhook, LuCI or the uci CLI writing at the same moment can complete a loop or duplicate alias that neither write would alone. Use `domainFilters` to limit which names can be published.

## Configuration concurrency

The webhook supports a router with one configured dnsmasq instance and rejects configurations with multiple `dnsmasq` sections. OpenWrt includes unscoped records in every daemon, not a default one. The check is repeated in the mutation session before staging, but uci has no lock another writer would honour: LuCI, the uci CLI or a second instance of this webhook can change topology or records after the check. Do not make such changes concurrently with reconciliation, and give instances sharing a router CNAMEs that never name each other's records.

## Network policy

The pod needs egress to the Kubernetes API (for external-dns) and to the router's web port, and ingress to port 8080 for probes and metrics.

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: external-dns-openwrt
  namespace: external-dns-openwrt
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: external-dns
  policyTypes:
    - Egress
  egress:
    - to:
        - ipBlock:
            cidr: 192.0.2.1/32
      ports:
        - protocol: TCP
          port: 443
```

Add your cluster's rules for the Kubernetes API and DNS; they depend on the network plugin.

## Container

- Built `FROM scratch`: the image holds the binary and CA certificates.
- Runs as `nobody` (65534).
- Release images are signed with cosign (keyless).

## Reporting

Report vulnerabilities by email to <f@lex.la>, not in public issues. See [SECURITY.md](https://github.com/lexfrei/external-dns-openwrt-webhook/blob/master/SECURITY.md).
