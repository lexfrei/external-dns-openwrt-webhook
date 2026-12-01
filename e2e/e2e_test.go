//go:build e2e

// Package e2e runs the provider against a real OpenWrt router. Start it with
// hack/e2e.sh, which boots the router in a container and sets the environment.
package e2e_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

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

	argConfig = "config"
)

func router(t *testing.T, script string) string {
	t.Helper()

	//nolint:gosec // the container name comes from the test harness
	out, err := exec.CommandContext(t.Context(), "docker", "exec", os.Getenv("OPENWRT_E2E_CONTAINER"), "sh", "-c", script).CombinedOutput()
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

//nolint:paralleltest // one scenario against one shared router
func TestProviderAgainstRouter(t *testing.T) {
	url := os.Getenv("OPENWRT_E2E_URL")
	if url == "" {
		t.Skip("OPENWRT_E2E_URL is not set; run hack/e2e.sh")
	}

	client := ubus.New(url, os.Getenv("OPENWRT_E2E_USERNAME"), os.Getenv("OPENWRT_E2E_PASSWORD"), false)
	prov := provider.New(client, "e2e", endpoint.NewDomainFilter([]string{"e2e.example.com"}))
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
	assert.Empty(t, router(t, "uci changes"))

	// With nothing staged, rpcd answers apply with "no data"; the provider
	// relies on that to tell an empty batch from a failed one.
	err = client.Call(ctx, "uci", "apply", map[string]any{"rollback": false}, nil)
	require.ErrorIs(t, err, ubus.ErrNoData)

	// The ACL must allow dropping a staged batch, or a failed apply would leak it into the next one.
	err = client.Call(ctx, "uci", "revert", map[string]any{argConfig: "dhcp"}, nil)
	if err != nil {
		require.ErrorIs(t, err, ubus.ErrNoData)
	}

	err = client.Call(ctx, "uci", "get", map[string]any{argConfig: "network"}, nil)
	require.ErrorIs(t, err, ubus.ErrPermissionDenied, "the login must be confined to the dhcp config")
}
