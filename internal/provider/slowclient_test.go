package provider_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/webhookserver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/provider/webhook"
)

// Network I/O is outside a synctest bubble's fake clock. This test waits on
// real time to exercise the actual external-dns HTTP client's timeout.
func TestTransaction_ClientWaitsForTheEntireSlowBatch(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(cname(nameA, nameB, owner), cname(nameB, transactionTarget, owner))
	fake.before = map[string]func(){firstAdd: func() { time.Sleep(16 * time.Second) }}
	server := httptest.NewServer(webhookserver.Handler(newProvider(fake), *endpoint.NewDomainFilter(nil)))
	t.Cleanup(server.Close)

	client, err := webhook.New(t.Context(), &externaldns.Config{
		WebhookProviderURL:          server.URL,
		WebhookProviderReadTimeout:  60 * time.Second,
		WebhookProviderWriteTimeout: 60 * time.Second,
	}, nil)
	require.NoError(t, err)

	start := time.Now()

	require.NoError(t, client.ApplyChanges(t.Context(), directionSwap()))

	assert.GreaterOrEqual(t, time.Since(start), 16*time.Second)
	assert.ElementsMatch(t, []string{"cname " + nameA + " " + transactionTarget, "cname " + nameB + " " + nameA}, fake.owned(owner))
	assert.Equal(t, 1, fake.count(callApply))
}
