package provider_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

const (
	nameA = "a.example.com"
	nameB = "b.example.com"
	nameC = "c.example.com"
	nameX = "x.example.com"
)

// handMade is a cname section without the owner marker, as LuCI writes it.
func handMade(alias, target string) section {
	sec := cname(alias, target, "")
	delete(sec, keyOwner)

	return sec
}

// cnameVector is a CNAME the provider is asked to create next to sections
// already on the router, and whether dnsmasq would refuse the result.
type cnameVector struct {
	name    string
	router  []section
	create  []*endpoint.Endpoint
	refused bool
	// firstWins marks CNAMEs that conflict only with each other: the first
	// in batch order is written.
	firstWins bool
}

// cnameVectors are the combinations checked against dnsmasq on OpenWrt 24.10
// and 25.12: a loop, including a CNAME to itself, and a second cname section
// for an alias stop dnsmasq from starting; the rest are accepted.
func cnameVectors() []cnameVector {
	return []cnameVector{
		{name: "CNAME to itself", create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameA)}, refused: true},
		{name: "CNAME to itself in another case", create: []*endpoint.Endpoint{ep("A.Example.com", endpoint.RecordTypeCNAME, nameA)}, refused: true},
		{
			name:    "loop through a hand-made section",
			router:  []section{handMade(nameB, nameA)},
			create:  []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
			refused: true,
		},
		{
			name:      "loop within the batch",
			create:    []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB), ep(nameB, endpoint.RecordTypeCNAME, nameA)},
			refused:   true,
			firstWins: true,
		},
		{
			name:    "loop of three through two foreign sections",
			router:  []section{handMade(nameB, nameC), cname(nameC, "A.example.com.", otherOwner)},
			create:  []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
			refused: true,
		},
		{
			name:    "alias of a hand-made section",
			router:  []section{handMade(nameA, nameC)},
			create:  []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
			refused: true,
		},
		{
			name:    "alias of another owner's section in another case",
			router:  []section{cname("A.EXAMPLE.COM", nameC, otherOwner)},
			create:  []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
			refused: true,
		},
		{
			name:    "alias listed second in a hand-made section",
			router:  []section{handMade("x.example.com,"+nameB, nameC)},
			create:  []*endpoint.Endpoint{ep(nameB, endpoint.RecordTypeCNAME, nameA)},
			refused: true,
		},
		{
			name:    "loop through a hand-made target with a TTL",
			router:  []section{handMade(nameB, nameA+",300")},
			create:  []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
			refused: true,
		},
		{
			// dnsmasq reads the first name of target as another alias.
			name:    "alias hidden in a hand-made target",
			router:  []section{handMade(nameX, nameA+", "+nameC)},
			create:  []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
			refused: true,
		},
		{
			// The init script joins a list with spaces; every name in it is
			// treated as an alias and a target.
			name:    "alias in a hand-made list",
			router:  []section{{keyType: typeCNAME, typeCNAME: []any{nameX, nameB}, keyTarget: nameC}},
			create:  []*endpoint.Endpoint{ep(nameB, endpoint.RecordTypeCNAME, nameA)},
			refused: true,
		},
		{
			name:   "chain through a hand-made target with a TTL",
			router: []section{handMade(nameB, nameC+",300")},
			create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
		},
		{
			name:      "same alias twice in the batch",
			create:    []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB), ep(nameA, endpoint.RecordTypeCNAME, nameC)},
			refused:   true,
			firstWins: true,
		},
		{
			// dnsmasq reads --cname=b,300 as a CNAME to the name 300.
			name:    "loop through a hand-made two-field section",
			router:  []section{handMade(nameB, "300")},
			create:  []*endpoint.Endpoint{ep("300", endpoint.RecordTypeCNAME, nameB)},
			refused: true,
		},
		{
			// With three fields a numeric last one is a TTL, not a target.
			name:   "numeric TTL after a target",
			router: []section{handMade(nameB, nameC+",300")},
			create: []*endpoint.Endpoint{ep("300", endpoint.RecordTypeCNAME, nameB)},
		},
		{
			// The init script skips a section without a target, so dnsmasq
			// never sees its aliases.
			name:   "hand-made section without a target",
			router: []section{handMade(nameA+",x.example.com", "")},
			create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
		},
		{
			name:   "alias that is also a domain name",
			router: []section{domain(nameA, ipv4One, "")},
			create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
		},
		{name: "target that does not exist", create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, "nowhere.example.com")}},
		{
			name:   "chain without a loop",
			router: []section{handMade(nameB, nameC)},
			create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
		},
		{
			// A loop the provider did not make stops dnsmasq already; it must
			// not block unrelated records.
			name:   "unrelated loop already on the router",
			router: []section{handMade(nameB, nameC), handMade(nameC, nameB)},
			create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, "d.example.com")},
		},
	}
}

func TestApplyChanges_LeavesOutCNAMEsDnsmasqRejects(t *testing.T) {
	t.Parallel()

	for _, vector := range cnameVectors() {
		t.Run(vector.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI(vector.router...)

			err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{Create: vector.create})

			require.NoError(t, err)

			written := len(vector.create)

			switch {
			case vector.firstWins:
				written = 1

				assert.Contains(t, fake.owned(owner), "cname "+vector.create[0].DNSName+" "+vector.create[0].Targets[0])
			case vector.refused:
				written = 0
			}

			assert.Len(t, fake.committed, len(vector.router)+written)
		})
	}
}

// Replacing the target of an owned CNAME deletes its section in the same
// batch, so the alias is not a duplicate.
func TestApplyChanges_UpdatesOwnCNAME(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(cname(nameA, nameB, owner))

	err := newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
		UpdateNew: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameC)},
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"cname " + nameA + " " + nameC}, fake.owned(owner))
}

// An update whose new version is refused keeps its old version: the old
// section is deleted only to make room for the new one. A plain deletion is
// always performed.
func TestApplyChanges_RefusedUpdateKeepsTheOldRecord(t *testing.T) {
	t.Parallel()

	for name, changes := range map[string]*plan.Changes{
		"new CNAME would loop": {
			UpdateOld: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
			UpdateNew: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameA)},
		},
		"new address of the wrong family": {
			UpdateOld: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)},
			UpdateNew: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv6One)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI(cname(nameA, nameB, owner), domain(appName, ipv4One, owner))
			before := fake.owned(owner)

			require.NoError(t, newProvider(fake).ApplyChanges(t.Context(), changes))
			assert.ElementsMatch(t, before, fake.owned(owner))
		})
	}

	fake := newFakeUCI(cname(nameA, nameB, owner))

	require.NoError(t, newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
		Create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameA)},
	}))
	assert.Empty(t, fake.owned(owner), "a plain deletion is performed even when the creation is refused")
}

// Refusing an update keeps its old section, which can in turn conflict with
// another CNAME of the same batch.
func TestApplyChanges_KeptOldSectionIsCheckedAgainstTheRest(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(cname(nameA, nameB, owner))

	require.NoError(t, newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB)},
		UpdateNew: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameA)},
		Create:    []*endpoint.Endpoint{ep(nameB, endpoint.RecordTypeCNAME, nameA)},
	}))
	assert.Equal(t, []string{"cname " + nameA + " " + nameB}, fake.owned(owner))
}
