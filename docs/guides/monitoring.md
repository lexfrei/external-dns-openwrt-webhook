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

## End-to-end check

The metrics describe what the webhook did, not what the router serves: records that vanish from the router, after a reflash or a config restore for example, do not show in them while every sync succeeds. A DNS probe against the router checks the answer clients actually get.

1. Publish a canary: a Service whose `external-dns.alpha.kubernetes.io/hostname` annotation names `canary.example.com` and whose address, `192.0.2.53` here, is one that no other record or wildcard on the router answers with.
2. Query the router for that name with the [blackbox exporter](https://github.com/prometheus/blackbox_exporter) and require that exact address in the answer:

    ```yaml title="blackbox.yml"
    modules:
      openwrt_canary:
        prober: dns
        timeout: 5s
        dns:
          transport_protocol: udp
          preferred_ip_protocol: ip4
          query_name: canary.example.com
          query_type: A
          validate_answer_rrs:
            fail_if_not_matches_regexp:
              - 'canary\.example\.com\.\s+\d+\s+IN\s+A\s+192\.0\.2\.53'
    ```

    The probe target is the router, `192.0.2.1`.

3. Alert when the probe fails for some minutes:

    ```yaml
    - alert: ExternalDNSOpenWrtCanaryMissing
      expr: probe_success{job="openwrt-canary"} == 0
      for: 10m
      labels:
        severity: warning
      annotations:
        summary: The router does not answer with the canary record
    ```

The address check is what makes the probe useful: in a real deployment the probe failed while the name resolved to a wildcard address and passed once the record existed. A probe that accepts any answer would have passed in both cases.
