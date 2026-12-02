package healthserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/healthserver"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// routerProvider answers Records with whatever answer returns.
type routerProvider struct {
	calls  atomic.Int32
	answer func(ctx context.Context) error
}

func (p *routerProvider) Records(ctx context.Context) ([]*endpoint.Endpoint, error) {
	p.calls.Add(1)

	return nil, p.answer(ctx)
}

func (p *routerProvider) ApplyChanges(context.Context, *plan.Changes) error { return nil }

func (p *routerProvider) AdjustEndpoints(_ context.Context, endpoints []*endpoint.Endpoint) ([]*endpoint.Endpoint, error) {
	return endpoints, nil
}

func probe(ctx context.Context, server *healthserver.Server) int {
	recorder := httptest.NewRecorder()
	server.Readiness(recorder, httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", http.NoBody))

	return recorder.Code
}

// A slow router can keep a check running past a probe's own deadline. A probe
// the kubelet gives up on must not decide readiness for the probes waiting on
// the same check.
func TestReadiness_CancelledProbeDoesNotDecideForOthers(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{})
	release := make(chan struct{})

	var once sync.Once

	prov := &routerProvider{answer: func(ctx context.Context) error {
		once.Do(func() { close(entered) })

		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	server := healthserver.New(prov, prometheus.NewRegistry())

	cancelled, cancel := context.WithCancel(t.Context())

	var wg sync.WaitGroup

	wg.Go(func() { probe(cancelled, server) })
	<-entered

	var waiting int

	wg.Go(func() { waiting = probe(t.Context(), server) })

	cancel()
	close(release)
	wg.Wait()

	assert.Equal(t, http.StatusOK, waiting)
	assert.Equal(t, http.StatusOK, probe(t.Context(), server), "the cached verdict")
	assert.Equal(t, int32(1), prov.calls.Load())
}

// The verdict is cached for 30 seconds of the bubble's fake clock, so probes
// in that window do not reach the router.
func TestReadiness_CachesTheVerdictFor30Seconds(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		prov := &routerProvider{answer: func(context.Context) error { return nil }}
		server := healthserver.New(prov, prometheus.NewRegistry())

		assert.Equal(t, http.StatusOK, probe(t.Context(), server))

		synctest.Sleep(29 * time.Second)
		assert.Equal(t, http.StatusOK, probe(t.Context(), server))
		assert.Equal(t, int32(1), prov.calls.Load(), "within the TTL")

		synctest.Sleep(2 * time.Second)
		assert.Equal(t, http.StatusOK, probe(t.Context(), server))
		assert.Equal(t, int32(2), prov.calls.Load(), "after the TTL")
	})
}

// Probes that arrive together share one check of the router.
func TestReadiness_ConcurrentProbesShareOneCheck(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		prov := &routerProvider{answer: func(context.Context) error {
			time.Sleep(time.Second)

			return nil
		}}
		server := healthserver.New(prov, prometheus.NewRegistry())

		var wg sync.WaitGroup

		for range 20 {
			wg.Go(func() { assert.Equal(t, http.StatusOK, probe(t.Context(), server)) })
		}

		wg.Wait()
		assert.Equal(t, int32(1), prov.calls.Load())
	})
}

// A check that runs out of its own time says nothing about the router: the
// probe answers not ready, and the next probe checks again.
func TestReadiness_TimedOutCheckIsNotCached(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		prov := &routerProvider{}
		prov.answer = func(ctx context.Context) error {
			if prov.calls.Load() == 1 {
				<-ctx.Done()

				return ctx.Err()
			}

			return nil
		}
		server := healthserver.New(prov, prometheus.NewRegistry())

		start := time.Now()

		assert.Equal(t, http.StatusServiceUnavailable, probe(t.Context(), server))
		assert.Equal(t, healthserver.ReadinessCheckTimeout, time.Since(start), "the check's own timeout")
		assert.Equal(t, http.StatusOK, probe(t.Context(), server))
		assert.Equal(t, int32(2), prov.calls.Load())
	})
}
