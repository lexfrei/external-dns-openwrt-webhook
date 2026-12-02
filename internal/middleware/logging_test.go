package middleware_test

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	probePath = "/readyz"
	panicPath = "/panic"
	levelInfo = "INFO"
	levelWarn = "WARN"
)

// captureLogs replaces the process-wide slog default for the test, which is
// why the tests in this package do not run in parallel.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer

	previous := slog.Default()

	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return &buf
}

type logLine struct {
	Level  string `json:"level"`
	Msg    string `json:"msg"`
	Path   string `json:"path"`
	Status int    `json:"status"`
}

func lastLine(t *testing.T, buf *bytes.Buffer) logLine {
	t.Helper()

	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))

	var line logLine

	require.NoError(t, json.Unmarshal(lines[len(lines)-1], &line), buf.String())

	return line
}

func serve(t *testing.T, handler http.Handler, path string) {
	t.Helper()

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody))
}

func status(code int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
}

//nolint:paralleltest // replaces the process-wide slog default
func TestLogging_LevelFollowsStatus(t *testing.T) {
	for code, level := range map[int]string{
		http.StatusOK:                  levelInfo,
		http.StatusNoContent:           levelInfo,
		http.StatusBadRequest:          levelWarn,
		http.StatusNotFound:            levelWarn,
		http.StatusInternalServerError: "ERROR",
	} {
		buf := captureLogs(t)

		serve(t, middleware.Logging(status(code)), "/records")

		line := lastLine(t, buf)
		assert.Equal(t, level, line.Level, "status %d", code)
		assert.Equal(t, code, line.Status)
		assert.Equal(t, "/records", line.Path)
	}
}

//nolint:paralleltest // replaces the process-wide slog default
func TestLogging_QuietPathsAtDebugUnlessTheyFail(t *testing.T) {
	handler := func(code int) http.Handler { return middleware.Logging(status(code), probePath, "/metrics") }

	buf := captureLogs(t)

	serve(t, handler(http.StatusOK), probePath)
	assert.Equal(t, "DEBUG", lastLine(t, buf).Level)

	buf = captureLogs(t)

	serve(t, handler(http.StatusOK), "/metrics")
	assert.Equal(t, "DEBUG", lastLine(t, buf).Level)

	buf = captureLogs(t)

	serve(t, handler(http.StatusServiceUnavailable), probePath)
	assert.Equal(t, "ERROR", lastLine(t, buf).Level, "a failing probe is still worth seeing")

	buf = captureLogs(t)

	serve(t, handler(http.StatusOK), "/healthz")
	assert.Equal(t, levelInfo, lastLine(t, buf).Level, "only the listed paths are quiet")
}

//nolint:paralleltest // replaces the process-wide slog default
func TestLogging_PanicBecomes500AndTheServerKeepsServing(t *testing.T) {
	buf := captureLogs(t)

	server := httptest.NewServer(middleware.Logging(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == panicPath {
			panic("handler bug")
		}

		w.WriteHeader(http.StatusOK)
	})))
	t.Cleanup(server.Close)

	for path, want := range map[string]int{panicPath: http.StatusInternalServerError, "/ok": http.StatusOK} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, http.NoBody)
		require.NoError(t, err)

		response, err := server.Client().Do(request)
		require.NoError(t, err, path)
		require.NoError(t, response.Body.Close())
		assert.Equal(t, want, response.StatusCode, path)
	}

	assert.Contains(t, buf.String(), "handler bug")
}

// net/http aborts a response on purpose with http.ErrAbortHandler; the
// middleware must pass that through instead of answering 500.
//
//nolint:paralleltest // replaces the process-wide slog default
func TestLogging_ErrAbortHandlerAbortsTheResponse(t *testing.T) {
	buf := captureLogs(t)

	server := httptest.NewServer(middleware.Logging(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})))
	t.Cleanup(server.Close)

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, http.NoBody)
	require.NoError(t, err)

	response, err := server.Client().Do(request)
	if err == nil {
		_ = response.Body.Close()
	}

	require.Error(t, err, "the client must see the aborted connection, not a 500")
	assert.NotContains(t, buf.String(), "panic recovered")
}

// Once the status line has gone out, a second header cannot be sent. The
// response is cut off so the client sees it is incomplete, instead of a 200
// with an error page appended to it.
//
//nolint:paralleltest // replaces the process-wide slog default
func TestLogging_PanicAfterTheHeaderCutsTheResponseOff(t *testing.T) {
	buf := captureLogs(t)

	server := httptest.NewServer(middleware.Logging(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		// More than the server buffers, so the header reaches the client.
		_, _ = w.Write([]byte(strings.Repeat("x", 64<<10)))

		panic("handler bug")
	})))
	t.Cleanup(server.Close)

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, http.NoBody)
	require.NoError(t, err)

	response, err := server.Client().Do(request)
	require.NoError(t, err)

	body, err := io.ReadAll(response.Body)
	require.NoError(t, response.Body.Close())

	assert.Equal(t, http.StatusOK, response.StatusCode)
	require.Error(t, err, "the cut-off body must be visible to the client")
	assert.NotContains(t, string(body), "Internal Server Error")
	assert.Contains(t, buf.String(), "handler bug")
}
