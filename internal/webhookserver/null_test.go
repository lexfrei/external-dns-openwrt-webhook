package webhookserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/middleware"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/webhookserver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

const (
	recordsPath = "/records"
	adjustPath  = "/adjustendpoints"
	nullJSON    = `null`
)

type inputProvider struct{ calls int }

func (p *inputProvider) Records(context.Context) ([]*endpoint.Endpoint, error) {
	p.calls++

	return nil, nil
}

func (p *inputProvider) ApplyChanges(context.Context, *plan.Changes) error {
	p.calls++

	return nil
}

func (p *inputProvider) AdjustEndpoints(_ context.Context, records []*endpoint.Endpoint) ([]*endpoint.Endpoint, error) {
	p.calls++

	return records, nil
}

// The middleware must not turn a malformed request into a recovered 500;
// null endpoint pointers are rejected before the provider is called.
func TestRequest_NullEndpointsAreBadRequests(t *testing.T) {
	t.Parallel()

	for _, vector := range []struct{ path, body string }{
		{adjustPath, `[null]`},
		{adjustPath, nullJSON},
		{recordsPath, nullJSON},
		{recordsPath, `{"create":[null]}`},
		{recordsPath, `{"delete":[null]}`},
		{recordsPath, `{"updateOld":[null]}`},
		{recordsPath, `{"updateNew":[null]}`},
	} {
		t.Run(vector.path+" "+vector.body, func(t *testing.T) {
			t.Parallel()

			prov := &inputProvider{}
			handler := middleware.Logging(webhookserver.Handler(prov, *testFilter()))
			response := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, vector.path, strings.NewReader(vector.body))

			handler.ServeHTTP(response, request)

			assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			assert.Zero(t, prov.calls, "malformed input reached the provider")
		})
	}
}

func TestRequest_EmptyListsRemainValid(t *testing.T) {
	t.Parallel()

	for _, vector := range []struct {
		path, body string
		status     int
	}{
		{adjustPath, emptyEndpointsJSON, http.StatusOK},
		{recordsPath, emptyChangesJSON, http.StatusNoContent},
		{recordsPath, `{"create":[],"delete":[],"updateOld":[],"updateNew":[],"future":true}`, http.StatusNoContent},
	} {
		t.Run(vector.path+" "+vector.body, func(t *testing.T) {
			t.Parallel()

			prov := &inputProvider{}
			handler := middleware.Logging(webhookserver.Handler(prov, *testFilter()))
			response := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, vector.path, strings.NewReader(vector.body))

			handler.ServeHTTP(response, request)

			require.Equal(t, vector.status, response.Code, response.Body.String())
			assert.Equal(t, 1, prov.calls)
		})
	}
}
