// Package webhookserver serves the external-dns webhook API.
package webhookserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/api/webhook"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/provider"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// The wire contract with external-dns v0.24.0 (sigs.k8s.io/external-dns/provider/webhook):
// bodies are its own endpoint and plan types as JSON, decoded leniently so a
// field a newer release adds is ignored; successful responses carry
// mediaType. The client turns 500 to 510 into a soft error, which its
// controller logs and retries on the next sync. Any other failure, a 4xx
// (429 and 413 included) or the request outliving the client's read plus
// write timeout (--webhook-provider-read-timeout 5s and
// --webhook-provider-write-timeout 10s by default), ends the controller's
// Run, and external-dns exits (controller/controller.go Run,
// controller/execute.go). So a provider failure is a 500, and a 400 is
// reserved for a request that can never succeed. A request must be one JSON
// document within maxRequestBodySize, this webhook's own resource limit;
// external-dns limits the responses it reads, not the requests it sends.
// The install examples set both client timeouts to 60s, 120s in all, and a
// larger plan may need more. The negotiate body is an endpoint.DomainFilter,
// whose JSON differs from the Filters schema in api/webhook/openapi.yaml.
// The TestExternalDNSContract tests pin this with the external-dns client
// itself.
//
// The bodies are encoded with the v1 encoding/json API on purpose: the
// endpoint and plan types carry tags and Marshaler methods written for it,
// and v2 defaults would write "recordTTL":0 and [] for nil slices and
// silently drop keys sent in another case. The contract tests use one JSON
// package on both sides, so the TestGolden tests pin the bytes as well.
const (
	mediaType = "application/external.dns.webhook+json;version=1"

	// An independent request resource limit, not the client's response limit.
	maxRequestBodySize = 32 << 20

	errorKey = "error"
)

// Server implements the webhook.ServerInterface for external-dns webhook protocol.
type Server struct {
	provider provider.DNSProvider
	filter   endpoint.DomainFilter
}

func New(prov provider.DNSProvider, filter endpoint.DomainFilter) *Server {
	return &Server{
		provider: prov,
		filter:   filter,
	}
}

// Handler routes the webhook API to a Server and answers requests the
// generated router rejects with 400.
func Handler(prov provider.DNSProvider, filter endpoint.DomainFilter) http.Handler {
	mux := http.NewServeMux()

	webhook.HandlerWithOptions(New(prov, filter), webhook.StdHTTPServerOptions{
		BaseRouter: mux,
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.WarnContext(r.Context(), "webhook request rejected", errorKey, err, "method", r.Method, "path", r.URL.Path)
			http.Error(w, err.Error(), http.StatusBadRequest)
		},
	})

	return mux
}

// Negotiate answers GET / with the domain filter.
func (s *Server) Negotiate(w http.ResponseWriter, r *http.Request, _ webhook.NegotiateParams) {
	slog.DebugContext(r.Context(), "negotiate called")
	reply(w, http.StatusOK, &s.filter)
}

// GetRecords answers GET /records with the records the provider manages.
func (s *Server) GetRecords(w http.ResponseWriter, r *http.Request, _ webhook.GetRecordsParams) {
	endpoints, err := s.provider.Records(r.Context())
	if err != nil {
		fail(w, r, http.StatusInternalServerError, "failed to get records", err)

		return
	}

	reply(w, http.StatusOK, endpoints)
}

// SetRecords answers POST /records.
func (s *Server) SetRecords(w http.ResponseWriter, r *http.Request, _ webhook.SetRecordsParams) {
	var changes *plan.Changes

	if !decode(w, r, &changes) {
		return
	}

	err := provider.ValidateChanges(changes)
	if err != nil {
		fail(w, r, http.StatusBadRequest, "invalid request body", err)

		return
	}

	slog.DebugContext(r.Context(), "applying changes",
		"create", len(changes.Create), "update", len(changes.UpdateNew), "delete", len(changes.Delete))

	err = s.provider.ApplyChanges(r.Context(), changes)
	if err != nil {
		fail(w, r, http.StatusInternalServerError, "failed to apply changes", err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// AdjustRecords answers POST /adjustendpoints with the endpoints as the provider adjusts them.
func (s *Server) AdjustRecords(w http.ResponseWriter, r *http.Request, _ webhook.AdjustRecordsParams) {
	var endpoints *[]*endpoint.Endpoint

	if !decode(w, r, &endpoints) {
		return
	}

	if endpoints == nil {
		fail(w, r, http.StatusBadRequest, "invalid request body", errors.New("endpoints must not be null"))

		return
	}

	err := provider.ValidateEndpoints(*endpoints)
	if err != nil {
		fail(w, r, http.StatusBadRequest, "invalid request body", err)

		return
	}

	adjusted, err := s.provider.AdjustEndpoints(r.Context(), *endpoints)
	if err != nil {
		fail(w, r, http.StatusInternalServerError, "failed to adjust endpoints", err)

		return
	}

	reply(w, http.StatusOK, adjusted)
}

// decode reads a request body into out and answers 413 or 400 when it cannot.
func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodySize))

	err := decoder.Decode(out)
	if err == nil {
		var extra json.RawMessage

		err = decoder.Decode(&extra)
		if errors.Is(err, io.EOF) {
			return true
		}

		if err == nil {
			err = errors.New("request must contain one JSON document")
		}
	}

	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		fail(w, r, http.StatusRequestEntityTooLarge, "request body too large", err)
	} else {
		fail(w, r, http.StatusBadRequest, "invalid request body", err)
	}

	return false
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", mediaType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, r *http.Request, status int, message string, err error) {
	slog.ErrorContext(r.Context(), message, errorKey, err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{errorKey: message})
}
