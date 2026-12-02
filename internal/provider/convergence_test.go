package provider_test

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// calculate plans changes the way external-dns does with registry noop and
// policy sync.
const setIdentifier = "blue"

func calculate(current, desired []*endpoint.Endpoint) *plan.Changes {
	return (&plan.Plan{
		Current:        current,
		Desired:        desired,
		ManagedRecords: []string{endpoint.RecordTypeA, endpoint.RecordTypeAAAA, endpoint.RecordTypeCNAME},
		Policies:       []plan.Policy{&plan.SyncPolicy{}},
	}).Calculate().Changes
}

func isEmpty(changes *plan.Changes) bool {
	return len(changes.Create)+len(changes.UpdateOld)+len(changes.UpdateNew)+len(changes.Delete) == 0
}

// syncOnce runs one external-dns sync loop against the provider.
func syncOnce(t *testing.T, prov *provider.Provider, desired []*endpoint.Endpoint) *plan.Changes {
	t.Helper()

	current, err := prov.Records(t.Context())
	require.NoError(t, err)

	adjusted, err := prov.AdjustEndpoints(t.Context(), desired)
	require.NoError(t, err)

	changes := calculate(current, adjusted)
	require.NoError(t, prov.ApplyChanges(t.Context(), changes))

	return changes
}

func withProviderSpecific(endp *endpoint.Endpoint, name, value string) *endpoint.Endpoint {
	endp.ProviderSpecific = append(endp.ProviderSpecific, endpoint.ProviderSpecificProperty{Name: name, Value: value})

	return endp
}

func convergenceCases() map[string]func() []*endpoint.Endpoint {
	return map[string]func() []*endpoint.Endpoint{
		"provider specific property": func() []*endpoint.Endpoint {
			return []*endpoint.Endpoint{withProviderSpecific(endpoint.NewEndpoint(appName, endpoint.RecordTypeA, ipv4One), "webhook/foo", "bar")}
		},
		"set identifier": func() []*endpoint.Endpoint {
			endp := endpoint.NewEndpoint(appName, endpoint.RecordTypeA, ipv4One)
			endp.SetIdentifier = setIdentifier

			return []*endpoint.Endpoint{endp, endpoint.NewEndpoint(aliasName, endpoint.RecordTypeA, ipv4Two)}
		},
		"labels and TTL": func() []*endpoint.Endpoint {
			endp := endpoint.NewEndpointWithTTL(appName, endpoint.RecordTypeA, 300, ipv4One)
			endp.Labels["resource"] = "service/default/app"

			return []*endpoint.Endpoint{endp}
		},
		"alias with an address": func() []*endpoint.Endpoint {
			return []*endpoint.Endpoint{withProviderSpecific(endpoint.NewEndpoint(appName, endpoint.RecordTypeA, ipv4One), "alias", "true")}
		},
		"alias with a hostname": func() []*endpoint.Endpoint {
			return []*endpoint.Endpoint{withProviderSpecific(endpoint.NewEndpoint(appName, endpoint.RecordTypeA, "lb.example.net"), "alias", "true")}
		},
		"mixed case and trailing dots": func() []*endpoint.Endpoint {
			return []*endpoint.Endpoint{
				endpoint.NewEndpoint("App.Example.COM.", endpoint.RecordTypeA, ipv4One, ipv4Two),
				endpoint.NewEndpoint("Alias.Example.com.", endpoint.RecordTypeCNAME, "App.Example.COM."),
				endpoint.NewEndpoint(appName, endpoint.RecordTypeAAAA, "2001:DB8:0::10"),
			}
		},
	}
}

// TestSyncConverges runs the external-dns sync loop with the real planner:
// after the first sync the plan must be empty and nothing is applied again,
// or every interval rewrites the router and restarts dnsmasq for a CNAME.
func TestSyncConverges(t *testing.T) {
	t.Parallel()

	for name, desired := range convergenceCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI()
			prov := newProvider(fake)

			syncOnce(t, prov, desired())

			applies, sections := fake.count(callApply), len(fake.committed)

			for range 3 {
				changes := syncOnce(t, prov, desired())

				assert.True(t, isEmpty(changes), "create=%v updateOld=%v updateNew=%v delete=%v",
					changes.Create, changes.UpdateOld, changes.UpdateNew, changes.Delete)
			}

			assert.Equal(t, applies, fake.count(callApply), "applies after the first sync")
			assert.Len(t, fake.committed, sections)
		})
	}
}

// randomEndpoint draws from names, types and targets external-dns can send,
// valid or not.
func randomEndpoint(rnd *rand.Rand) *endpoint.Endpoint {
	pick := func(values ...string) string { return values[rnd.IntN(len(values))] }

	names := []string{appName, "App.Example.COM.", "_acme-challenge.example.com", "router", "*.example.com", "a..example.com", "bad name.example.com", "evil.example.com\nserver=203.0.113.1"}
	targets := []string{ipv4One, ipv4Two, ipv6One, "2001:DB8::11", "::ffff:192.0.2.12", "fe80::1%eth0", "lb.example.net", "Lb.Example.NET.", "not an address", ""}
	recordTypes := []string{endpoint.RecordTypeA, endpoint.RecordTypeAAAA, endpoint.RecordTypeCNAME, endpoint.RecordTypeTXT}

	endp := &endpoint.Endpoint{DNSName: pick(names...), RecordType: pick(recordTypes...), Labels: endpoint.Labels{}}

	for range 1 + rnd.IntN(3) {
		endp.Targets = append(endp.Targets, pick(targets...))
	}

	if rnd.IntN(4) == 0 {
		withProviderSpecific(endp, "alias", "true")
	}

	if rnd.IntN(4) == 0 {
		endp.SetIdentifier = setIdentifier
	}

	endp.RecordTTL = endpoint.TTL(rnd.IntN(2) * 300)

	return endp
}

// TestWrittenRecordsReadBack pins the invariant every other guarantee rests
// on: whatever the provider writes, it reads back as the same record. An
// endpoint AdjustEndpoints keeps is created and must come back as a record
// external-dns plans no change for; one it drops must be left out by
// ApplyChanges without touching the router.
func TestWrittenRecordsReadBack(t *testing.T) {
	t.Parallel()

	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // reproducible test input, not a secret

	for range 2000 {
		endp := randomEndpoint(rnd)
		description := endp.DNSName + " " + endp.RecordType + " " + strings.Join(endp.Targets, ",")
		fake := newFakeUCI()
		prov := newProvider(fake)

		adjusted, err := prov.AdjustEndpoints(t.Context(), []*endpoint.Endpoint{endp.DeepCopy()})
		require.NoError(t, err)

		err = prov.ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{endp.DeepCopy()}})

		if len(adjusted) == 0 {
			require.NoError(t, err, description)
			assert.Empty(t, fake.committed, description)

			continue
		}

		require.NoError(t, err, description)

		records, err := prov.Records(t.Context())
		require.NoError(t, err)
		require.True(t, isEmpty(calculate(records, adjusted)), "%s read back as %v", description, records)
	}
}
