package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	shortGrace = 50 * time.Millisecond
	waitLimit  = 5 * time.Second
)

// newServer returns a server on a port the system picks when it binds, and a
// channel that delivers the address it listens on. Probing for a free port
// first races with every other socket on the host.
func newServer(handler http.Handler, writeTimeout time.Duration) (*http.Server, <-chan string) {
	listening := make(chan string, 1)

	return &http.Server{
		Addr:              "127.0.0.1:0",
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		WriteTimeout:      writeTimeout,
		BaseContext: func(listener net.Listener) context.Context {
			listening <- listener.Addr().String()

			return context.Background()
		},
	}, listening
}

func await(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-done:
	case <-time.After(waitLimit):
		require.FailNow(t, "timed out waiting: "+what)
	}
}

// startServe runs serve and returns, once every server listens, their
// addresses in the order of the listening channels given.
func startServe(t *testing.T, servers map[string]*http.Server, listening ...<-chan string) (
	context.CancelFunc, <-chan time.Time, []string,
) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	returned := make(chan time.Time, 1)
	failed := make(chan struct{})

	go func() {
		err := serve(ctx, servers, shortGrace)
		if err != nil {
			assert.NoError(t, err)
			close(failed)
		}

		returned <- time.Now()
	}()

	addrs := make([]string, 0, len(listening))

	for _, ready := range listening {
		select {
		case addr := <-ready:
			addrs = append(addrs, addr)
		case <-failed:
			require.FailNow(t, "serve failed before its servers listened")
		case <-time.After(waitLimit):
			require.FailNow(t, "servers did not start listening")
		}
	}

	return cancel, returned, addrs
}

func waitReturn(t *testing.T, returned <-chan time.Time, begin time.Time) time.Duration {
	t.Helper()

	select {
	case stopped := <-returned:
		return stopped.Sub(begin)
	case <-time.After(waitLimit):
		require.FailNow(t, "serve did not return")

		return 0
	}
}

type answer struct {
	status int
	body   string
}

// post sends one request and delivers its answer; a request that fails, as
// every request still open when the test ends does, delivers nothing.
func post(t *testing.T, addr string) <-chan answer {
	t.Helper()

	answers := make(chan answer, 1)

	go func() {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/", http.NoBody)
		if err != nil {
			return
		}

		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return
		}

		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if err == nil {
			answers <- answer{response.StatusCode, string(body)}
		}
	}()

	return answers
}

// blocking returns a handler that holds every request until its client
// goes away, and a channel closed when the first request arrives.
func blocking() (http.Handler, <-chan struct{}) {
	started := make(chan struct{})

	var once sync.Once

	return http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		once.Do(func() { close(started) })
		<-request.Context().Done()
	}), started
}

// external-dns exits when the connection of a webhook request breaks, so a
// plan in flight at SIGTERM must get its answer for as long as the write
// timeout allows it to run, not for the grace of the other servers.
func TestServe_ShutdownWaitsForWebhookRequest(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})

	var finished atomic.Int64

	server, listening := newServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		close(started)
		time.Sleep(20 * shortGrace)

		_, _ = io.WriteString(writer, "applied")

		finished.Store(time.Now().UnixNano())
	}), time.Minute)
	cancel, returned, addrs := startServe(t, map[string]*http.Server{webhookServer: server}, listening)

	answers := post(t, addrs[0])

	await(t, started, "the request")
	cancel()

	select {
	case got := <-answers:
		assert.Equal(t, answer{http.StatusOK, "applied"}, got)
	case <-time.After(waitLimit):
		require.FailNow(t, "the request got no answer")
	}

	stopped := <-returned
	assert.GreaterOrEqual(t, stopped.UnixNano(), finished.Load(), "serve returned before the request finished")
}

func TestServe_ShutdownIsPromptWhenIdle(t *testing.T) {
	t.Parallel()

	webhook, webhookListening := newServer(http.NotFoundHandler(), time.Hour)
	health, healthListening := newServer(http.NotFoundHandler(), healthWriteTimeout)
	cancel, returned, _ := startServe(t, map[string]*http.Server{webhookServer: webhook, healthServer: health},
		webhookListening, healthListening)

	begin := time.Now()

	cancel()

	assert.Less(t, waitReturn(t, returned, begin), time.Second)
}

// The documentation promises that a stop waits for a webhook request no
// longer than WEBHOOK_SERVER_WRITE_TIMEOUT, so that a pod's
// terminationGracePeriodSeconds can be set above it.
func TestServe_ShutdownWaitsNoLongerThanWebhookWriteTimeout(t *testing.T) {
	t.Parallel()

	const writeTimeout = 300 * time.Millisecond

	handler, started := blocking()
	server, listening := newServer(handler, writeTimeout)
	cancel, returned, addrs := startServe(t, map[string]*http.Server{webhookServer: server}, listening)

	post(t, addrs[0])
	await(t, started, "the request")

	begin := time.Now()

	cancel()

	took := waitReturn(t, returned, begin)
	assert.GreaterOrEqual(t, took, writeTimeout, "serve gave up before the write timeout")
	assert.Less(t, took, writeTimeout+time.Second)
}

func TestServe_ShutdownGivesOtherServersOnlyGrace(t *testing.T) {
	t.Parallel()

	webhook, webhookListening := newServer(http.NotFoundHandler(), time.Hour)
	handler, started := blocking()
	health, healthListening := newServer(handler, time.Minute)
	cancel, returned, addrs := startServe(t, map[string]*http.Server{webhookServer: webhook, healthServer: health},
		webhookListening, healthListening)

	post(t, addrs[1])
	await(t, started, "the request")

	begin := time.Now()

	cancel()

	assert.Less(t, waitReturn(t, returned, begin), time.Second)
}
