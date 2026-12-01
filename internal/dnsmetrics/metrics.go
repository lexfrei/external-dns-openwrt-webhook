package dnsmetrics

import "github.com/prometheus/client_golang/prometheus"

const namespace = "external_dns_openwrt"

const (
	labelOperation = "operation"
)

//nolint:gochecknoglobals // Prometheus metrics must be global
var (
	// DNSOperationsTotal tracks the total number of DNS operations (create/update/delete).
	DNSOperationsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "dns_operations_total",
			Help:      "Total number of DNS operations",
		},
		[]string{labelOperation, "status"}, // operation: create/update/delete, status: success/error
	)

	// DNSOperationDuration tracks the duration of DNS operations.
	DNSOperationDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "dns_operation_duration_seconds",
			Help:      "Duration of DNS operations in seconds",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{labelOperation}, // operation: create/update/delete
	)

	// DNSRecordsManaged counts records by type as of the last read, one per target.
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
		ReadinessCacheHits,
		ReadinessCacheMisses,
		ReadinessCacheAge,
	)
}
