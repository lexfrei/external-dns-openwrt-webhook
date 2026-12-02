//go:build e2e

package e2e_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// Unscoped records reach every dnsmasq instance, not a default instance.
// This provider supports a single configured instance only.
//
//nolint:paralleltest // one shared router
func TestMultipleDNSMasqInstancesAreRejected(t *testing.T) {
	prov := newProvider(connect(t))
	record := ep("topology.e2e.example.com", endpoint.RecordTypeA, ipv4One)

	require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{record}}))
	t.Cleanup(func() {
		router(t, "uci -q delete dhcp.secondinstance; uci commit dhcp")
		assert.NoError(t, prov.ApplyChanges(context.WithoutCancel(t.Context()), &plan.Changes{Delete: []*endpoint.Endpoint{record}}))
	})

	router(t, "uci set dhcp.secondinstance=dnsmasq; uci commit dhcp")
	before := router(t, "cat /etc/config/dhcp")

	_, err := prov.Records(t.Context())
	require.ErrorContains(t, err, "multiple dnsmasq")

	err = prov.ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{record},
		Create: []*endpoint.Endpoint{ep("new.topology.e2e.example.com", endpoint.RecordTypeA, ipv4Two)},
	})
	require.ErrorContains(t, err, "multiple dnsmasq")
	assert.Equal(t, before, router(t, "cat /etc/config/dhcp"), "unsupported topology must not change any record")
	assert.Empty(t, stagedDeltas(t))
}
