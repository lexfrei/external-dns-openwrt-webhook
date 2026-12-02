# Webhook API

The webhook implements the [external-dns webhook provider API](https://kubernetes-sigs.github.io/external-dns/latest/docs/tutorials/webhook-provider/). You only need this page for debugging or development.

## Webhook server

Listens on `localhost:8888`. Requests and responses use the media type `application/external.dns.webhook+json;version=1`. There is no authentication.

| Method and path | Purpose | Success | Errors |
| --- | --- | --- | --- |
| `GET /` | Negotiation: returns the domain filter | 200 | |
| `GET /records` | Records owned by this instance | 200 | 500 |
| `POST /records` | Apply a batch of changes | 204 | 400, 413, 500 |
| `POST /adjustendpoints` | Filter and normalize desired records | 200 | 400, 413, 500 |

### `GET /`

```json
{
  "include": ["example.com"],
  "exclude": ["internal.example.com"]
}
```

### `GET /records`

```json
[
  {
    "dnsName": "app.example.com",
    "recordType": "A",
    "targets": ["192.0.2.10", "192.0.2.11"]
  },
  {
    "dnsName": "alias.example.com",
    "recordType": "CNAME",
    "targets": ["app.example.com"]
  }
]
```

Targets with the same name and type are returned as one record. Records never have a TTL.

### `POST /records`

```json
{
  "create": [
    { "dnsName": "new.example.com", "recordType": "A", "targets": ["192.0.2.20"] }
  ],
  "updateOld": [
    { "dnsName": "app.example.com", "recordType": "A", "targets": ["192.0.2.10"] }
  ],
  "updateNew": [
    { "dnsName": "app.example.com", "recordType": "A", "targets": ["192.0.2.30"] }
  ],
  "delete": [
    { "dnsName": "old.example.com", "recordType": "AAAA", "targets": ["2001:db8::10"] }
  ]
}
```

A record the router cannot take (unsupported, outside the domain filter, or a CNAME that would stop dnsmasq) is left out with a warning, and the rest of the batch is committed in one step. If the new version of an updated record is left out, its old version stays. Among CNAMEs of one batch that conflict with each other, the first wins. If the router or its session fails, the batch is answered with 500. Staging failures are reverted; if the network fails after apply is sent, the commit outcome may be unknown and the next sync must read actual state. The webhook independently limits request bodies to 32 MiB as a resource bound; external-dns does not cap its outbound requests. A larger request gets 413 and makes external-dns exit. Reduce the plan per instance (for example with domain filters) or raise the webhook's request limit in a custom build. `--webhook-provider-max-body-size` limits responses external-dns reads and cannot raise the webhook's request limit.

external-dns v0.24.0 retries 500 to 510 on its next sync. Any other error status, 429 and 413 included, and a request that outlives the client's read plus write timeout (`--webhook-provider-read-timeout`, `--webhook-provider-write-timeout`, 15 seconds in all by default) make external-dns exit; Kubernetes restarts it and it sends the same request again. The webhook therefore answers only a request that can never succeed with a 4xx. Install examples set each client timeout to 60s (120s combined), and `WEBHOOK_SERVER_WRITE_TIMEOUT` lets the server take 150s to write a response by default. For larger plans, raise the client timeouts and keep `WEBHOOK_SERVER_WRITE_TIMEOUT` above their sum, with margin. See [Batch size](dns-records.md#batch-size).

### `POST /adjustendpoints`

Takes a list of records in the same format as `GET /records` returns and returns the ones the router can serve, without TTLs, provider-specific properties or a trailing dot on CNAME targets. Records of other types, names that are not host names (including wildcards), names outside the domain filter, records with a set identifier, A or AAAA targets that are not addresses of the record's family and CNAMEs with more than one target are dropped. Each endpoint is judged on its own: whether a CNAME conflicts with the router's `cname` sections or with another endpoint is decided when the batch is applied.

A config containing multiple `dnsmasq` sections is unsupported: GET /records returns 500, and so does POST /records with any change in it, without staging, revert or apply; a POST /records with an empty plan returns 204 without reading the config. POST /adjustendpoints remains a static per-endpoint operation and does not inspect topology. Deploy with one configured dnsmasq instance.

## Health server

Listens on `0.0.0.0:8080`.

| Path | Purpose |
| --- | --- |
| `/healthz` | Liveness, always 200 |
| `/readyz` | Readiness, 200 when the router can be read, otherwise 503 |
| `/metrics` | Prometheus metrics, see [Monitoring](../guides/monitoring.md) |
