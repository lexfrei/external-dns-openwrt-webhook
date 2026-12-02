package provider_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/healthserver"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

const (
	typeDNSMasq = "dnsmasq"
	callGet     = "uci.get"
	secondGet   = "uci.get#2"
)

func TestTopology_MultipleDNSMasqSectionsAreRejectedWithoutWrites(t *testing.T) {
	t.Parallel()

	for _, marker := range []string{owner, otherOwner, ""} {
		t.Run(marker, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI(section{keyType: typeDNSMasq}, section{keyType: typeDNSMasq}, domain(appName, ipv4One, marker))
			prov := newProvider(fake)

			records, err := prov.Records(t.Context())
			require.ErrorContains(t, err, "multiple dnsmasq")
			assert.Nil(t, records)

			err = prov.ApplyChanges(t.Context(), &plan.Changes{
				Delete: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)},
				Create: []*endpoint.Endpoint{ep(aliasName, endpoint.RecordTypeA, ipv4Two)},
			})
			require.ErrorContains(t, err, "multiple dnsmasq")
			assert.Equal(t, []string{callGet, callGet}, fake.calls)
			assert.Zero(t, fake.sessions)
			assert.Len(t, fake.committed, 3)
			assert.Equal(t, fake.committed, fake.staged)

			response := httptest.NewRecorder()
			healthserver.New(prov, prometheus.NewRegistry()).Readiness(response,
				httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", http.NoBody))
			assert.Equal(t, http.StatusServiceUnavailable, response.Code)
		})
	}
}

// A fresh single-instance read does not authorize a later mutation against a
// configuration that has changed to multiple instances.
func TestTopology_RecheckedInsideTheMutationSession(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(section{keyType: typeDNSMasq}, domain(appName, ipv4One, owner))
	fake.before = map[string]func(){secondGet: func() {
		fake.staged["second"] = section{keyType: typeDNSMasq}
		fake.committed["second"] = section{keyType: typeDNSMasq}
	}}

	err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)},
		Create: []*endpoint.Endpoint{ep(aliasName, endpoint.RecordTypeA, ipv4Two)},
	})

	require.ErrorContains(t, err, "multiple dnsmasq")
	assert.Equal(t, []string{callGet, callGet}, fake.calls, "no staging, revert or apply")
	assert.ElementsMatch(t, []string{"domain " + appName + " " + ipv4One}, fake.owned(owner))
}

// No dnsmasq section means no configured daemon, not several daemons. Such
// an inert config is allowed, as in the wire-level fake fixtures, but cannot
// serve DNS until an instance is configured.
func TestTopology_ZeroOrOneDNSMasqSectionIsNotMultiple(t *testing.T) {
	t.Parallel()

	for _, sections := range [][]section{nil, {{keyType: typeDNSMasq}}} {
		fake := newFakeUCI(sections...)
		prov := newProvider(fake)

		_, err := prov.Records(t.Context())
		require.NoError(t, err)
		require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)}}))
	}
}
