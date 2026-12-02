package provider_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

func TestApplyChanges_NullEndpointsNeverReachTheRouter(t *testing.T) {
	t.Parallel()

	for name, changes := range map[string]*plan.Changes{
		"nil changes": nil,
		"create":      {Create: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One), nil}},
		"delete":      {Delete: []*endpoint.Endpoint{nil}},
		"update old":  {UpdateOld: []*endpoint.Endpoint{nil}, UpdateNew: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4Two)}},
		"update new":  {UpdateOld: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)}, UpdateNew: []*endpoint.Endpoint{nil}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI(domain(appName, ipv4One, owner))

			require.NotPanics(t, func() {
				require.Error(t, newProvider(fake).ApplyChanges(t.Context(), changes))
			})
			assert.Empty(t, fake.calls)
			assert.Zero(t, fake.sessions)
			assert.Equal(t, []string{"domain " + appName + " " + ipv4One}, fake.owned(owner))
		})
	}
}

func TestAdjustEndpoints_NullEndpointIsAnError(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI()

	require.NotPanics(t, func() {
		_, err := newProvider(fake).AdjustEndpoints(t.Context(), []*endpoint.Endpoint{nil})
		require.Error(t, err)
	})
	assert.Empty(t, fake.calls)
}
