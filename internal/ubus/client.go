// Package ubus is a minimal client for the OpenWrt ubus JSON-RPC endpoint
// served by uhttpd-mod-ubus and authorised by rpcd.
package ubus

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
)

// StatusError is a ubus call status as defined in libubus (enum ubus_msg_status).
type StatusError int

// Statuses the callers of this package distinguish.
const (
	ErrNotFound         StatusError = 4
	ErrNoData           StatusError = 5
	ErrPermissionDenied StatusError = 6
)

func (s StatusError) Error() string {
	return "ubus status " + strconv.Itoa(int(s))
}

const (
	// rpcd treats this session ID as "not logged in"; only session.login accepts it.
	nullSession = "00000000000000000000000000000000"

	// JSON-RPC error uhttpd returns when the session is unknown or lacks the ACL.
	rpcAccessDenied = -32002

	// rpcd drops a session after this many idle seconds when the login asks
	// for it, instead of its default of 300. The ACL does not let a login
	// destroy its own session, so a batch session would otherwise outlive
	// the batch by minutes.
	batchSessionTimeout = 60

	requestTimeout  = 30 * time.Second
	maxResponseSize = 16 << 20
)

// Client calls ubus objects over HTTP, logging in on demand.
type Client struct {
	endpoint string
	username string
	password string
	http     *http.Client

	// lock is a mutex that a waiter can give up on: it holds one token while
	// a call owns session.
	lock    chan struct{}
	session string
}

// New returns a client for the router at baseURL, for example "https://192.0.2.1".
func New(baseURL, username, password string, skipTLSVerify bool) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // DefaultTransport is always *http.Transport
	if skipTLSVerify {
		//nolint:gosec // opt-in for routers with a self-signed certificate
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}

	return &Client{
		endpoint: strings.TrimRight(baseURL, "/") + "/ubus",
		username: username,
		password: password,
		http:     &http.Client{Transport: transport, Timeout: requestTimeout},
		lock:     make(chan struct{}, 1),
	}
}

// Caller invokes a method on a ubus object.
type Caller interface {
	Call(ctx context.Context, object, method string, args, out any) error
}

// Call invokes method on a ubus object and decodes the reply into out, which
// may be nil. A non-zero ubus status is returned as a StatusError. When rpcd
// denies the call, Call logs in again once and repeats it, because an expired
// session and a missing ACL look the same.
func (c *Client) Call(ctx context.Context, object, method string, args, out any) error {
	select {
	case c.lock <- struct{}{}:
	case <-ctx.Done():
		return errors.Wrap(ctx.Err(), "waiting for the ubus client")
	}

	defer func() { <-c.lock }()

	if c.session == "" {
		session, err := c.login(ctx, 0)
		if err != nil {
			return err
		}

		c.session = session
	}

	err := c.call(ctx, c.session, object, method, args, out)
	if !errors.Is(err, ErrPermissionDenied) {
		return err
	}

	c.session = ""

	session, err := c.login(ctx, 0)
	if err != nil {
		return err
	}

	c.session = session

	return c.call(ctx, c.session, object, method, args, out)
}

// Session logs in and returns a Caller bound to that new session alone. It
// never logs in again: rpcd stages uci changes per session, and a batch that
// continued in another session would commit only part of itself. Once rpcd
// drops the session, every call fails with ErrPermissionDenied.
func (c *Client) Session(ctx context.Context) (Caller, error) {
	session, err := c.login(ctx, batchSessionTimeout)
	if err != nil {
		return nil, err
	}

	return &pinned{client: c, session: session}, nil
}

type pinned struct {
	client  *Client
	session string
}

func (p *pinned) Call(ctx context.Context, object, method string, args, out any) error {
	return p.client.call(ctx, p.session, object, method, args, out)
}

// login opens a session; idleTimeout is in seconds, 0 for rpcd's default.
func (c *Client) login(ctx context.Context, idleTimeout int) (string, error) {
	var reply struct {
		Session string `json:"ubus_rpc_session"` //nolint:tagliatelle // rpcd wire format
	}

	credentials := map[string]any{"username": c.username, "password": c.password}
	if idleTimeout > 0 {
		credentials["timeout"] = idleTimeout
	}

	err := c.call(ctx, nullSession, "session", "login", credentials, &reply)
	if err != nil {
		return "", errors.Wrap(err, "ubus login failed")
	}

	if reply.Session == "" {
		return "", errors.New("ubus login returned no session")
	}

	return reply.Session, nil
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type rpcResponse struct {
	Result []jsontext.Value `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) call(ctx context.Context, session, object, method string, args, out any) error {
	if args == nil {
		args = struct{}{}
	}

	body, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 1, Method: "call", Params: []any{session, object, method, args}})
	if err != nil {
		return errors.Wrap(err, "failed to encode ubus request")
	}

	response, err := c.post(ctx, body)
	if err != nil {
		return errors.Wrapf(err, "ubus call %s.%s", object, method)
	}

	err = decode(response, out)

	return errors.Wrapf(err, "ubus call %s.%s", object, method)
}

// lenientUTF8 lets replies carry invalid UTF-8: rpcd returns option values
// byte for byte, and one hand-made section with such bytes must not make
// every read of the config fail. Requests stay strict, so a value that cannot
// be sent unchanged is an error instead of a silent U+FFFD.
//
//nolint:gochecknoglobals // a constant option value
var lenientUTF8 = jsontext.AllowInvalidUTF8(true)

func (c *Client) post(ctx context.Context, body []byte) (*rpcResponse, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.Wrap(err, "failed to build request")
	}

	request.Header.Set("Content-Type", "application/json")

	httpResponse, err := c.http.Do(request)
	if err != nil {
		return nil, errors.Wrap(err, "request failed")
	}

	defer func() { _ = httpResponse.Body.Close() }()

	if httpResponse.StatusCode != http.StatusOK {
		return nil, errors.Errorf("unexpected HTTP status %s", httpResponse.Status)
	}

	var response rpcResponse

	err = json.UnmarshalRead(io.LimitReader(httpResponse.Body, maxResponseSize), &response, lenientUTF8)
	if err != nil {
		return nil, errors.Wrap(err, "failed to decode response")
	}

	return &response, nil
}

func decode(response *rpcResponse, out any) error {
	if response.Error != nil {
		if response.Error.Code == rpcAccessDenied {
			return errors.WithStack(ErrPermissionDenied)
		}

		return errors.Errorf("JSON-RPC error %d: %s", response.Error.Code, response.Error.Message)
	}

	if len(response.Result) == 0 {
		return errors.New("empty result")
	}

	var status StatusError

	err := json.Unmarshal(response.Result[0], &status, lenientUTF8)
	if err != nil {
		return errors.Wrap(err, "failed to decode status")
	}

	if status != 0 {
		return errors.WithStack(status)
	}

	if out == nil || len(response.Result) < 2 {
		return nil
	}

	return errors.Wrap(json.Unmarshal(response.Result[1], out, lenientUTF8), "failed to decode data")
}
