# Environment Variables

## Router

| Variable | Description | Default |
| --- | --- | --- |
| `WEBHOOK_OPENWRT_HOST` | Router URL with scheme, for example `https://192.0.2.1`. The webhook appends `/ubus`. | required |
| `WEBHOOK_OPENWRT_USERNAME` | rpcd login name | required |
| `WEBHOOK_OPENWRT_PASSWORD` | rpcd login password | required |
| `WEBHOOK_OPENWRT_SKIP_TLS_VERIFY` | Skip TLS certificate verification | `false` |
| `WEBHOOK_OPENWRT_OWNER_ID` | Value of the `external_dns` option on managed sections: 1 to 63 ASCII letters, digits, `.`, `_` or `-` | `external-dns` |

### Owner ID

The webhook manages only the sections whose `external_dns` option equals its owner ID. Give each external-dns instance that shares a router its own owner ID, and they will not see each other's records.

Changing the owner ID of a running instance orphans its records: they stay on the router, but the instance no longer sees them.

## Domain filter

| Variable | Description | Default |
| --- | --- | --- |
| `WEBHOOK_DOMAIN_FILTER` | Comma-separated domains to manage | all domains |
| `WEBHOOK_EXCLUDE_DOMAIN_FILTER` | Comma-separated domains to leave alone | none |

The filter is reported to external-dns and also applied when records are read from the router: owned records outside the filter are not returned, so external-dns will not delete them.

## Servers

| Variable | Description | Default |
| --- | --- | --- |
| `WEBHOOK_SERVER_HOST` | Webhook API bind address | `localhost` |
| `WEBHOOK_SERVER_PORT` | Webhook API port | `8888` |
| `WEBHOOK_SERVER_WRITE_TIMEOUT` | Longest time the webhook API may take to answer one request, a Go duration; must exceed the external-dns client's read plus write timeout, with margin | `150s` |
| `WEBHOOK_HEALTH_HOST` | Health and metrics bind address | `0.0.0.0` |
| `WEBHOOK_HEALTH_PORT` | Health and metrics port | `8080` |

The webhook API has no authentication. Keep it on `localhost`, where only the external-dns container of the same pod can reach it.

## Logging

| Variable | Description | Default |
| --- | --- | --- |
| `WEBHOOK_LOGGING_LEVEL` | `debug`, `info`, `warn` or `error` | `info` |
| `WEBHOOK_LOGGING_FORMAT` | `json` or `text` | `json` |

## Debugging

| Variable | Description | Default |
| --- | --- | --- |
| `WEBHOOK_DEBUG_PPROF_ENABLED` | Serve Go pprof on `127.0.0.1` | `false` |
| `WEBHOOK_DEBUG_PPROF_PORT` | pprof port, 1024 to 65535 | `6060` |

Do not enable pprof in production.

## Configuration file

The same settings can come from a `config.yaml` in the working directory, `/etc/external-dns-openwrt-webhook/` or `$HOME/.external-dns-openwrt-webhook/`. Environment variables take precedence.

```yaml title="config.yaml"
openwrt:
  host: https://192.0.2.1
  username: external-dns
  password: YOUR_PASSWORD
  skip_tls_verify: false
  owner_id: external-dns
domain_filter:
  filters:
    - example.com
  exclude_filters:
    - internal.example.com
logging:
  level: info
  format: json
```
