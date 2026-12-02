package webhookserver_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/middleware"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/webhookserver"
	"github.com/stretchr/testify/assert"
)

const (
	emptyEndpointsJSON = `[]`
	emptyChangesJSON   = `{}`
)

// The full body must be checked before invoking the provider: the first
// document alone may be valid even when another document, garbage or an
// oversized whitespace suffix follows it.
func TestRequest_EntireBodyIsValidatedBeforeCallingProvider(t *testing.T) {
	t.Parallel()

	for _, endpoint := range []struct {
		path, body string
		success    int
	}{
		{recordsPath, emptyChangesJSON, http.StatusNoContent},
		{adjustPath, emptyEndpointsJSON, http.StatusOK},
	} {
		for _, suffix := range []struct {
			name, text string
			status     int
			calls      int
		}{
			{"garbage", " invalid", http.StatusBadRequest, 0},
			{"second document", " {}", http.StatusBadRequest, 0},
			{"second null", " null", http.StatusBadRequest, 0},
			{"oversized whitespace", strings.Repeat(" ", 33<<20), http.StatusRequestEntityTooLarge, 0},
			{"trailing whitespace", strings.Repeat(" \t\r\n", 1000), endpoint.success, 1},
		} {
			t.Run(endpoint.path+" "+suffix.name, func(t *testing.T) {
				t.Parallel()

				prov := &inputProvider{}
				handler := middleware.Logging(webhookserver.Handler(prov, *testFilter()))
				response := httptest.NewRecorder()
				request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, endpoint.path,
					strings.NewReader(endpoint.body+suffix.text))

				handler.ServeHTTP(response, request)

				assert.Equal(t, suffix.status, response.Code, response.Body.String())
				assert.Equal(t, suffix.calls, prov.calls)
			})
		}
	}
}
