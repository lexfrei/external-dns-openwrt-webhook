// Package middleware holds HTTP middleware shared by the servers.
package middleware

import (
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"time"
)

type responseWriter struct {
	http.ResponseWriter

	status      int
	wroteHeader bool
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.status = code
	rw.wroteHeader = true
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(body []byte) (int, error) {
	rw.wroteHeader = true

	return rw.ResponseWriter.Write(body) //nolint:wrapcheck // a ResponseWriter's errors pass through unchanged
}

// Logging logs every request at a level that follows its status, and turns a
// panic in next into a 500. A panic after the header has gone out cannot
// change the status; the response is aborted instead, so the client sees it
// is incomplete. http.ErrAbortHandler, which aborts a response on purpose,
// passes through. Successful requests to quietPaths, such as probes
// and metrics scrapes that arrive every few seconds, are logged at debug.
func Logging(next http.Handler, quietPaths ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		wrapped := &responseWriter{ResponseWriter: w, status: http.StatusOK}

		defer func() {
			err := recover()
			if err == http.ErrAbortHandler { //nolint:errorlint,err113 // recover returns the panic value itself
				panic(err)
			}

			if err != nil {
				slog.ErrorContext(r.Context(), "panic recovered",
					"error", fmt.Sprintf("%v", err),
					"stack", string(debug.Stack()),
					"method", r.Method,
					"path", r.URL.Path)

				if wrapped.wroteHeader {
					panic(http.ErrAbortHandler)
				}

				http.Error(wrapped, "Internal Server Error", http.StatusInternalServerError)

				return
			}

			level := slog.LevelInfo

			switch {
			case wrapped.status >= http.StatusInternalServerError:
				level = slog.LevelError
			case wrapped.status >= http.StatusBadRequest:
				level = slog.LevelWarn
			case slices.Contains(quietPaths, r.URL.Path):
				level = slog.LevelDebug
			}

			slog.Log(r.Context(), level, "request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", wrapped.status,
				"duration", time.Since(start))
		}()

		next.ServeHTTP(wrapped, r)
	})
}
