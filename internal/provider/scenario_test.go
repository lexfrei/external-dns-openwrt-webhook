package provider_test

import (
	"fmt"
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/dnsmetrics"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

func policies() map[string]plan.Policy {
	return map[string]plan.Policy{
		policySync:    &plan.SyncPolicy{},
		"upsert-only": &plan.UpsertOnlyPolicy{},
		"create-only": &plan.CreateOnlyPolicy{},
	}
}

func describe(changes *plan.Changes) string {
	return fmt.Sprintf("create=%v updateOld=%v updateNew=%v delete=%v", changes.Create, changes.UpdateOld, changes.UpdateNew, changes.Delete)
}

func cnamesFor(fake *fakeUCI, alias string) []string {
	var found []string

	for _, sec := range fake.committed {
		if sec[keyType] == typeCNAME && sec[typeCNAME] == alias {
			found = append(found, fmt.Sprint(sec[keyTarget]))
		}
	}

	return found
}

// Two sources can point one alias at different targets; external-dns sends
// both to AdjustEndpoints, and its planner picks one. Exactly one CNAME is
// written, the record already on the router is never deleted for nothing,
// and the state settles.
func TestScenario_TwoTargetsForOneAlias(t *testing.T) {
	t.Parallel()

	for name, policy := range policies() {
		for start, router := range map[string][]section{"empty router": nil, "one target already written": {cname(nameA, nameB, owner)}} {
			t.Run(name+", "+start, func(t *testing.T) {
				t.Parallel()

				fake := newFakeUCI(router...)
				prov := newProvider(fake)

				states := make([][]string, 0, 4)

				for sync := range 4 {
					changes := syncWithPolicy(t, prov, policy, []*endpoint.Endpoint{
						ep(nameA, endpoint.RecordTypeCNAME, nameB),
						ep(nameA, endpoint.RecordTypeCNAME, nameC),
					})
					t.Logf("sync %d: %s", sync, describe(changes))

					targets := cnamesFor(fake, nameA)
					assert.Len(t, targets, 1, "sync %d", sync)
					states = append(states, targets)
				}

				assert.Equal(t, states[1], states[3], "the state flaps")
			})
		}
	}
}

// The same CNAME from two sources, with and without the trailing dot, is one
// record, and the plan is empty from the second sync on.
func TestScenario_SameCNAMEWithAndWithoutDot(t *testing.T) {
	t.Parallel()

	for name, policy := range policies() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI()
			prov := newProvider(fake)

			for sync := range 3 {
				changes := syncWithPolicy(t, prov, policy, []*endpoint.Endpoint{
					ep(nameA, endpoint.RecordTypeCNAME, nameB),
					ep(nameA, endpoint.RecordTypeCNAME, nameB+"."),
				})
				t.Logf("sync %d: %s", sync, describe(changes))
				assert.Equal(t, []string{nameB}, cnamesFor(fake, nameA), "sync %d", sync)

				if sync > 0 {
					assert.True(t, isEmpty(changes), "sync %d: %s", sync, describe(changes))
				}
			}
		})
	}
}

// A CNAME the router refuses for good is planned as a create on every sync
// and refused once per sync; nothing else is blocked or deleted.
//
//nolint:paralleltest // reads a process-wide metric
func TestScenario_PermanentlyRefusedCNAME(t *testing.T) {
	for name, policy := range policies() {
		t.Run(name, func(t *testing.T) {
			fake := newFakeUCI(handMade(nameB, nameA), domain("kept.example.com", ipv4Two, owner))
			prov := newProvider(fake)
			desired := func() []*endpoint.Endpoint {
				return []*endpoint.Endpoint{
					ep(nameA, endpoint.RecordTypeCNAME, nameB),
					ep(unrelatedName, endpoint.RecordTypeA, ipv4One),
					ep("kept.example.com", endpoint.RecordTypeA, ipv4Two),
				}
			}

			for sync := range 3 {
				before := refused(t, dnsmetrics.ReasonCNAMEConflict)
				changes := syncWithPolicy(t, prov, policy, desired())
				t.Logf("sync %d: %s", sync, describe(changes))

				assert.Empty(t, changes.Delete, "sync %d deletes", sync)
				assert.InDelta(t, before+1, refused(t, dnsmetrics.ReasonCNAMEConflict), 0, "one refusal per sync")
				assert.Empty(t, cnamesFor(fake, nameA))
				assert.ElementsMatch(t, []string{"domain " + unrelatedName + " " + ipv4One, "domain kept.example.com " + ipv4Two}, fake.owned(owner))
			}
		})
	}
}

// Two sources can name one alias in different case. The planner keeps one,
// and exactly one CNAME is written.
func TestScenario_SameAliasInAnotherCase(t *testing.T) {
	t.Parallel()

	for name, policy := range policies() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI(cname(nameA, nameB, owner))
			prov := newProvider(fake)

			for sync := range 3 {
				changes := syncWithPolicy(t, prov, policy, []*endpoint.Endpoint{
					ep(nameA, endpoint.RecordTypeCNAME, nameB),
					ep("A.EXAMPLE.COM", endpoint.RecordTypeCNAME, nameB),
				})
				t.Logf("sync %d: %s", sync, describe(changes))
				assert.Equal(t, []string{nameB}, cnamesFor(fake, nameA), "sync %d", sync)
			}
		})
	}
}

// Under upsert-only a stale own CNAME survives. Updating another CNAME so
// that it would loop with it refuses the new version, and the old one stays:
// upsert-only never deletes.
func TestScenario_RefusedUpdateUnderUpsertOnlyKeepsTheOldRecord(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(cname(nameB, appName, owner), cname(appName, nameX, owner))
	prov := newProvider(fake)

	for sync := range 3 {
		changes := syncWithPolicy(t, prov, &plan.UpsertOnlyPolicy{}, []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeCNAME, nameB)})
		t.Logf("sync %d: %s", sync, describe(changes))
		assert.Equal(t, []string{nameX}, cnamesFor(fake, appName), "sync %d", sync)
		assert.Equal(t, []string{appName}, cnamesFor(fake, nameB), "sync %d", sync)
	}
}
