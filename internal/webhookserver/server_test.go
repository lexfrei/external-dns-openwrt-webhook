package webhookserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/webhookserver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// Media type external-dns sends and expects, see provider/webhook/api in external-dns.
const mediaType = "application/external.dns.webhook+json;version=1"

const (
	ipv4One   = "192.0.2.10"
	ipv4Two   = "192.0.2.11"
	appName   = "app.example.com"
	aliasName = "alias.example.com"
)

type fakeProvider struct {
	records []*endpoint.Endpoint
	applied *plan.Changes
	err     error
}

func (f *fakeProvider) Records(context.Context) ([]*endpoint.Endpoint, error) {
	return f.records, f.err
}

func (f *fakeProvider) ApplyChanges(_ context.Context, changes *plan.Changes) error {
	f.applied = changes

	return f.err
}

func (f *fakeProvider) AdjustEndpoints(_ context.Context, endpoints []*endpoint.Endpoint) ([]*endpoint.Endpoint, error) {
	return endpoints[:1], f.err
}

func testFilter() *endpoint.DomainFilter {
	return endpoint.NewDomainFilterWithExclusions([]string{"example.com"}, []string{"internal.example.com"})
}

// do sends a request the way external-dns does: bodies are its own types
// marshalled to JSON.
func do(t *testing.T, prov *fakeProvider, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()

	filter := testFilter()
	handler := webhookserver.Handler(prov, *filter)

	var payload bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&payload).Encode(body))
	}

	request := httptest.NewRequestWithContext(t.Context(), method, path, &payload)
	request.Header.Set("Accept", mediaType)
	request.Header.Set("Content-Type", mediaType)

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	return recorder
}

func sampleEndpoints() []*endpoint.Endpoint {
	return []*endpoint.Endpoint{
		{DNSName: appName, RecordType: endpoint.RecordTypeA, Targets: endpoint.Targets{ipv4One, ipv4Two}},
		{DNSName: aliasName, RecordType: endpoint.RecordTypeCNAME, Targets: endpoint.Targets{appName}},
	}
}

func TestNegotiate_FilterIsReadableByExternalDNS(t *testing.T) {
	t.Parallel()

	response := do(t, &fakeProvider{}, http.MethodGet, "/", nil)

	require.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, mediaType, response.Header().Get("Content-Type"))

	var negotiated endpoint.DomainFilter

	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &negotiated))
	assert.True(t, negotiated.Match(appName))
	assert.False(t, negotiated.Match("app.internal.example.com"))
	assert.False(t, negotiated.Match("app.example.org"))
}

func TestGetRecords(t *testing.T) {
	t.Parallel()

	response := do(t, &fakeProvider{records: sampleEndpoints()}, http.MethodGet, recordsPath, nil)

	require.Equal(t, http.StatusOK, response.Code)

	var records []*endpoint.Endpoint

	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &records))
	require.Len(t, records, 2)
	assert.Equal(t, appName, records[0].DNSName)
	assert.Equal(t, endpoint.RecordTypeA, records[0].RecordType)
	assert.Equal(t, endpoint.Targets{ipv4One, ipv4Two}, records[0].Targets)
	assert.Equal(t, endpoint.RecordTypeCNAME, records[1].RecordType)
}

func TestGetRecords_ProviderError(t *testing.T) {
	t.Parallel()

	response := do(t, &fakeProvider{err: errors.New("router unreachable")}, http.MethodGet, recordsPath, nil)

	assert.Equal(t, http.StatusInternalServerError, response.Code)
}

func TestSetRecords_PassesChangesToProvider(t *testing.T) {
	t.Parallel()

	prov := &fakeProvider{}
	endpoints := sampleEndpoints()

	response := do(t, prov, http.MethodPost, recordsPath, &plan.Changes{
		Create:    endpoints[:1],
		UpdateOld: endpoints[1:],
		UpdateNew: endpoints[1:],
		Delete:    endpoints[:1],
	})

	require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
	require.NotNil(t, prov.applied)
	require.Len(t, prov.applied.Create, 1)
	assert.Equal(t, appName, prov.applied.Create[0].DNSName)
	assert.Equal(t, endpoint.Targets{ipv4One, ipv4Two}, prov.applied.Create[0].Targets)
	require.Len(t, prov.applied.UpdateOld, 1)
	require.Len(t, prov.applied.UpdateNew, 1)
	assert.Equal(t, endpoint.RecordTypeCNAME, prov.applied.UpdateNew[0].RecordType)
	require.Len(t, prov.applied.Delete, 1)
}

func TestSetRecords_ProviderError(t *testing.T) {
	t.Parallel()

	prov := &fakeProvider{err: errors.New("apply failed")}

	response := do(t, prov, http.MethodPost, recordsPath, &plan.Changes{Create: sampleEndpoints()})

	assert.Equal(t, http.StatusInternalServerError, response.Code)
}

func TestSetRecords_MalformedBody(t *testing.T) {
	t.Parallel()

	prov := &fakeProvider{}

	response := do(t, prov, http.MethodPost, recordsPath, "not a changes object")

	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Nil(t, prov.applied)
}

func TestAdjustRecords_ReturnsProviderResult(t *testing.T) {
	t.Parallel()

	response := do(t, &fakeProvider{}, http.MethodPost, adjustPath, sampleEndpoints())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var adjusted []*endpoint.Endpoint

	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &adjusted))
	require.Len(t, adjusted, 1)
	assert.Equal(t, appName, adjusted[0].DNSName)
}

// A field a newer external-dns adds must not turn every apply into a 400,
// which external-dns never retries.
func TestSetRecords_IgnoresUnknownFields(t *testing.T) {
	t.Parallel()

	prov := &fakeProvider{}
	body := json.RawMessage(`{"create":[{"dnsName":"` + appName + `","recordType":"A","targets":["` + ipv4One + `"],"future":1}],"future":[]}`)

	response := do(t, prov, http.MethodPost, recordsPath, body)

	require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
	require.NotNil(t, prov.applied)
	assert.Equal(t, []*endpoint.Endpoint{{DNSName: appName, RecordType: endpoint.RecordTypeA, Targets: endpoint.Targets{ipv4One}}}, prov.applied.Create)
}

// A plan of tens of thousands of records, over 5 MiB, is accepted; a body
// beyond the webhook's own 32 MiB resource limit gets 413. external-dns does
// not cap the requests it sends.
func TestSetRecords_IndependentRequestBodyLimit(t *testing.T) {
	t.Parallel()

	endpoints := make([]*endpoint.Endpoint, 0, 80000)
	for index := range 80000 {
		endpoints = append(endpoints, &endpoint.Endpoint{DNSName: fmt.Sprintf("host%d.example.com", index), RecordType: endpoint.RecordTypeA, Targets: endpoint.Targets{ipv4One}})
	}

	body, err := json.Marshal(&plan.Changes{Create: endpoints})
	require.NoError(t, err)
	require.Greater(t, len(body), 5<<20)

	response := do(t, &fakeProvider{}, http.MethodPost, recordsPath, json.RawMessage(body))
	assert.Equal(t, http.StatusNoContent, response.Code)

	oversized := json.RawMessage(`{"create":[],"pad":"` + strings.Repeat("x", 32<<20) + `"}`)
	response = do(t, &fakeProvider{}, http.MethodPost, recordsPath, oversized)
	assert.Equal(t, http.StatusRequestEntityTooLarge, response.Code)
}
