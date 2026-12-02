package dnsmetrics

import "github.com/prometheus/client_golang/prometheus"

const namespace = "external_dns_openwrt"

const (
	labelOperation = "operation"
)

// The names and label names below are a contract with the dashboards and
// alerts built on them, pinned by TestRegister_MetricContract.
//
//nolint:gochecknoglobals // Prometheus metrics must be global
var (
	// DNSOperationsTotal counts batches by status; one with nothing to write is not counted.
	DNSOperationsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "dns_operations_total",
			Help:      "Total number of change batches applied to the router",
		},
		[]string{labelOperation, "status"}, // operation: apply, status: success/error
	)

	// DNSOperationDuration tracks how long a batch takes to stage and commit.
	DNSOperationDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "dns_operation_duration_seconds",
			Help:      "Duration of applying a change batch in seconds",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{labelOperation}, // operation: apply
	)

	// DNSRecordsManaged counts records by type as of the last Records call, one per target.
	DNSRecordsManaged = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "dns_records_managed",
			Help:      "Number of DNS records currently managed",
		},
		[]string{"record_type"}, // record_type: A/AAAA/CNAME
	)

	DNSChangesApplied = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "dns_changes_applied",
			Help:      "Number of DNS changes applied in a single ApplyChanges call",
			Buckets:   []float64{1, 5, 10, 25, 50, 100},
		},
		[]string{"change_type"}, // change_type: create/update/delete
	)

	// RecordsRefused counts records the provider left out of a batch, by
	// reason: unsupported, domain_filter or cname_conflict.
	RecordsRefused = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "records_refused_total",
			Help:      "Records the provider left out instead of writing them, by reason",
		},
		[]string{"reason"},
	)

	ReadinessCacheHits = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "readiness_cache_hits_total",
			Help:      "Total number of readiness cache hits",
		},
	)

	ReadinessCacheMisses = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "readiness_cache_misses_total",
			Help:      "Total number of readiness cache misses",
		},
	)

	ReadinessCacheAge = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "readiness_cache_age_seconds",
			Help:      "Age of the readiness cache in seconds",
		},
	)
)

func Register(registry *prometheus.Registry) {
	registry.MustRegister(
		DNSOperationsTotal,
		DNSOperationDuration,
		DNSRecordsManaged,
		DNSChangesApplied,
		RecordsRefused,
		ReadinessCacheHits,
		ReadinessCacheMisses,
		ReadinessCacheAge,
	)
}
