# Router Setup

The webhook logs in to rpcd over the ubus HTTP endpoint and calls the `uci` object. It needs an ACL that allows those calls and a login that uses the ACL.

## ACL

Create `/usr/share/rpcd/acl.d/external-dns.json` on the router:

```json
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
```

This is the file [`hack/rpcd-acl.json`](https://github.com/lexfrei/external-dns-openwrt-webhook/blob/master/hack/rpcd-acl.json) from the repository, the same one the end-to-end tests install.

!!! warning "The login is close to root"
    rpcd grants access per config file. It cannot limit a login to the `domain` and `cname` sections. Write access to `dhcp` covers every dnsmasq and DHCP setting, including options that run scripts on the router. Treat the password like a root password.

## Login

```sh
uci add rpcd login
uci set rpcd.@login[-1].username='external-dns'
uci set rpcd.@login[-1].password="$(uhttpd -m 'YOUR_PASSWORD')"
uci add_list rpcd.@login[-1].read='external-dns'
uci add_list rpcd.@login[-1].write='external-dns'
uci commit rpcd
/etc/init.d/rpcd restart
```

`uhttpd -m` prints the password hash that rpcd stores. The login exists only in rpcd; it is not a system user and cannot be used for SSH.

## Verify

From any machine that can reach the router:

```bash
curl --silent --insecure https://192.0.2.1/ubus \
  --header 'Content-Type: application/json' \
  --data '{"jsonrpc":"2.0","id":1,"method":"call","params":["00000000000000000000000000000000","session","login",{"username":"external-dns","password":"YOUR_PASSWORD"}]}'
```

A reply with `ubus_rpc_session` means the login works. `"result":[6]` means the name or password is wrong, or rpcd was not restarted.

## TLS

The webhook verifies the router certificate unless `WEBHOOK_OPENWRT_SKIP_TLS_VERIFY` is `true`. A stock router has a self-signed certificate, so pick one:

- Install a certificate from a CA the webhook trusts. The image ships the public CA bundle.
- Mount your own CA certificate into the webhook container and point the standard `SSL_CERT_FILE` variable at it.
- Set `WEBHOOK_OPENWRT_SKIP_TLS_VERIFY=true` and accept that the connection is not protected against an attacker between the cluster and the router.

A plain `http://` URL also works, but sends the password unencrypted.

## What the webhook writes

```text
config domain
    option name 'app.example.com'
    option ip '192.0.2.10'
    option external_dns 'external-dns'

config cname
    option cname 'alias.example.com'
    option target 'app.example.com'
    option external_dns 'external-dns'
```

To see everything it manages:

```sh
uci show dhcp | grep external_dns
```

Sections without the `external_dns` option, or with another owner ID, are never read back to external-dns and never changed.
