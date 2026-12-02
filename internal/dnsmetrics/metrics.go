package dnsmetrics

import (
	"github.com/cockroachdb/errors"
	"github.com/prometheus/client_golang/prometheus"
)

const namespace = "external_dns_openwrt"

const (
	labelOperation = "operation"

	OperationApply = "apply"
	StatusSuccess  = "success"
	StatusError    = "error"
)

// RefusalReason is the reason label of records_refused_total. CountRefusal
// counts only the reasons declared here, each of which Register exposes at
// zero, and rejects any other value of the type.
type RefusalReason int

const (
	ReasonUnsupported RefusalReason = iota + 1
	ReasonDomainFilter
	ReasonCNAMEConflict
)

// ErrUndeclaredReason is returned by CountRefusal for a RefusalReason that is
// not one of the declared constants, such as the zero value.
var ErrUndeclaredReason = errors.New("undeclared refusal reason")

// String returns the label value, or "" for an undeclared reason.
func (r RefusalReason) String() string {
	switch r {
	case ReasonUnsupported:
		return "unsupported"
	case ReasonDomainFilter:
		return "domain_filter"
	case ReasonCNAMEConflict:
		return "cname_conflict"
	default:
		return ""
	}
}

func RefusalReasons() []RefusalReason {
	return []RefusalReason{ReasonUnsupported, ReasonDomainFilter, ReasonCNAMEConflict}
}

// CountRefusal counts a record the provider left out of a batch.
func CountRefusal(reason RefusalReason) error {
	label := reason.String()
	if label == "" {
		return errors.Wrapf(ErrUndeclaredReason, "%d", int(reason))
	}

	recordsRefused.WithLabelValues(label).Inc()

	return nil
}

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

	recordsRefused = prometheus.NewCounterVec(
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
		recordsRefused,
		ReadinessCacheHits,
		ReadinessCacheMisses,
		ReadinessCacheAge,
	)

	// A counter series that first appears at its first event has no earlier
	// sample, so Prometheus increase() and rate() miss that event.
	for _, status := range []string{StatusSuccess, StatusError} {
		DNSOperationsTotal.WithLabelValues(OperationApply, status)
	}

	for _, reason := range RefusalReasons() {
		recordsRefused.WithLabelValues(reason.String())
	}
}
