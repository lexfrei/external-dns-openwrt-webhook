# Monitoring

Health probes and metrics are served on port `8080` (`WEBHOOK_HEALTH_PORT`).

## Probes

| Path | Meaning |
| --- | --- |
| `/healthz` | The process is running. Always 200. |
| `/readyz` | The webhook can read records from the router. The result is cached for 30 seconds. 503 when the router cannot be reached or the login fails. |

## Metrics

`/metrics` serves Prometheus metrics in the `external_dns_openwrt` namespace. Go runtime and process metrics are not exported.

| Metric | Type | Labels | Description |
| --- | --- | --- | --- |
| `external_dns_openwrt_dns_operations_total` | counter | `operation` (`apply`), `status` (`success`, `error`) | Change batches applied to the router |
| `external_dns_openwrt_dns_operation_duration_seconds` | histogram | `operation` (`apply`) | Time to stage and commit a batch |
| `external_dns_openwrt_dns_changes_applied` | histogram | `change_type` (`create`, `update`, `delete`) | Number of changes per batch |
| `external_dns_openwrt_dns_records_managed` | gauge | `record_type` | Managed records by type, counted per target |
| `external_dns_openwrt_records_refused_total` | counter | `reason` (`unsupported`, `domain_filter`, `cname_conflict`) | Records the webhook left out instead of writing, counted each time it does |
| `external_dns_openwrt_readiness_cache_hits_total` | counter | | Readiness checks answered from the cache |
| `external_dns_openwrt_readiness_cache_misses_total` | counter | | Readiness checks that queried the router |
| `external_dns_openwrt_readiness_cache_age_seconds` | gauge | | Age of the cached readiness result |

The counters `external_dns_openwrt_dns_operations_total` and `external_dns_openwrt_records_refused_total` expose every label value listed above at 0 from the start of the process, so `increase()` and `rate()` see the first failed batch or refused record after a start. The histograms get their series with the first batch; until then the quantile query below returns nothing, and no alert depends on them.

## Scraping

With the Prometheus Operator, the external-dns chart can create the ServiceMonitor for the sidecar:

```yaml title="values.yaml"
provider:
  webhook:
    serviceMonitor:
      interval: 30s
serviceMonitor:
  enabled: true
```

## Useful queries

Failed batches:

```promql
rate(external_dns_openwrt_dns_operations_total{status="error"}[5m])
```

95th percentile of batch duration:

```promql
histogram_quantile(0.95, rate(external_dns_openwrt_dns_operation_duration_seconds_bucket[5m]))
```

Managed records:

```promql
sum by (record_type) (external_dns_openwrt_dns_records_managed)
```

## Alert example

```yaml
groups:
  - name: external-dns-openwrt
    rules:
      - alert: ExternalDNSOpenWrtApplyFailing
        expr: increase(external_dns_openwrt_dns_operations_total{status="error"}[15m]) > 0
        for: 15m
        labels:
          severity: warning
        annotations:
          summary: The webhook cannot apply DNS changes to the router
      - alert: ExternalDNSOpenWrtRecordsRefused
        expr: increase(external_dns_openwrt_records_refused_total[15m]) > 0
        for: 1h
        labels:
          severity: info
        annotations:
          summary: external-dns keeps asking for records the router cannot take
```

Both rules fire on a condition that persists, not on a single event: with `for` at least as long as the `increase()` window, a single failed batch followed by successful ones usually clears before the rule fires. external-dns plans a refused record again on every sync, so a refusal recurs while its cause is there.

A refused record is invisible to external-dns, which receives a success and plans the record again on every sync. The second rule surfaces it; the webhook log names the record and the reason.
