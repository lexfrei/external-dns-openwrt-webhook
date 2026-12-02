package webhookserver_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// The handlers encode and decode external-dns's own types with the v1
// encoding/json API, whose options match the tags and Marshaler methods
// those types were written for. The contract tests run the same package on
// both sides, so a change of JSON semantics would pass them unnoticed; these
// tests pin the bytes instead. The request bodies in testdata were captured
// from the external-dns v0.24.0 webhook client.

func golden(t *testing.T, name string) []byte {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)

	return raw
}

func TestGolden_ResponseBytes(t *testing.T) {
	t.Parallel()

	records := sampleEndpoints()
	records[0].RecordTTL = 0

	for _, vector := range []struct {
		file, method, path string
		body               any
	}{
		{"response-negotiate.json", http.MethodGet, "/", nil},
		{"response-records.json", http.MethodGet, "/records", nil},
		{"response-adjustendpoints.json", http.MethodPost, "/adjustendpoints", json.RawMessage(golden(t, "request-adjustendpoints.json"))},
	} {
		t.Run(vector.path, func(t *testing.T) {
			t.Parallel()

			response := do(t, &fakeProvider{records: records}, vector.method, vector.path, vector.body)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.Equal(t, string(golden(t, vector.file)), response.Body.String())
		})
	}
}

func TestGolden_RequestsFromTheExternalDNSClient(t *testing.T) {
	t.Parallel()

	prov := &fakeProvider{}

	response := do(t, prov, http.MethodPost, "/records", json.RawMessage(golden(t, "request-records.json")))

	require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())

	full := &endpoint.Endpoint{
		DNSName: appName, Targets: endpoint.Targets{ipv4One, ipv4Two}, RecordType: endpoint.RecordTypeA, RecordTTL: 300,
		Labels:           endpoint.Labels{"owner": "default"},
		ProviderSpecific: endpoint.ProviderSpecific{{Name: "webhook/foo", Value: "bar"}},
	}
	alias := &endpoint.Endpoint{
		DNSName: aliasName, Targets: endpoint.Targets{appName}, RecordType: endpoint.RecordTypeCNAME, SetIdentifier: "blue",
	}

	assert.Equal(t, &plan.Changes{
		Create: []*endpoint.Endpoint{full}, UpdateOld: []*endpoint.Endpoint{alias},
		UpdateNew: []*endpoint.Endpoint{alias}, Delete: []*endpoint.Endpoint{full},
	}, prov.applied)
}

// encoding/json v1 matches keys without regard to case and ignores unknown
// ones; the handlers keep both, so a body from another client or a future
// external-dns still decodes.
func TestGolden_RequestWithOtherCaseAndUnknownFields(t *testing.T) {
	t.Parallel()

	prov := &fakeProvider{}

	response := do(t, prov, http.MethodPost, "/records", json.RawMessage(golden(t, "request-records-variant.json")))

	require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
	assert.Equal(t, &plan.Changes{
		Create:    []*endpoint.Endpoint{{DNSName: appName, Targets: endpoint.Targets{ipv4One}, RecordType: endpoint.RecordTypeA, RecordTTL: 300}},
		UpdateOld: []*endpoint.Endpoint{},
		Delete:    []*endpoint.Endpoint{{DNSName: "old.example.com", Targets: endpoint.Targets{ipv4Two}, RecordType: endpoint.RecordTypeA}},
	}, prov.applied)
}
