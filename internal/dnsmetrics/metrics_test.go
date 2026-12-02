package dnsmetrics_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/dnsmetrics"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const refusedMetric = "external_dns_openwrt_records_refused_total"

// contract maps every exported metric to its label names. Dashboards and
// alerts query these names; renaming one silently empties them.
func contract() map[string]string {
	return map[string]string{
		"external_dns_openwrt_dns_operations_total":           "operation,status",
		"external_dns_openwrt_dns_operation_duration_seconds": "operation",
		"external_dns_openwrt_dns_changes_applied":            "change_type",
		"external_dns_openwrt_dns_records_managed":            "record_type",
		refusedMetric: "reason",
		"external_dns_openwrt_readiness_cache_hits_total":   "",
		"external_dns_openwrt_readiness_cache_misses_total": "",
		"external_dns_openwrt_readiness_cache_age_seconds":  "",
	}
}

func TestRegister_MetricContract(t *testing.T) {
	t.Parallel()

	registry := prometheus.NewRegistry()
	dnsmetrics.Register(registry)

	descs := make(chan *prometheus.Desc)

	go func() {
		registry.Describe(descs)
		close(descs)
	}()

	pattern := regexp.MustCompile(`fqName: "([^"]+)".*variableLabels: \{([^}]*)\}`)
	registered := map[string]string{}

	for desc := range descs {
		match := pattern.FindStringSubmatch(desc.String())
		require.NotNil(t, match, desc.String())

		registered[match[1]] = match[2]
	}

	assert.Equal(t, contract(), registered)
}

// The monitoring guide is where operators copy metric names from.
func TestMonitoringGuideMatchesContract(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("../../docs/guides/monitoring.md")
	require.NoError(t, err)

	row := regexp.MustCompile("(?m)^\\| `(external_dns_openwrt_[a-z_]+)` \\| [a-z]+ \\|([^|]*)\\|")
	values := regexp.MustCompile(`\([^)]*\)`)
	label := regexp.MustCompile("`([a-z_]+)`")
	documented := map[string]string{}

	for _, match := range row.FindAllStringSubmatch(string(raw), -1) {
		names := label.FindAllStringSubmatch(values.ReplaceAllString(match[2], ""), -1)
		labels := make([]string, 0, len(names))

		for _, name := range names {
			labels = append(labels, name[1])
		}

		documented[match[1]] = strings.Join(labels, ",")
	}

	assert.Equal(t, contract(), documented)
}

// Prometheus increase() and rate() need two samples of a series, so a counter
// that first appears at its first event hides that event from an alert.
func TestRegister_CountersStartAtZero(t *testing.T) {
	t.Parallel()

	registry := prometheus.NewRegistry()
	dnsmetrics.Register(registry)

	families, err := registry.Gather()
	require.NoError(t, err)

	series := map[string]map[string]float64{}

	for _, family := range families {
		for _, metric := range family.GetMetric() {
			if metric.GetCounter() == nil {
				continue
			}

			labels := make([]string, 0, len(metric.GetLabel()))
			for _, pair := range metric.GetLabel() {
				labels = append(labels, pair.GetValue())
			}

			if series[family.GetName()] == nil {
				series[family.GetName()] = map[string]float64{}
			}

			series[family.GetName()][strings.Join(labels, ",")] = metric.GetCounter().GetValue()
		}
	}

	reasons := map[string]float64{}
	for _, reason := range dnsmetrics.RefusalReasons() {
		reasons[reason.String()] = 0
	}

	assert.NotEmpty(t, reasons)
	assert.Equal(t, reasons, series[refusedMetric])
	assert.Equal(t, map[string]float64{
		dnsmetrics.OperationApply + "," + dnsmetrics.StatusSuccess: 0,
		dnsmetrics.OperationApply + "," + dnsmetrics.StatusError:   0,
	}, series["external_dns_openwrt_dns_operations_total"])
}

// Register exposes only the declared reasons at zero, so a reason outside
// that set would start a series without the zero sample an alert needs.
func TestCountRefusal_RejectsUndeclaredReason(t *testing.T) {
	t.Parallel()

	for _, reason := range []dnsmetrics.RefusalReason{0, -1, dnsmetrics.RefusalReason(len(dnsmetrics.RefusalReasons()) + 1)} {
		require.ErrorIs(t, dnsmetrics.CountRefusal(reason), dnsmetrics.ErrUndeclaredReason, reason)
	}

	registry := prometheus.NewRegistry()
	dnsmetrics.Register(registry)

	families, err := registry.Gather()
	require.NoError(t, err)

	for _, family := range families {
		if family.GetName() != refusedMetric {
			continue
		}

		assert.Len(t, family.GetMetric(), len(dnsmetrics.RefusalReasons()))

		for _, metric := range family.GetMetric() {
			assert.NotEmpty(t, metric.GetLabel()[0].GetValue())
			assert.Zero(t, metric.GetCounter().GetValue())
		}
	}
}
