package healthserver

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/api/health"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/dnsmetrics"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/provider"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/singleflight"
)

type readinessCache struct {
	isReady   bool
	checkedAt time.Time
	mu        sync.RWMutex
}

const readinessCacheTTL = 30 * time.Second

// ReadinessCheckTimeout bounds one readiness check. It stays under the
// health server's write timeout, so that a check that runs out of time can
// still answer the probe.
const ReadinessCheckTimeout = 8 * time.Second

// Server serves liveness, readiness and metrics.
type Server struct {
	provider       provider.DNSProvider
	registry       *prometheus.Registry
	readinessCache *readinessCache
	checkGroup     singleflight.Group
}

// New returns a health server that exports the metrics in registry.
func New(prov provider.DNSProvider, registry *prometheus.Registry) *Server {
	return &Server{
		provider:       prov,
		registry:       registry,
		readinessCache: &readinessCache{},
	}
}

// Liveness answers GET /healthz.
func (s *Server) Liveness(w http.ResponseWriter, _ *http.Request) {
	writeStatus(w, http.StatusOK, health.Ok, "Service is alive")
}

// Readiness answers GET /readyz by reading the records from the router. The
// result is cached for readinessCacheTTL, and concurrent requests share one
// check.
func (s *Server) Readiness(w http.ResponseWriter, r *http.Request) {
	// The check runs once for every probe waiting in singleflight, so no
	// single probe's cancellation may end it.
	ctx := context.WithoutCancel(r.Context())

	// The cache is read inside singleflight, so a caller cannot miss a
	// result that another caller is about to store.
	result, _, _ := s.checkGroup.Do("readiness", func() (any, error) {
		if cached, ok := s.getCachedReadiness(); ok {
			return cached, nil
		}

		return s.checkProviderReadiness(ctx), nil
	})

	isReady, _ := result.(bool)
	if !isReady {
		writeStatus(w, http.StatusServiceUnavailable, health.Error, "Service is not ready")

		return
	}

	writeStatus(w, http.StatusOK, health.Ok, "Service is ready")
}

// Metrics answers GET /metrics.
func (s *Server) Metrics(w http.ResponseWriter, r *http.Request) {
	promhttp.HandlerFor(s.registry, promhttp.HandlerOpts{}).ServeHTTP(w, r)
}

func (s *Server) getCachedReadiness() (bool, bool) {
	s.readinessCache.mu.RLock()
	defer s.readinessCache.mu.RUnlock()

	cacheAge := time.Since(s.readinessCache.checkedAt)
	dnsmetrics.ReadinessCacheAge.Set(cacheAge.Seconds())

	if cacheAge < readinessCacheTTL {
		dnsmetrics.ReadinessCacheHits.Inc()

		return s.readinessCache.isReady, true
	}

	dnsmetrics.ReadinessCacheMisses.Inc()

	return false, false
}

// checkProviderReadiness does not cache a check that was cut short: it says
// nothing about the router.
func (s *Server) checkProviderReadiness(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, ReadinessCheckTimeout)
	defer cancel()

	_, err := s.provider.Records(ctx)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}

	s.readinessCache.mu.Lock()
	s.readinessCache.isReady = (err == nil)
	s.readinessCache.checkedAt = time.Now()
	s.readinessCache.mu.Unlock()

	return err == nil
}

func writeStatus(w http.ResponseWriter, code int, status health.HealthStatusStatus, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(health.HealthStatus{Status: &status, Message: &message})
}
