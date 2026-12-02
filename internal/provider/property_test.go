package provider_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
)

// cnameNamePool is small so that generated sections collide often. "300" is
// a valid name that dnsmasq could mistake for a TTL.
func cnameNamePool() []string {
	return []string{nameA, nameB, nameC, "d.example.com", "300"}
}

func pick(rnd *rand.Rand, values []string) string { return values[rnd.IntN(len(values))] }

// variant writes a name the way another source might: in upper case or with
// the trailing dot.
func variant(rnd *rand.Rand, name string) string {
	switch rnd.IntN(3) {
	case 0:
		return strings.ToUpper(name)
	case 1:
		return name + "."
	default:
		return name
	}
}

// randomForeign draws hand-made or other owners' cname sections, comma forms
// included. They may already conflict with each other.
func randomForeign(rnd *rand.Rand) []section {
	names := cnameNamePool()

	var sections []section

	for range rnd.IntN(3) {
		alias, target := pick(rnd, names), pick(rnd, names)

		switch rnd.IntN(4) {
		case 0:
			alias = "x.example.com," + alias
		case 1:
			target += ",300"
		}

		if rnd.IntN(2) == 0 {
			sections = append(sections, handMade(alias, target))
		} else {
			sections = append(sections, cname(alias, target, otherOwner))
		}
	}

	return sections
}

func randomDesired(rnd *rand.Rand) []*endpoint.Endpoint {
	names := cnameNamePool()
	count := rnd.IntN(5)
	desired := make([]*endpoint.Endpoint, 0, count+1)
	desired = append(desired, ep(unrelatedName, endpoint.RecordTypeA, ipv4One))

	for range count {
		desired = append(desired, ep(variant(rnd, pick(rnd, names)), endpoint.RecordTypeCNAME, variant(rnd, pick(rnd, names))))
	}

	rnd.Shuffle(len(desired), func(i, j int) { desired[i], desired[j] = desired[j], desired[i] })

	return desired
}

// dnsmasqProblems models how dnsmasq reads the cname sections, written
// independently of the provider's parser: <alias>[,<alias>...],<target>[,<ttl>],
// with a numeric last field a TTL only after an alias and a target. It returns
// every alias that is defined twice or lies on a loop.
func dnsmasqProblems(sections []section) map[string]bool {
	count := map[string]int{}
	next := map[string][]string{}

	for _, sec := range sections {
		if sec[keyType] != typeCNAME {
			continue
		}

		fields := strings.Split(fmt.Sprint(sec[typeCNAME])+","+fmt.Sprint(sec[keyTarget]), ",")

		_, err := strconv.Atoi(fields[len(fields)-1])
		if err == nil && len(fields) > 2 {
			fields = fields[:len(fields)-1]
		}

		for _, alias := range fields[:len(fields)-1] {
			key := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(alias), "."))
			count[key]++
			next[key] = append(next[key], strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fields[len(fields)-1]), ".")))
		}
	}

	problems := map[string]bool{}

	for alias, seen := range count {
		if seen > 1 {
			problems[alias] = true
		}

		visited := map[string]bool{}
		queue := slices.Clone(next[alias])

		for len(queue) > 0 {
			name := queue[0]
			queue = queue[1:]

			if name == alias {
				problems[alias] = true

				break
			}

			if !visited[name] {
				visited[name] = true
				queue = append(queue, next[name]...)
			}
		}
	}

	return problems
}

// newProblems returns the aliases dnsmasq would refuse on the router that it
// would not already refuse with the foreign sections alone.
func newProblems(fake *fakeUCI, foreign []section) []string {
	before := dnsmasqProblems(foreign)

	var found []string

	for alias := range dnsmasqProblems(slices.Collect(maps.Values(fake.committed))) {
		if !before[alias] {
			found = append(found, alias)
		}
	}

	return found
}

// randomOwned draws CNAMEs the provider wrote in an earlier sync: never
// ones dnsmasq would refuse next to the foreign sections.
func randomOwned(rnd *rand.Rand, foreign []section) []section {
	names := cnameNamePool()
	sections := slices.Clone(foreign)

	for range rnd.IntN(3) {
		candidate := cname(pick(rnd, names), pick(rnd, names), owner)
		if len(newProblems(newFakeUCI(append(slices.Clone(sections), candidate)...), foreign)) == 0 {
			sections = append(sections, candidate)
		}
	}

	return sections
}

// TestProperty_SyncKeepsDnsmasqStartingAndConverges runs external-dns sync
// loops over generated routers and desired sets with every policy and checks
// the invariants the CNAME handling exists for. One instance writes; the
// race between concurrent writers is outside what this test can cover.
func TestProperty_SyncKeepsDnsmasqStartingAndConverges(t *testing.T) {
	t.Parallel()

	const cases = 2000

	rnd := rand.New(rand.NewPCG(7, 11)) //nolint:gosec // reproducible test input, not a secret

	for index := range cases {
		foreign := randomForeign(rnd)
		start := randomOwned(rnd, foreign)
		desired := randomDesired(rnd)

		for name, policy := range policies() {
			fake := newFakeUCI(start...)
			prov := newProvider(fake)
			describeCase := fmt.Sprintf("case %d, %s: start=%v desired=%v", index, name, start, desired)

			states := make([]string, 0, 4)

			for sync := range 4 {
				before := fake.owned(owner)

				syncWithPolicy(t, prov, policy, cloneEndpoints(desired))

				require.Empty(t, newProblems(fake, foreign), "%s, sync %d: dnsmasq would not start", describeCase, sync)
				require.Contains(t, fake.owned(owner), "domain "+unrelatedName+" "+ipv4One, "%s, sync %d", describeCase, sync)
				requireDesiredCNAMEsKept(t, before, fake.owned(owner), desired, describeCase, sync)

				states = append(states, strings.Join(slices.Sorted(slices.Values(fake.owned(owner))), "|"))
			}

			require.Equal(t, states[2], states[3], "%s: no fixed point after 3 syncs", describeCase)
		}
	}
}

func cloneEndpoints(endpoints []*endpoint.Endpoint) []*endpoint.Endpoint {
	clones := make([]*endpoint.Endpoint, 0, len(endpoints))

	for _, endp := range endpoints {
		clones = append(clones, endp.DeepCopy())
	}

	return clones
}

// requireDesiredCNAMEsKept checks that an owned CNAME whose alias is still
// desired by a valid endpoint is there after the sync, with this or another
// target: a refused update keeps the old record, and duplicates in the
// desired set never make the provider drop the alias altogether.
func requireDesiredCNAMEsKept(t *testing.T, before, after []string, desired []*endpoint.Endpoint, describeCase string, sync int) {
	t.Helper()

	aliases := func(records []string) map[string]bool {
		found := map[string]bool{}

		for _, rec := range records {
			fields := strings.Fields(rec)
			if fields[0] == typeCNAME {
				found[strings.ToLower(fields[1])] = true
			}
		}

		return found
	}

	remaining := aliases(after)

	for alias := range aliases(before) {
		wanted := slices.ContainsFunc(desired, func(endp *endpoint.Endpoint) bool {
			return endp.RecordType == endpoint.RecordTypeCNAME && strings.EqualFold(strings.TrimSuffix(endp.DNSName, "."), alias)
		})
		require.True(t, !wanted || remaining[alias], "%s, sync %d: desired CNAME %s was removed", describeCase, sync, alias)
	}
}
