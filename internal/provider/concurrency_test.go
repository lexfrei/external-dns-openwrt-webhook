package provider_test

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/healthserver"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/provider"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/ubus"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// stalledRouter answers reads at once from committed sections, and stalls a
// batch at its first uci add until released, as a slow router would.
type stalledRouter struct {
	values  map[string]section
	stalled chan struct{}
	release chan struct{}
}

func (r *stalledRouter) Call(_ context.Context, _, method string, _, out any) error {
	if method != "get" {
		return nil
	}

	raw, err := json.Marshal(map[string]any{keyValues: r.values})
	if err != nil {
		return errors.Wrap(err, "encode reply")
	}

	return errors.Wrap(json.Unmarshal(raw, out), "decode reply")
}

func (r *stalledRouter) Session(context.Context) (ubus.Caller, error) {
	return stalledSession{r}, nil
}

type stalledSession struct{ router *stalledRouter }

func (s stalledSession) Call(ctx context.Context, object, method string, args, out any) error {
	if method == "add" {
		close(s.router.stalled)
		<-s.router.release
	}

	return s.router.Call(ctx, object, method, args, out)
}

// Batches run in a session of their own and reads see only committed
// sections, so a slow batch must not hold up reading records or the
// readiness probe built on it.
func TestReadsDoNotWaitForABatch(t *testing.T) {
	t.Parallel()

	router := &stalledRouter{
		values:  map[string]section{"cfg1": domain(appName, ipv4One, owner)},
		stalled: make(chan struct{}),
		release: make(chan struct{}),
	}
	prov := provider.New(router, owner, endpoint.NewDomainFilter(nil))

	batch := make(chan error)

	go func() {
		batch <- prov.ApplyChanges(context.WithoutCancel(t.Context()), &plan.Changes{
			Create: []*endpoint.Endpoint{ep(aliasName, endpoint.RecordTypeA, ipv4Two)},
		})
	}()

	<-router.stalled

	reads := make(chan struct{})

	go func() {
		defer close(reads)

		records, err := prov.Records(t.Context())
		assert.NoError(t, err)
		assert.Len(t, records, 1)

		_, err = prov.AdjustEndpoints(t.Context(), []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)})
		assert.NoError(t, err)

		recorder := httptest.NewRecorder()
		healthserver.New(prov, prometheus.NewRegistry()).Readiness(recorder,
			httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", http.NoBody))
		assert.Equal(t, http.StatusOK, recorder.Code)
	}()

	select {
	case <-reads:
	case <-time.After(5 * time.Second):
		t.Error("reading waited for the batch")
	}

	close(router.release)
	require.NoError(t, <-batch)
	<-reads
}
