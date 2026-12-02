package provider_test

import (
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/dnsmetrics"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/provider"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

const (
	unrelatedName = "unrelated.example.com"
	policySync    = "sync"
)

func refused(t *testing.T, reason dnsmetrics.RefusalReason) float64 {
	t.Helper()

	registry := prometheus.NewRegistry()
	dnsmetrics.Register(registry)

	families, err := registry.Gather()
	require.NoError(t, err)

	for _, family := range families {
		for _, metric := range family.GetMetric() {
			if family.GetName() == "external_dns_openwrt_records_refused_total" &&
				metric.GetLabel()[0].GetValue() == reason.String() {
				return metric.GetCounter().GetValue()
			}
		}
	}

	require.FailNow(t, "no series for the reason", reason.String())

	return 0
}

// syncWithPolicy runs one external-dns sync loop with the given policy.
func syncWithPolicy(t *testing.T, prov *provider.Provider, policy plan.Policy, desired []*endpoint.Endpoint) *plan.Changes {
	t.Helper()

	current, err := prov.Records(t.Context())
	require.NoError(t, err)

	adjusted, err := prov.AdjustEndpoints(t.Context(), desired)
	require.NoError(t, err)

	changes := (&plan.Plan{
		Current:        current,
		Desired:        adjusted,
		ManagedRecords: []string{endpoint.RecordTypeA, endpoint.RecordTypeAAAA, endpoint.RecordTypeCNAME},
		Policies:       []plan.Policy{policy},
	}).Calculate().Changes

	require.NoError(t, prov.ApplyChanges(t.Context(), changes))

	return changes
}

// With policies that keep records external-dns no longer wants, an owned
// CNAME survives the plan, and a desired CNAME can close a loop with it. The
// provider must leave that one CNAME out and still write the rest of the
// batch.
//
//nolint:paralleltest // reads a process-wide metric
func TestSync_RefusedCNAMEDoesNotBlockOtherRecords(t *testing.T) {
	for name, policy := range policies() {
		t.Run(name, func(t *testing.T) {
			fake := newFakeUCI(cname(nameB, appName, owner))
			prov := newProvider(fake)
			before := refused(t, dnsmetrics.ReasonCNAMEConflict)

			for range 3 {
				syncWithPolicy(t, prov, policy, []*endpoint.Endpoint{
					ep(appName, endpoint.RecordTypeCNAME, nameB),
					ep(unrelatedName, endpoint.RecordTypeA, ipv4One),
				})

				owned := fake.owned(owner)
				assert.Contains(t, owned, "domain "+unrelatedName+" "+ipv4One, "the unrelated record")
				assert.False(t, slicesContainsBoth(owned, "cname "+nameB+" "+appName, "cname "+appName+" "+nameB),
					"a CNAME loop was committed: %v", owned)
			}

			if name != policySync {
				assert.Greater(t, refused(t, dnsmetrics.ReasonCNAMEConflict), before, "the refusal is counted")
			}
		})
	}
}

func slicesContainsBoth(values []string, first, second string) bool {
	var found int

	for _, value := range values {
		if value == first || value == second {
			found++
		}
	}

	return found == 2
}

// external-dns versions without adjustendpoints, or any client of the
// unauthenticated API, can send records AdjustEndpoints would have dropped.
// Each is left out with its reason counted, and the rest is written.
//
//nolint:paralleltest // reads a process-wide metric
func TestApplyChanges_RefusedRecordsDoNotBlockTheBatch(t *testing.T) {
	withSetIdentifier := ep("blue.example.com", endpoint.RecordTypeA, ipv4One)
	withSetIdentifier.SetIdentifier = "blue"

	for _, vector := range []struct {
		record *endpoint.Endpoint
		reason dnsmetrics.RefusalReason
	}{
		{ep("bad name.example.com", endpoint.RecordTypeA, ipv4One), dnsmetrics.ReasonUnsupported},
		{ep(appName, endpoint.RecordTypeA, ipv6One), dnsmetrics.ReasonUnsupported},
		{ep(appName, endpoint.RecordTypeTXT, "text"), dnsmetrics.ReasonUnsupported},
		{withSetIdentifier, dnsmetrics.ReasonUnsupported},
		{ep("app.example.net", endpoint.RecordTypeA, ipv4One), dnsmetrics.ReasonDomainFilter},
		{ep(nameA, endpoint.RecordTypeCNAME, nameA), dnsmetrics.ReasonCNAMEConflict},
	} {
		t.Run(vector.record.DNSName+" "+vector.record.RecordType, func(t *testing.T) {
			fake := newFakeUCI()
			before := refused(t, vector.reason)

			err := newProvider(fake, "example.com").ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{
				vector.record, ep(unrelatedName, endpoint.RecordTypeA, ipv4One),
			}})

			require.NoError(t, err)
			assert.Equal(t, []string{"domain " + unrelatedName + " " + ipv4One}, fake.owned(owner))
			assert.InDelta(t, before+1, refused(t, vector.reason), 0)
		})
	}
}

// An own CNAME that nothing in the batch deletes still counts. Without a plan
// in between, ApplyChanges receives a CNAME that closes a loop with it: the
// CNAME is left out and the unrelated record is written.
func TestApplyChanges_CNAMELoopWithSurvivingOwnSection(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(cname(nameB, nameA, owner))
	prov := newProvider(fake)

	adjusted, err := prov.AdjustEndpoints(t.Context(), []*endpoint.Endpoint{
		ep(nameA, endpoint.RecordTypeCNAME, nameB),
		ep(unrelatedName, endpoint.RecordTypeA, ipv4One),
	})
	require.NoError(t, err)

	require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{Create: adjusted}))
	assert.ElementsMatch(t, []string{"cname " + nameB + " " + nameA, "domain " + unrelatedName + " " + ipv4One}, fake.owned(owner))
}

// Under the sync policy the plan deletes the old CNAME in the batch that adds
// the new one, so swapping the direction of a CNAME takes one sync, with no
// interval in which neither name resolves.
func TestSync_CNAMESwapConvergesInOneSync(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(cname(nameB, nameA, owner))
	prov := newProvider(fake)

	syncWithPolicy(t, prov, &plan.SyncPolicy{}, []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)})
	assert.Equal(t, []string{"cname " + nameA + " " + nameB}, fake.owned(owner))
}
