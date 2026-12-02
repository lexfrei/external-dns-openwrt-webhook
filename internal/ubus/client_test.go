package ubus_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/ubus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testUser     = "external-dns"
	testPassword = "secret"
	nullSession  = "00000000000000000000000000000000"
)

// fakeRouter emulates the uhttpd-mod-ubus endpoint: session login plus one
// scripted reply per non-login call.
type fakeRouter struct {
	mu       sync.Mutex
	sessions []string // sessions handed out, last one is the only valid one
	logins   int
	timeouts []any // the timeout argument of each login, nil when absent
	calls    []rpcCall
	replies  []string // raw JSON for "result" or a full "error" object, consumed in order
}

type rpcCall struct {
	Session string
	Object  string
	Method  string
	Args    map[string]any
}

//nolint:gochecknoglobals // shared read-only fixture
var dhcpConfig = map[string]any{"config": "dhcp"}

func (f *fakeRouter) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var req struct {
		ID     int              `json:"id"`
		Method string           `json:"method"`
		Params []jsontext.Value `json:"params"`
	}

	if request.URL.Path != "/ubus" || json.UnmarshalRead(request.Body, &req) != nil || len(req.Params) != 4 {
		http.Error(writer, "bad request", http.StatusBadRequest)

		return
	}

	var call rpcCall

	_ = json.Unmarshal(req.Params[0], &call.Session)
	_ = json.Unmarshal(req.Params[1], &call.Object)
	_ = json.Unmarshal(req.Params[2], &call.Method)
	_ = json.Unmarshal(req.Params[3], &call.Args)

	reply := func(body string) {
		_, _ = writer.Write([]byte(`{"jsonrpc":"2.0","id":1,` + body + `}`))
	}

	if call.Object == "session" && call.Method == "login" {
		f.logins++
		f.timeouts = append(f.timeouts, call.Args["timeout"])

		if call.Session != nullSession || call.Args["username"] != testUser || call.Args["password"] != testPassword {
			reply(`"result":[6]`)

			return
		}

		sid := "sid-" + strconv.Itoa(f.logins)
		f.sessions = append(f.sessions, sid)
		reply(`"result":[0,{"ubus_rpc_session":"` + sid + `"}]`)

		return
	}

	if len(f.sessions) == 0 || call.Session != f.sessions[len(f.sessions)-1] {
		reply(`"error":{"code":-32002,"message":"Access denied"}`)

		return
	}

	f.calls = append(f.calls, call)

	if len(f.replies) == 0 {
		reply(`"result":[0,{}]`)

		return
	}

	next := f.replies[0]
	f.replies = f.replies[1:]

	reply(next)
}

func (f *fakeRouter) expireSession() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sessions = append(f.sessions, "expired")
}

func (f *fakeRouter) reply(raw string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.replies = append(f.replies, raw)
}

func newFake(t *testing.T, replies ...string) (*fakeRouter, *ubus.Client) {
	t.Helper()

	router := &fakeRouter{replies: replies}
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	return router, ubus.New(server.URL, testUser, testPassword, false)
}

func TestCall_LogsInOnceAndDecodesResult(t *testing.T) {
	t.Parallel()

	router, client := newFake(t,
		`"result":[0,{"values":{"cfg01":{".type":"domain"}}}]`,
		`"result":[0,{}]`,
	)

	var out struct {
		Values map[string]map[string]any `json:"values"`
	}

	require.NoError(t, client.Call(t.Context(), "uci", "get", dhcpConfig, &out))
	require.NoError(t, client.Call(t.Context(), "uci", "apply", nil, nil))

	assert.Equal(t, "domain", out.Values["cfg01"][".type"])
	assert.Equal(t, 1, router.logins)
	require.Len(t, router.calls, 2)
	assert.Equal(t, rpcCall{Session: "sid-1", Object: "uci", Method: "get", Args: dhcpConfig}, router.calls[0])
	assert.Empty(t, router.calls[1].Args)
}

func TestCall_MapsUbusStatusToError(t *testing.T) {
	t.Parallel()

	_, client := newFake(t, `"result":[5]`, `"result":[4]`)

	err := client.Call(t.Context(), "uci", "apply", nil, nil)
	require.ErrorIs(t, err, ubus.ErrNoData)

	err = client.Call(t.Context(), "uci", "get", nil, nil)
	require.ErrorIs(t, err, ubus.ErrNotFound)
	assert.NotErrorIs(t, err, ubus.ErrNoData)
}

func TestCall_ReloginsWhenSessionExpired(t *testing.T) {
	t.Parallel()

	router, client := newFake(t)

	require.NoError(t, client.Call(t.Context(), "uci", "get", nil, nil))
	router.expireSession()
	require.NoError(t, client.Call(t.Context(), "uci", "get", nil, nil))

	assert.Equal(t, 2, router.logins)
	assert.Len(t, router.calls, 2)
}

func TestCall_PermissionDeniedIsReturnedAfterOneRelogin(t *testing.T) {
	t.Parallel()

	router, client := newFake(t, `"result":[6]`, `"result":[6]`)

	err := client.Call(t.Context(), "uci", "set", nil, nil)

	require.ErrorIs(t, err, ubus.ErrPermissionDenied)
	assert.Equal(t, 2, router.logins)
	assert.Len(t, router.calls, 2)
}

func TestCall_WrongPassword(t *testing.T) {
	t.Parallel()

	router := &fakeRouter{}
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	client := ubus.New(server.URL, testUser, "wrong", false)

	err := client.Call(t.Context(), "uci", "get", nil, nil)

	require.ErrorIs(t, err, ubus.ErrPermissionDenied)
	assert.Empty(t, router.calls)
}

func TestCall_HTTPErrorStatus(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)

	client := ubus.New(server.URL, testUser, testPassword, false)

	require.Error(t, client.Call(t.Context(), "uci", "get", nil, nil))
}

func TestNew_AcceptsSelfSignedCertificateOnlyWhenAsked(t *testing.T) {
	t.Parallel()

	server := httptest.NewTLSServer(&fakeRouter{})
	t.Cleanup(server.Close)

	strict := ubus.New(server.URL, testUser, testPassword, false)
	require.Error(t, strict.Call(t.Context(), "uci", "get", nil, nil))

	lenient := ubus.New(server.URL, testUser, testPassword, true)
	require.NoError(t, lenient.Call(t.Context(), "uci", "get", nil, nil))
}

// rpcd stages uci changes per session. A batch must not continue in a new
// session after its own is gone, or part of it is committed without the rest.
func TestSession_IsFreshAndNeverLogsInAgain(t *testing.T) {
	t.Parallel()

	for name, lose := range map[string]func(router *fakeRouter){
		"session expired": func(router *fakeRouter) { router.expireSession() },
		"uci status 6":    func(router *fakeRouter) { router.reply(`"result":[6]`) },
		"JSON-RPC -32002": func(router *fakeRouter) { router.reply(`"error":{"code":-32002,"message":"Access denied"}`) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			router, client := newFake(t)

			require.NoError(t, client.Call(t.Context(), "uci", "get", dhcpConfig, nil))

			session, err := client.Session(t.Context())
			require.NoError(t, err)
			require.NoError(t, session.Call(t.Context(), "uci", "add", dhcpConfig, nil))
			assert.Equal(t, 2, router.logins, "a batch starts in a session of its own")

			lose(router)

			err = session.Call(t.Context(), "uci", "apply", nil, nil)
			require.ErrorIs(t, err, ubus.ErrPermissionDenied)
			assert.Equal(t, 2, router.logins, "no login after the session was lost")

			require.NoError(t, client.Call(t.Context(), "uci", "get", dhcpConfig, nil), "outside a batch the client logs in again")
		})
	}
}

// rpcd keeps a session until it has been idle for its timeout, 300 seconds
// unless the login asks for less, and the ACL does not let a login destroy its
// own session. A batch session is used once, so it asks for a short timeout;
// the shared session keeps the default.
func TestSession_AsksForAShortIdleTimeout(t *testing.T) {
	t.Parallel()

	router, client := newFake(t)

	require.NoError(t, client.Call(t.Context(), "uci", "get", dhcpConfig, nil))

	_, err := client.Session(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []any{nil, float64(60)}, router.timeouts)
}

// Invalid UTF-8 cannot be sent unchanged, and replacing it with U+FFFD would
// write a value other than the one asked for; the call fails before it is
// made.
func TestCall_RefusesToSendInvalidUTF8(t *testing.T) {
	t.Parallel()

	router, client := newFake(t)

	err := client.Call(t.Context(), "uci", "add", map[string]any{"values": map[string]string{"name": "bad\xffname"}}, nil)

	require.Error(t, err)
	assert.Empty(t, router.calls)
}

// rpcd returns option values byte for byte, and a section made by hand can
// hold bytes that are not UTF-8. One such section must not make every read
// of the config fail.
func TestCall_ReadsRepliesWithInvalidUTF8(t *testing.T) {
	t.Parallel()

	_, client := newFake(t, "\"result\":[0,{\"values\":{\"cfg01\":{\"name\":\"bad\xffname\"}}}]")

	var out struct {
		Values map[string]map[string]any `json:"values"`
	}

	require.NoError(t, client.Call(t.Context(), "uci", "get", dhcpConfig, &out))
	assert.Equal(t, "bad�name", out.Values["cfg01"]["name"])
}

func TestCall_RejectsMalformedReplies(t *testing.T) {
	t.Parallel()

	for name, reply := range map[string]string{
		// A second JSON value after the reply means the stream is not what
		// rpcd sent.
		"trailing value": `"result":[0,{}]}{"x":1`,
		// rpcd's keys match the struct tags exactly; a reply that differs
		// only in case is not rpcd's.
		"key in another case": `"RESULT":[0,{}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, client := newFake(t, reply)

			require.Error(t, client.Call(t.Context(), "uci", "get", dhcpConfig, nil))
		})
	}
}

// A caller waiting for the client gives up when its own context does, not
// when the call ahead of it finishes; the readiness check depends on this.
func TestCall_WaitingForTheClientHonoursTheContext(t *testing.T) {
	t.Parallel()

	var requests atomic.Int32

	arrived := make(chan struct{})
	release := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if requests.Add(1) == 1 {
			close(arrived)
		}

		<-release
	}))
	t.Cleanup(server.Close)

	client := ubus.New(server.URL, testUser, testPassword, false)

	go func() {
		_ = client.Call(t.Context(), "uci", "get", dhcpConfig, nil)
	}()

	<-arrived

	timer := time.AfterFunc(3*time.Second, func() { close(release) })

	t.Cleanup(func() {
		if timer.Stop() {
			close(release)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := client.Call(ctx, "uci", "get", dhcpConfig, nil)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, int32(1), requests.Load(), "the second call reached the router while the first held the client")
}
