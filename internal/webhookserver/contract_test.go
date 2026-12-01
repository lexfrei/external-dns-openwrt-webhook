package webhookserver_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/webhookserver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/pkg/apis/externaldns"
	"sigs.k8s.io/external-dns/plan"
	extdnsprovider "sigs.k8s.io/external-dns/provider"
	"sigs.k8s.io/external-dns/provider/webhook"
)

// connect negotiates with the webhook through the client external-dns itself
// runs, so every test below speaks the wire protocol exactly as it does:
// media type, paths, status codes and JSON.
func connect(t *testing.T, prov *fakeProvider) extdnsprovider.Provider {
	t.Helper()

	server := httptest.NewServer(webhookserver.Handler(prov, *testFilter()))
	t.Cleanup(server.Close)

	client, err := webhook.New(t.Context(), &externaldns.Config{
		WebhookProviderURL:          server.URL,
		WebhookProviderReadTimeout:  5 * time.Second,
		WebhookProviderWriteTimeout: 5 * time.Second,
	}, nil)
	require.NoError(t, err)

	return client
}

func TestExternalDNSContract_Negotiate(t *testing.T) {
	t.Parallel()

	filter := connect(t, &fakeProvider{}).GetDomainFilter()

	assert.True(t, filter.Match(appName))
	assert.False(t, filter.Match("app.internal.example.com"))
	assert.False(t, filter.Match("app.example.org"))
}

func TestExternalDNSContract_Records(t *testing.T) {
	t.Parallel()

	records, err := connect(t, &fakeProvider{records: sampleEndpoints()}).Records(t.Context())

	require.NoError(t, err)
	assert.Equal(t, sampleEndpoints(), records)
}

func TestExternalDNSContract_ApplyChanges(t *testing.T) {
	t.Parallel()

	prov := &fakeProvider{}
	endpoints := sampleEndpoints()
	changes := &plan.Changes{
		Create:    endpoints[:1],
		UpdateOld: endpoints[1:],
		UpdateNew: endpoints[1:],
		Delete:    endpoints[:1],
	}

	require.NoError(t, connect(t, prov).ApplyChanges(t.Context(), changes))
	assert.Equal(t, changes, prov.applied)
}

func TestExternalDNSContract_AdjustEndpoints(t *testing.T) {
	t.Parallel()

	adjusted, err := connect(t, &fakeProvider{}).AdjustEndpoints(sampleEndpoints())

	require.NoError(t, err)
	assert.Equal(t, sampleEndpoints()[:1], adjusted)
}

// external-dns retries a soft error on the next sync and gives up on any
// other. A router failure must come back soft, or one unreachable router
// stops record management until external-dns restarts.
func TestExternalDNSContract_ProviderFailuresAreRetried(t *testing.T) {
	t.Parallel()

	prov := &fakeProvider{}
	client := connect(t, prov)
	prov.err = errors.New("router unreachable")

	_, err := client.Records(t.Context())
	require.ErrorIs(t, err, extdnsprovider.SoftError, "records")

	err = client.ApplyChanges(t.Context(), &plan.Changes{Create: sampleEndpoints()})
	require.ErrorIs(t, err, extdnsprovider.SoftError, "apply changes")

	_, err = client.AdjustEndpoints(sampleEndpoints())
	require.ErrorIs(t, err, extdnsprovider.SoftError, "adjust endpoints")
}

// The external-dns v0.24.0 client retries only 500 to 510 on the next sync;
// any other non-success status, 429 included, is a permanent error. The
// handlers therefore answer every failure that may pass with 500. The server
// below answers negotiation through the real handler and everything else
// with a fixed status, so the test sees the client's own classification.
func TestExternalDNSContract_OnlyServerErrorsAreRetried(t *testing.T) {
	t.Parallel()

	for status, retried := range map[int]bool{
		http.StatusInternalServerError: true,
		http.StatusServiceUnavailable:  true,
		http.StatusTooManyRequests:     false,
		http.StatusBadRequest:          false,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			handler := webhookserver.Handler(&fakeProvider{}, *testFilter())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" {
					handler.ServeHTTP(w, r)

					return
				}

				w.WriteHeader(status)
			}))
			t.Cleanup(server.Close)

			client, err := webhook.New(t.Context(), &externaldns.Config{
				WebhookProviderURL:          server.URL,
				WebhookProviderReadTimeout:  5 * time.Second,
				WebhookProviderWriteTimeout: 5 * time.Second,
			}, nil)
			require.NoError(t, err)

			err = client.ApplyChanges(t.Context(), &plan.Changes{Create: sampleEndpoints()})
			require.Error(t, err)
			assert.Equal(t, retried, errors.Is(err, extdnsprovider.SoftError))
		})
	}
}
