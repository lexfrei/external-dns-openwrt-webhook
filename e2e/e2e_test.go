//go:build e2e

// Package e2e runs the provider against a real OpenWrt router. Start it with
// hack/e2e.sh, which boots the router in a container and sets the environment.
package e2e_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/provider"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/ubus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

const (
	appName   = "app.e2e.example.com"
	aliasName = "alias.e2e.example.com"
	manual    = "manual.e2e.example.com"
	ipv4One   = "192.0.2.10"
	ipv4Two   = "192.0.2.11"
	ipv4Three = "192.0.2.12"
	ipv6One   = "2001:db8::10"

	argConfig  = "config"
	configDHCP = "dhcp"
	zone       = "e2e.example.com"
)

func router(t *testing.T, script string) string {
	t.Helper()

	// Cleanups restore the router after t.Context is cancelled.
	ctx := context.WithoutCancel(t.Context())

	//nolint:gosec // the container name comes from the test harness
	out, err := exec.CommandContext(ctx, "docker", "exec", os.Getenv("OPENWRT_E2E_CONTAINER"), "sh", "-c", script).CombinedOutput()
	require.NoError(t, err, string(out))

	return string(out)
}

// resolve asks the router's dnsmasq. Errors are ignored: a missing name makes nslookup fail.
func resolve(t *testing.T, name string) string {
	t.Helper()

	//nolint:gosec // the container name comes from the test harness
	out, _ := exec.CommandContext(t.Context(), "docker", "exec", os.Getenv("OPENWRT_E2E_CONTAINER"), "nslookup", name, "127.0.0.1").CombinedOutput()

	return string(out)
}

// eventually waits for dnsmasq to pick up a committed change: the reload is
// triggered by procd after uci apply returns.
func eventually(t *testing.T, name string, check func(answer string) bool) {
	t.Helper()

	var answer string

	require.Eventually(t, func() bool {
		answer = resolve(t, name)

		return check(answer)
	}, 20*time.Second, 500*time.Millisecond, "last answer for %s:\n%s", name, answer)
}

func ep(name, recordType string, targets ...string) *endpoint.Endpoint {
	return &endpoint.Endpoint{DNSName: name, RecordType: recordType, Targets: targets}
}

func connect(t *testing.T) *ubus.Client {
	t.Helper()

	url := os.Getenv("OPENWRT_E2E_URL")
	if url == "" {
		t.Skip("OPENWRT_E2E_URL is not set; run hack/e2e.sh")
	}

	return ubus.New(url, os.Getenv("OPENWRT_E2E_USERNAME"), os.Getenv("OPENWRT_E2E_PASSWORD"), false)
}

func newProvider(router provider.Router) *provider.Provider {
	return provider.New(router, "e2e", endpoint.NewDomainFilter([]string{zone}))
}

// stagedDeltas returns what rpcd holds staged for dhcp in any session. A
// root shell's uci cannot see these: rpcd keeps them per session.
func stagedDeltas(t *testing.T) string {
	t.Helper()

	return router(t, "cat /var/run/rpcd/uci-*/dhcp 2>/dev/null || true")
}

// TestStagedDeltasSeesSessionChanges is the positive control for
// stagedDeltas: an empty result proves nothing unless a staged change shows
// up in it.
//
//nolint:paralleltest // one scenario against one shared router
func TestStagedDeltasSeesSessionChanges(t *testing.T) {
	session, err := connect(t).Session(t.Context())
	require.NoError(t, err)

	values := map[string]string{"name": "staged.e2e.example.com", "ip": ipv4One}
	require.NoError(t, session.Call(t.Context(), "uci", "add", map[string]any{argConfig: configDHCP, "type": "domain", "values": values}, nil))
	assert.Contains(t, stagedDeltas(t), "staged.e2e.example.com")

	require.NoError(t, session.Call(t.Context(), "uci", "revert", map[string]any{argConfig: configDHCP}, nil))
	assert.Empty(t, stagedDeltas(t))
}

//nolint:paralleltest // one scenario against one shared router
func TestProviderAgainstRouter(t *testing.T) {
	client := connect(t)
	prov := newProvider(client)
	ctx := t.Context()

	router(t, "uci add dhcp domain && uci set dhcp.@domain[-1].name="+manual+" && uci set dhcp.@domain[-1].ip="+ipv4Three+" && uci commit dhcp && /etc/init.d/dnsmasq reload")

	records, err := prov.Records(ctx)
	require.NoError(t, err)
	require.Empty(t, records, "sections without the owner marker must be invisible")

	created := []*endpoint.Endpoint{
		ep(aliasName, endpoint.RecordTypeCNAME, appName),
		ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two),
		ep(appName, endpoint.RecordTypeAAAA, ipv6One),
	}
	require.NoError(t, prov.ApplyChanges(ctx, &plan.Changes{Create: created}))

	records, err = prov.Records(ctx)
	require.NoError(t, err)
	assert.Equal(t, created, records)

	eventually(t, appName, func(answer string) bool {
		return strings.Contains(answer, ipv4One) && strings.Contains(answer, ipv4Two) && strings.Contains(answer, ipv6One)
	})
	eventually(t, aliasName, func(answer string) bool { return strings.Contains(answer, ipv4One) })

	// A and AAAA records live in a hosts file, so changing them must not restart dnsmasq.
	pidBefore := router(t, "pidof dnsmasq")

	require.NoError(t, prov.ApplyChanges(ctx, &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two)},
		UpdateNew: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4Three)},
	}))

	eventually(t, appName, func(answer string) bool {
		return strings.Contains(answer, ipv4Three) && !strings.Contains(answer, ipv4One) && strings.Contains(answer, ipv6One)
	})

	assert.Equal(t, pidBefore, router(t, "pidof dnsmasq"))

	records, err = prov.Records(ctx)
	require.NoError(t, err)
	require.NoError(t, prov.ApplyChanges(ctx, &plan.Changes{Delete: records}))

	records, err = prov.Records(ctx)
	require.NoError(t, err)
	assert.Empty(t, records)

	eventually(t, appName, func(answer string) bool { return !strings.Contains(answer, ipv4Three) })

	assert.Contains(t, router(t, "uci show dhcp"), manual, "a section without the marker must survive")
	assert.Contains(t, resolve(t, manual), ipv4Three)
	assert.NotContains(t, router(t, "uci show dhcp"), "external_dns")
	assert.Empty(t, stagedDeltas(t))

	// In a session with nothing staged, apply answers no data, so the
	// provider never calls it there and fails a batch that gets this answer
	// after staging; revert succeeds. Deleting a missing section answers not
	// found, which the provider takes as already gone.
	session, err := client.Session(ctx)
	require.NoError(t, err)

	err = session.Call(ctx, "uci", "apply", map[string]any{"rollback": false}, nil)
	require.ErrorIs(t, err, ubus.ErrNoData)

	require.NoError(t, session.Call(ctx, "uci", "revert", map[string]any{argConfig: configDHCP}, nil))

	err = session.Call(ctx, "uci", "delete", map[string]any{argConfig: configDHCP, "section": "missing"}, nil)
	require.ErrorIs(t, err, ubus.ErrNotFound)

	err = client.Call(ctx, "uci", "get", map[string]any{argConfig: "network"}, nil)
	require.ErrorIs(t, err, ubus.ErrPermissionDenied, "the login must be confined to the dhcp config")
}

var errApply = errors.New("apply refused by the test")

// applyFails is a router whose batches fail at the apply, after everything
// was staged.
type applyFails struct{ *ubus.Client }

func (a applyFails) Session(ctx context.Context) (ubus.Caller, error) {
	session, err := a.Client.Session(ctx)

	return refuseApply{session}, errors.Wrap(err, "login failed")
}

type refuseApply struct{ ubus.Caller }

func (r refuseApply) Call(ctx context.Context, object, method string, args, out any) error {
	if method == "apply" {
		return errApply
	}

	return errors.Wrap(r.Caller.Call(ctx, object, method, args, out), "call failed")
}

//nolint:paralleltest // one scenario against one shared router
func TestFailedBatchLeavesNothingStaged(t *testing.T) {
	prov := newProvider(applyFails{connect(t)})

	err := prov.ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)}})

	require.ErrorIs(t, err, errApply)
	assert.Empty(t, stagedDeltas(t), "the failed batch left changes staged in its session")
	assert.NotContains(t, router(t, "uci show dhcp"), appName)
}

// The dnsmasq init script writes CNAME sections as lines of the dnsmasq
// config file, so a newline in a name or target would add a directive.
//
//nolint:paralleltest // one scenario against one shared router
func TestInjectedNamesNeverReachTheRouter(t *testing.T) {
	prov := newProvider(connect(t))
	injected := []*endpoint.Endpoint{
		ep(aliasName, endpoint.RecordTypeCNAME, "b.e2e.example.com\nserver=203.0.113.1"),
		ep("x.e2e.example.com\nserver=203.0.113.1\nevil.e2e.example.com", endpoint.RecordTypeCNAME, appName),
		ep("x.e2e.example.com\naddress=/#/203.0.113.1\nevil.e2e.example.com", endpoint.RecordTypeA, ipv4One),
	}

	// Each name must pass the domain filter, or the filter would stop it
	// before the name check this test is about.
	filter := endpoint.NewDomainFilter([]string{zone})
	for _, endp := range injected {
		require.True(t, filter.Match(endp.DNSName), "%q", endp.DNSName)
	}

	adjusted, err := prov.AdjustEndpoints(t.Context(), injected)
	require.NoError(t, err)
	assert.Empty(t, adjusted)

	for _, endp := range injected {
		require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{endp}}))
	}

	assert.NotContains(t, router(t, "uci show dhcp"), "203.0.113.1")
	assert.NotContains(t, router(t, "cat /var/etc/dnsmasq.conf.*"), "203.0.113.1")
	assert.Empty(t, stagedDeltas(t))
}

// dnsmasqStarts restarts dnsmasq, as a reboot or the next config change
// would, and reports whether it comes up and answers.
func dnsmasqStarts(t *testing.T) string {
	t.Helper()

	return router(t, `/etc/init.d/dnsmasq restart >/dev/null 2>&1
for _ in $(seq 10); do
	if pidof dnsmasq >/dev/null && nslookup localhost 127.0.0.1 >/dev/null 2>&1; then echo serving; exit 0; fi
	sleep 1
done
echo down; logread | grep dnsmasq | tail -n 3`)
}

// dnsmasq refuses to start with a CNAME loop or a second cname section for
// an alias, and the network loses DNS and DHCP. Each case is a CNAME the
// provider is asked for next to a section made by hand on the router.
//
//nolint:paralleltest // one scenario against one shared router
func TestDnsmasqSurvivesRefusedCNAMEs(t *testing.T) {
	prov := newProvider(connect(t))
	other := "other.e2e.example.com"

	for _, vector := range []struct {
		name     string
		handMade [][2]string
		create   *endpoint.Endpoint
	}{
		{"CNAME to itself", nil, ep(aliasName, endpoint.RecordTypeCNAME, aliasName)},
		{"loop through a hand-made section", [][2]string{{other, aliasName}}, ep(aliasName, endpoint.RecordTypeCNAME, other)},
		{"alias of a hand-made section", [][2]string{{aliasName, appName}}, ep(aliasName, endpoint.RecordTypeCNAME, other)},
		{"alias listed second in a hand-made section", [][2]string{{"x.e2e.example.com," + aliasName, appName}}, ep(aliasName, endpoint.RecordTypeCNAME, other)},
	} {
		t.Run(vector.name, func(t *testing.T) {
			t.Cleanup(func() {
				router(t, "while uci -q delete dhcp.@cname[0]; do :; done; uci commit dhcp")
				assert.Equal(t, "serving\n", dnsmasqStarts(t))
			})

			addCNAME := func(alias, target string) {
				router(t, "uci add dhcp cname >/dev/null && uci set dhcp.@cname[-1].cname="+alias+
					" && uci set dhcp.@cname[-1].target="+target+" && uci commit dhcp")
			}

			for _, section := range vector.handMade {
				addCNAME(section[0], section[1])
			}

			adjusted, err := prov.AdjustEndpoints(t.Context(), []*endpoint.Endpoint{vector.create})
			require.NoError(t, err)
			assert.Len(t, adjusted, 1, "AdjustEndpoints decides from the endpoint alone")

			err = prov.ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{vector.create}})
			require.NoError(t, err)

			assert.Equal(t, "serving\n", dnsmasqStarts(t))

			// The negative control: the same CNAME written by hand stops
			// dnsmasq, so "serving" above was a real observation.
			addCNAME(vector.create.DNSName, vector.create.Targets[0])
			assert.Contains(t, dnsmasqStarts(t), "down")
		})
	}
}

// sessionsWithTimeout counts the rpcd sessions with the given idle timeout.
// BusyBox grep has no long options.
func sessionsWithTimeout(t *testing.T, seconds string) int {
	t.Helper()

	count, err := strconv.Atoi(strings.TrimSpace(router(t, `ubus call session list | grep -c '"timeout": `+seconds+`,' || true`)))
	require.NoError(t, err)

	return count
}

// The ACL does not let the login destroy a session, so every batch session
// stays behind until rpcd's idle timeout. This test checks that a batch
// session asks for a 60-second timeout and the shared session keeps rpcd's
// default of 300; TestRPCDDropsSessionsIdleForTheirTimeout checks that rpcd
// honours such a timeout.
//
//nolint:paralleltest // one scenario against one shared router
func TestBatchSessionsAskForAShortIdleTimeout(t *testing.T) {
	prov := newProvider(connect(t))
	ctx := t.Context()

	_, err := prov.Records(ctx)
	require.NoError(t, err)

	long, short := sessionsWithTimeout(t, "300"), sessionsWithTimeout(t, "60")

	const batches = 5

	for range batches {
		require.NoError(t, prov.ApplyChanges(ctx, &plan.Changes{Create: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)}}))
		require.NoError(t, prov.ApplyChanges(ctx, &plan.Changes{Delete: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)}}))
	}

	assert.Equal(t, long, sessionsWithTimeout(t, "300"), "batches must not open long-lived sessions")
	assert.Equal(t, short+2*batches, sessionsWithTimeout(t, "60"))
}

const (
	foreignSession = "foreign-session.e2e.example.com"
	foreignCLI     = "foreign-cli.e2e.example.com"
)

// stageForeignChanges leaves two changes pending that are not the
// provider's: one staged in another rpcd session, as LuCI holds unsaved
// changes, and one in root's own save directory, as an uncommitted uci set
// in a shell. It returns the other session's ID.
func stageForeignChanges(t *testing.T) string {
	t.Helper()

	sid := strings.TrimSpace(router(t, `sid=$(ubus call session create '{"timeout":600}' | jsonfilter -e '@.ubus_rpc_session')
ubus call session grant "{\"ubus_rpc_session\":\"$sid\",\"scope\":\"uci\",\"objects\":[[\"dhcp\",\"read\"],[\"dhcp\",\"write\"]]}"
ubus call uci add "{\"ubus_rpc_session\":\"$sid\",\"config\":\"dhcp\",\"type\":\"domain\",\"values\":{\"name\":\"`+foreignSession+`\",\"ip\":\"192.0.2.98\"}}" >/dev/null
uci set dhcp.foreigncli=domain
uci set dhcp.foreigncli.name=`+foreignCLI+`
uci set dhcp.foreigncli.ip=192.0.2.99
echo "$sid"`))

	t.Cleanup(func() {
		router(t, `uci revert dhcp; ubus call session destroy '{"ubus_rpc_session":"`+sid+`"}'`)
	})

	return sid
}

// assertForeignChangesPending checks that both foreign changes are still
// pending where they were made and that neither reached the config file.
func assertForeignChangesPending(t *testing.T, sid string) {
	t.Helper()

	// The save directory's name is not the session ID on every release, so
	// ask rpcd for the session's changes.
	pending := router(t, `ubus call uci changes '{"ubus_rpc_session":"`+sid+`","config":"dhcp"}'`)
	assert.Contains(t, pending, foreignSession, "the other session's change")
	assert.Contains(t, router(t, "uci changes dhcp"), foreignCLI, "root's uncommitted change")

	committed := router(t, "cat /etc/config/dhcp")
	assert.NotContains(t, committed, foreignSession)
	assert.NotContains(t, committed, foreignCLI)
}

// A batch applies and reverts its own session's changes only: changes others
// have pending on the same config are neither committed nor dropped.
//
//nolint:paralleltest // one scenario against one shared router
func TestBatchesLeaveForeignPendingChangesAlone(t *testing.T) {
	client := connect(t)
	record := ep(appName, endpoint.RecordTypeA, ipv4One)

	t.Run("committed batch", func(t *testing.T) {
		sid := stageForeignChanges(t)
		prov := newProvider(client)

		require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{record}}))
		t.Cleanup(func() {
			assert.NoError(t, prov.ApplyChanges(context.WithoutCancel(t.Context()), &plan.Changes{Delete: []*endpoint.Endpoint{record}}))
		})

		assert.Contains(t, router(t, "cat /etc/config/dhcp"), appName, "the batch's own section")
		assertForeignChangesPending(t, sid)
	})

	t.Run("reverted batch", func(t *testing.T) {
		sid := stageForeignChanges(t)

		err := newProvider(applyFails{client}).ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{record}})
		require.ErrorIs(t, err, errApply)

		assert.NotContains(t, router(t, "cat /etc/config/dhcp"), appName)
		assertForeignChangesPending(t, sid)
	})
}

// rpcCall posts one ubus call and returns the raw JSON-RPC reply.
func rpcCall(t *testing.T, session, object, method string, args map[string]any) string {
	t.Helper()

	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "call", "params": []any{session, object, method, args}})
	require.NoError(t, err)

	url := os.Getenv("OPENWRT_E2E_URL") + "/ubus"

	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(body)) //nolint:gosec // the router URL comes from the test harness
	require.NoError(t, err)

	response, err := http.DefaultClient.Do(request) //nolint:gosec // the router URL comes from the test harness
	require.NoError(t, err)

	defer func() { _ = response.Body.Close() }()

	reply, err := io.ReadAll(response.Body)
	require.NoError(t, err)

	return string(reply)
}

// A session asks rpcd for an idle timeout at login: rpcd drops it once it has
// been idle that long, and every call restarts the clock. A 3-second session
// stands in for the provider's 60-second batch session.
//
//nolint:paralleltest // one scenario against one shared router
func TestRPCDDropsSessionsIdleForTheirTimeout(t *testing.T) {
	connect(t)

	login := rpcCall(t, "00000000000000000000000000000000", "session", "login", map[string]any{
		"username": os.Getenv("OPENWRT_E2E_USERNAME"), "password": os.Getenv("OPENWRT_E2E_PASSWORD"), "timeout": 3,
	})

	var reply struct {
		Result []jsontext.Value `json:"result"`
	}

	require.NoError(t, json.Unmarshal([]byte(login), &reply), login)
	require.Len(t, reply.Result, 2, login)

	var session struct {
		ID string `json:"ubus_rpc_session"` //nolint:tagliatelle // rpcd wire format
	}

	require.NoError(t, json.Unmarshal(reply.Result[1], &session))

	get := func() string {
		return rpcCall(t, session.ID, "uci", "get", map[string]any{argConfig: configDHCP})
	}

	// Four seconds of use in all, two at a time: alive only if each call
	// restarts the idle clock.
	for range 2 {
		time.Sleep(2 * time.Second)
		require.Contains(t, get(), `"result":[0,`, "the session expired while in use")
	}

	time.Sleep(4 * time.Second)
	assert.Contains(t, get(), "-32002", "the session outlived its idle timeout")
}

// rpcd returns option values byte for byte. A section made by hand with
// bytes that are not UTF-8 must not make reading the records fail.
//
//nolint:paralleltest // one scenario against one shared router
func TestReadsSurviveInvalidUTF8OnTheRouter(t *testing.T) {
	prov := newProvider(connect(t))

	router(t, `uci set dhcp.badbytes=domain; uci set dhcp.badbytes.name="$(printf 'bad\377.e2e.example.com')"; uci set dhcp.badbytes.ip=192.0.2.77; uci commit dhcp`)
	t.Cleanup(func() { router(t, "uci delete dhcp.badbytes; uci commit dhcp") })

	_, err := prov.Records(t.Context())
	require.NoError(t, err)
}
