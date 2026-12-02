package provider_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// The dnsmasq init script writes CNAME sections as --cname=<name>,<target>
// lines into its config file and domain sections into a hosts file, so a
// newline or separator in either reaches dnsmasq as a directive of its own.
func injectedEndpoints() []*endpoint.Endpoint {
	return []*endpoint.Endpoint{
		ep(aliasName, endpoint.RecordTypeCNAME, "b.example.com\nserver=203.0.113.1"),
		ep("evil.example.com\nserver=203.0.113.1", endpoint.RecordTypeCNAME, appName),
		ep("evil.example.com\naddress=/#/203.0.113.1", endpoint.RecordTypeA, ipv4One),
		ep(aliasName, endpoint.RecordTypeCNAME, "b.example.com,c.example.com"),
		ep("evil.example.com,x", endpoint.RecordTypeCNAME, appName),
		ep("app example.com", endpoint.RecordTypeA, ipv4One),
		ep("app\texample.com", endpoint.RecordTypeA, ipv4One),
		ep("app#example.com", endpoint.RecordTypeA, ipv4One),
		ep("app/example.com", endpoint.RecordTypeA, ipv4One),
		ep("-app.example.com", endpoint.RecordTypeA, ipv4One),
		ep("app-.example.com", endpoint.RecordTypeA, ipv4One),
		ep("app..example.com", endpoint.RecordTypeA, ipv4One),
		ep(".", endpoint.RecordTypeA, ipv4One),
		ep("", endpoint.RecordTypeA, ipv4One),
		ep(strings.Repeat("a", 64)+".example.com", endpoint.RecordTypeA, ipv4One),
		ep(strings.Repeat("abcdefghi.", 26)+"example.com", endpoint.RecordTypeA, ipv4One),
		ep("bücher.example.com", endpoint.RecordTypeA, ipv4One),
		ep(aliasName, endpoint.RecordTypeCNAME, ""),
		ep(aliasName, endpoint.RecordTypeCNAME, "*.example.com"),
		ep(appName, endpoint.RecordTypeAAAA, "fe80::1%eth0"),
		ep(appName, endpoint.RecordTypeAAAA, "fe80::1%x\n203.0.113.1 "+appName),
	}
}

func TestAdjustEndpoints_DropsNamesThatAreNotHostnames(t *testing.T) {
	t.Parallel()

	for _, endp := range injectedEndpoints() {
		adjusted, err := newProvider(newFakeUCI()).AdjustEndpoints(t.Context(), []*endpoint.Endpoint{endp})

		require.NoError(t, err)
		assert.Empty(t, adjusted, "%q -> %q", endp.DNSName, endp.Targets)
	}
}

func TestApplyChanges_LeavesOutNamesThatAreNotHostnames(t *testing.T) {
	t.Parallel()

	for _, endp := range injectedEndpoints() {
		fake := newFakeUCI()

		err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{endp}})

		require.NoError(t, err, "%q -> %q", endp.DNSName, endp.Targets)
		assert.Empty(t, fake.committed)
		assert.Zero(t, fake.count("uci.add"), "%q -> %q", endp.DNSName, endp.Targets)
	}
}

func TestAdjustEndpoints_KeepsHostnamesExternalDNSProduces(t *testing.T) {
	t.Parallel()

	endpoints := []*endpoint.Endpoint{
		ep("_acme-challenge.example.com", endpoint.RecordTypeCNAME, "_acme-challenge.example.net."),
		ep("App.Example.COM.", endpoint.RecordTypeA, ipv4One),
		ep("xn--bcher-kva.example.com", endpoint.RecordTypeAAAA, ipv6One),
		ep("router", endpoint.RecordTypeA, ipv4One),
		ep("0-1.example.com", endpoint.RecordTypeA, ipv4One),
		ep(strings.Repeat("a", 63)+".example.com", endpoint.RecordTypeA, ipv4One),
	}

	adjusted, err := newProvider(newFakeUCI()).AdjustEndpoints(t.Context(), endpoints)

	require.NoError(t, err)
	assert.Len(t, adjusted, len(endpoints))
}
