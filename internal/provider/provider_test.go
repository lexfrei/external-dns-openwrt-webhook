package provider_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"reflect"
	"strconv"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/provider"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/ubus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

const (
	owner      = "external-dns"
	otherOwner = "someone-else"

	typeDomain  = "domain"
	typeCNAME   = "cname"
	typeHost    = "host"
	keyType     = ".type"
	keyIP       = "ip"
	keyName     = "name"
	keyTarget   = "target"
	keyValues   = "values"
	keyOwner    = "external_dns"
	callApply   = "uci.apply"
	configDHCP  = "dhcp"
	firstDelete = "uci.delete#1"
	firstGet    = "uci.get#1"
	secondAdd   = "uci.add#2"

	appName   = "app.example.com"
	aliasName = "alias.example.com"
	ipv4One   = "192.0.2.10"
	ipv4Two   = "192.0.2.11"
	ipv6One   = "2001:db8::10"
)

var errInjected = errors.New("injected failure")

type section map[string]any

// fakeUCI emulates the rpcd uci object: add and delete are staged per
// session and become visible in committed only after apply. Session opens a
// new session with nothing staged; Call stands for the client's own session,
// which it logs in again whenever rpcd drops it.
type fakeUCI struct {
	committed map[string]section
	staged    map[string]section
	nextID    int
	calls     []string
	failOn    string            // secondAdd fails the second uci.add
	before    map[string]func() // runs before the call it is keyed by, as failOn
	seen      map[string]int

	session  int    // the latest session; staged belongs to it
	sessions int    // sessions opened by Session
	expireOn string // drops the latest session at this call, as failOn
	expired  bool
}

type fakeSession struct {
	fake *fakeUCI
	id   int
}

func (s *fakeSession) Call(ctx context.Context, object, method string, args, out any) error {
	fake := s.fake
	key := object + "." + method + "#" + strconv.Itoa(fake.seen[object+"."+method]+1)

	if fake.expireOn == key {
		fake.expired = true
	}

	if s.id != fake.session || fake.expired {
		fake.seen[object+"."+method]++

		return ubus.ErrPermissionDenied
	}

	return fake.call(ctx, object, method, args, out)
}

func (f *fakeUCI) Session(context.Context) (ubus.Caller, error) {
	f.sessions++
	f.session++
	f.expired = false
	f.staged = maps.Clone(f.committed)

	return &fakeSession{fake: f, id: f.session}, nil
}

func newFakeUCI(sections ...section) *fakeUCI {
	fake := &fakeUCI{committed: map[string]section{}, seen: map[string]int{}}

	for _, sec := range sections {
		fake.nextID++
		fake.committed["cfg"+strconv.Itoa(fake.nextID)] = sec
	}

	fake.staged = maps.Clone(fake.committed)

	return fake
}

func domain(name, ip, marker string) section {
	sec := section{keyType: typeDomain, keyName: name, keyIP: ip}
	if marker != "" {
		sec[keyOwner] = marker
	}

	return sec
}

func cname(alias, target, marker string) section {
	return section{keyType: typeCNAME, typeCNAME: alias, keyTarget: target, keyOwner: marker}
}

// Call is the client's own session: a dropped session is replaced by a new
// one with nothing staged.
func (f *fakeUCI) Call(ctx context.Context, object, method string, args, out any) error {
	if f.expired {
		f.session++
		f.expired = false
		f.staged = maps.Clone(f.committed)
	}

	return f.call(ctx, object, method, args, out)
}

func (f *fakeUCI) call(_ context.Context, object, method string, args, out any) error {
	name := object + "." + method
	f.calls = append(f.calls, name)
	f.seen[name]++

	if hook := f.before[name+"#"+strconv.Itoa(f.seen[name])]; hook != nil {
		hook()
	}

	if f.failOn == name+"#"+strconv.Itoa(f.seen[name]) {
		return errInjected
	}

	raw, _ := json.Marshal(args)

	var req struct {
		Config   string  `json:"config"`
		Type     string  `json:"type"`
		Section  string  `json:"section"`
		Values   section `json:"values"`
		Rollback *bool   `json:"rollback"`
	}

	_ = json.Unmarshal(raw, &req)

	var reply any

	switch name {
	case "uci.get":
		reply = map[string]any{keyValues: f.staged}
	case "uci.add":
		f.nextID++
		id := "cfg" + strconv.Itoa(f.nextID)
		req.Values[keyType] = req.Type
		f.staged[id] = req.Values
		reply = map[string]any{"section": id}
	case "uci.delete":
		if _, ok := f.staged[req.Section]; !ok {
			return ubus.ErrNotFound
		}

		delete(f.staged, req.Section)
	case "uci.revert":
		f.staged = maps.Clone(f.committed)
	case callApply:
		if req.Rollback == nil || *req.Rollback {
			return errors.New("apply must be called with rollback=false")
		}

		if reflect.DeepEqual(f.staged, f.committed) {
			return ubus.ErrNoData
		}

		f.committed = maps.Clone(f.staged)
	default:
		return errors.Errorf("unexpected call %s", name)
	}

	if req.Config != configDHCP && name != callApply {
		return errors.Errorf("%s called with config %q", name, req.Config)
	}

	if out != nil && reply != nil {
		raw, _ = json.Marshal(reply)

		return errors.Wrap(json.Unmarshal(raw, out), "failed to decode reply")
	}

	return nil
}

func (f *fakeUCI) count(call string) int { return f.seen[call] }

// owned returns "type name target" for every committed section with the marker.
func (f *fakeUCI) owned(marker any) []string {
	var result []string

	for _, sec := range f.committed {
		if sec[keyOwner] != marker {
			continue
		}

		if sec[keyType] == typeDomain {
			result = append(result, fmt.Sprintf("domain %v %v", sec[keyName], sec[keyIP]))
		} else {
			result = append(result, fmt.Sprintf("cname %v %v", sec[typeCNAME], sec[keyTarget]))
		}
	}

	return result
}

func newProvider(fake *fakeUCI, filters ...string) *provider.Provider {
	return provider.New(fake, owner, endpoint.NewDomainFilter(filters))
}

func ep(name, recordType string, targets ...string) *endpoint.Endpoint {
	return &endpoint.Endpoint{DNSName: name, RecordType: recordType, Targets: targets}
}

func TestRecords_ReturnsOnlyOwnedRecordsGroupedByNameAndType(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(
		domain(appName, ipv4Two, owner),
		domain(appName, ipv4One, owner),
		domain(appName, ipv6One, owner),
		cname(aliasName, appName, owner),
		domain("manual.example.com", ipv4One, ""),
		domain("foreign.example.com", ipv4One, otherOwner),
		section{keyType: typeHost, keyName: "printer", keyIP: ipv4One, keyOwner: owner},
		section{keyType: "dnsmasq", "domain": "lan"},
	)

	records, err := newProvider(fake).Records(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []*endpoint.Endpoint{
		ep(aliasName, endpoint.RecordTypeCNAME, appName),
		ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two),
		ep(appName, endpoint.RecordTypeAAAA, ipv6One),
	}, records)
}

func TestRecords_AppliesDomainFilter(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(
		domain(appName, ipv4One, owner),
		domain("app.example.org", ipv4One, owner),
	)

	records, err := newProvider(fake, "example.org").Records(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []*endpoint.Endpoint{ep("app.example.org", endpoint.RecordTypeA, ipv4One)}, records)
}

func TestRecords_PropagatesRouterError(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI()
	fake.failOn = firstGet

	_, err := newProvider(fake).Records(t.Context())

	require.ErrorIs(t, err, errInjected)
}

func TestApplyChanges_CreateMarksSectionsAndAppliesOnce(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI()

	err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{
		ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two),
		ep(appName, endpoint.RecordTypeAAAA, ipv6One),
		ep(aliasName, endpoint.RecordTypeCNAME, appName+"."),
	}})

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"domain " + appName + " " + ipv4One,
		"domain " + appName + " " + ipv4Two,
		"domain " + appName + " " + ipv6One,
		"cname alias.example.com " + appName,
	}, fake.owned(owner))
	assert.Equal(t, 1, fake.count(callApply))
}

func TestApplyChanges_DeleteMatchesNameAndTypeAndLeavesForeignSections(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(
		domain(appName, ipv4One, owner),
		domain(appName, ipv4Two, owner),
		domain(appName, ipv6One, owner),
		domain(appName, ipv4One, ""),
		domain(appName, ipv4One, otherOwner),
	)

	err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{Delete: []*endpoint.Endpoint{
		ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two),
	}})

	require.NoError(t, err)
	assert.Equal(t, []string{"domain " + appName + " " + ipv6One}, fake.owned(owner))
	assert.Len(t, fake.owned(otherOwner), 1)
	assert.Len(t, fake.owned(nil), 1)
}

func TestApplyChanges_UpdateReplacesTargets(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(domain(appName, ipv4One, owner))

	err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)},
		UpdateNew: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4Two)},
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"domain " + appName + " " + ipv4Two}, fake.owned(owner))
	assert.Equal(t, 1, fake.count(callApply))
}

func TestApplyChanges_FailureRevertsStagedChanges(t *testing.T) {
	t.Parallel()

	for _, failOn := range []string{secondAdd, firstDelete, callApply + "#1"} {
		t.Run(failOn, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI(domain("old.example.com", ipv4One, owner))
			fake.failOn = failOn

			err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
				Delete: []*endpoint.Endpoint{ep("old.example.com", endpoint.RecordTypeA, ipv4One)},
				Create: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two)},
			})

			require.ErrorIs(t, err, errInjected)
			assert.Equal(t, []string{"domain old.example.com " + ipv4One}, fake.owned(owner))
			assert.Equal(t, fake.committed, fake.staged)
			assert.Equal(t, 1, fake.count("uci.revert"))
		})
	}
}

func TestApplyChanges_NothingToDo(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI()
	prov := newProvider(fake)

	require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{}))
	assert.Empty(t, fake.calls)

	// Deleting a record that is already gone stages nothing, so the batch
	// opens no session and never calls apply.
	require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)},
	}))
	assert.Zero(t, fake.sessions)
	assert.Zero(t, fake.count(callApply))
}

func TestRecords_RoundTripAfterApply(t *testing.T) {
	t.Parallel()

	prov := newProvider(newFakeUCI())
	created := []*endpoint.Endpoint{
		ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two),
		ep(appName, endpoint.RecordTypeAAAA, ipv6One),
	}

	require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{Create: created}))

	records, err := prov.Records(t.Context())

	require.NoError(t, err)
	assert.Equal(t, created, records)
}

func TestAdjustEndpoints_KeepsOnlyWhatDnsmasqCanServe(t *testing.T) {
	t.Parallel()

	withTTL := ep(appName, endpoint.RecordTypeA, ipv4One)
	withTTL.RecordTTL = 300

	adjusted, err := newProvider(newFakeUCI()).AdjustEndpoints(t.Context(), []*endpoint.Endpoint{
		withTTL,
		ep(appName, endpoint.RecordTypeAAAA, ipv6One),
		ep(aliasName, endpoint.RecordTypeCNAME, appName),
		ep("two.example.com", endpoint.RecordTypeCNAME, appName, "other.example.com"),
		ep("*.wild.example.com", endpoint.RecordTypeA, ipv4One),
		ep(appName, endpoint.RecordTypeTXT, "text"),
		ep("_sip._tcp.example.com", endpoint.RecordTypeSRV, "0 5 5060 sip.example.com"),
	})

	require.NoError(t, err)
	assert.Equal(t, []*endpoint.Endpoint{
		ep(appName, endpoint.RecordTypeA, ipv4One),
		ep(appName, endpoint.RecordTypeAAAA, ipv6One),
		ep(aliasName, endpoint.RecordTypeCNAME, appName),
	}, adjusted)
}

// A target that does not fit the record type would be written to the router
// but read back as another record or not at all, so external-dns would create
// it again on every sync.
func TestAdjustEndpoints_DropsTargetsOfTheWrongFamily(t *testing.T) {
	t.Parallel()

	adjusted, err := newProvider(newFakeUCI()).AdjustEndpoints(t.Context(), []*endpoint.Endpoint{
		ep(appName, endpoint.RecordTypeA, ipv6One),
		ep(appName, endpoint.RecordTypeAAAA, ipv4One),
		ep(appName, endpoint.RecordTypeA, "::ffff:"+ipv4One),
		ep(appName, endpoint.RecordTypeA, "router"),
		ep(appName, endpoint.RecordTypeA, ipv4One, "router"),
	})

	require.NoError(t, err)
	assert.Empty(t, adjusted)
}

func TestApplyChanges_LeavesOutTargetsOfTheWrongFamily(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI()

	err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{
		ep(appName, endpoint.RecordTypeA, ipv6One),
	}})

	require.NoError(t, err)
	assert.Empty(t, fake.committed)
}

// Someone else can remove an owned section, through LuCI for example, between
// the provider reading the config and deleting it.
func TestApplyChanges_SectionAlreadyGoneIsDeleted(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(domain(appName, ipv4One, owner), domain(appName, ipv4Two, owner))
	fake.before = map[string]func(){firstDelete: func() {
		for id, sec := range fake.staged {
			if sec[keyIP] == ipv4One {
				delete(fake.staged, id)
				delete(fake.committed, id)
			}
		}
	}}

	err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two)},
	})

	require.NoError(t, err)
	assert.Empty(t, fake.owned(owner))
}

// When every section the batch would delete is gone by the time it is
// deleted, nothing is staged and apply is not called.
func TestApplyChanges_NothingLeftToStageSkipsApply(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(domain(appName, ipv4One, owner))
	fake.before = map[string]func(){firstDelete: func() {
		fake.staged = map[string]section{}
		fake.committed = map[string]section{}
	}}

	require.NoError(t, newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)},
	}))
	assert.Equal(t, 1, fake.sessions)
	assert.Zero(t, fake.count(callApply))
}

// A batch lives in one rpcd session. Losing it at any step must fail the
// batch with nothing committed, never finish it in another session.
func TestApplyChanges_SessionLostMidBatchFailsWithNothingCommitted(t *testing.T) {
	t.Parallel()

	// The first get reads the committed config on the shared session to
	// decide whether a batch is needed at all; the second is the batch's.
	for _, step := range []string{"uci.get#2", firstDelete, firstAdd, secondAdd, callApply + "#1"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI(domain("old.example.com", ipv4One, owner))
			fake.expireOn = step

			err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
				Delete: []*endpoint.Endpoint{ep("old.example.com", endpoint.RecordTypeA, ipv4One)},
				Create: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two)},
			})

			require.ErrorIs(t, err, ubus.ErrPermissionDenied)
			assert.Equal(t, []string{"domain old.example.com " + ipv4One}, fake.owned(owner))
			assert.Equal(t, 1, fake.sessions)
		})
	}
}

// rpcd answers apply with "no data" when the session has nothing staged. After
// changes were staged, that answer means they were lost.
func TestApplyChanges_NoDataAfterStagingIsAnError(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI()
	fake.before = map[string]func(){callApply + "#1": func() { fake.staged = maps.Clone(fake.committed) }}

	err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)},
	})

	require.ErrorIs(t, err, ubus.ErrNoData)
	assert.Empty(t, fake.committed)
}

func TestRecords_LogsInAgainAfterTheSessionExpired(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(domain(appName, ipv4One, owner))
	fake.expired = true

	records, err := newProvider(fake).Records(t.Context())

	require.NoError(t, err)
	assert.Len(t, records, 1)
}

// The domain filter limits what the webhook writes even when the caller is
// not the external-dns that negotiated it, since the API has no
// authentication.
func TestApplyChanges_LeavesOutNamesOutsideTheDomainFilter(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI()
	prov := newProvider(fake, "example.org")
	outside := ep(appName, endpoint.RecordTypeA, ipv4One)

	adjusted, err := prov.AdjustEndpoints(t.Context(), []*endpoint.Endpoint{outside, ep("app.example.org", endpoint.RecordTypeA, ipv4One)})
	require.NoError(t, err)
	assert.Equal(t, []*endpoint.Endpoint{ep("app.example.org", endpoint.RecordTypeA, ipv4One)}, adjusted)

	err = prov.ApplyChanges(t.Context(), &plan.Changes{Create: []*endpoint.Endpoint{outside}})
	require.NoError(t, err)
	assert.Empty(t, fake.committed)
}
