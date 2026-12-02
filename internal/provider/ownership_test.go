package provider_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// ownershipVector is one case of the ownership contract: a section already on
// the router, and whether the provider may see and delete it.
type ownershipVector struct {
	name    string
	section section
	// remove is the deletion external-dns would send for the section's record.
	remove *endpoint.Endpoint
	owned  bool
}

func ownershipVectors() []ownershipVector {
	return []ownershipVector{
		{
			name:    "domain section with the owner ID",
			section: domain(appName, ipv4One, owner),
			remove:  ep(appName, endpoint.RecordTypeA, ipv4One),
			owned:   true,
		},
		{
			name:    "cname section with the owner ID",
			section: cname(aliasName, appName, owner),
			remove:  ep(aliasName, endpoint.RecordTypeCNAME, appName),
			owned:   true,
		},
		{
			name:    "section without the marker",
			section: domain(appName, ipv4One, ""),
			remove:  ep(appName, endpoint.RecordTypeA, ipv4One),
		},
		{
			name:    "section of another owner",
			section: domain(appName, ipv4One, otherOwner),
			remove:  ep(appName, endpoint.RecordTypeA, ipv4One),
		},
		{
			// uci values are case-sensitive; so is the owner ID.
			name:    "owner ID in another case",
			section: domain(appName, ipv4One, "External-DNS"),
			remove:  ep(appName, endpoint.RecordTypeA, ipv4One),
		},
		{
			// rpcd returns a list option as a JSON array.
			name:    "marker set as a list",
			section: section{keyType: typeDomain, keyName: appName, keyIP: ipv4One, keyOwner: []any{owner}},
			remove:  ep(appName, endpoint.RecordTypeA, ipv4One),
		},
		{
			name:    "marked section of a type the provider does not manage",
			section: section{keyType: typeHost, keyName: appName, keyIP: ipv4One, keyOwner: owner},
			remove:  ep(appName, endpoint.RecordTypeA, ipv4One),
		},
		{
			name:    "marked domain section without a valid address",
			section: domain(appName, "router", owner),
			remove:  ep(appName, endpoint.RecordTypeA, "router"),
		},
	}
}

// TestOwnershipContract pins which sections the provider treats as its own:
// it reports and deletes those, and never touches any other section.
func TestOwnershipContract(t *testing.T) {
	t.Parallel()

	for _, vector := range ownershipVectors() {
		t.Run(vector.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeUCI(vector.section)
			prov := newProvider(fake)

			records, err := prov.Records(t.Context())
			require.NoError(t, err)

			if vector.owned {
				assert.Equal(t, []*endpoint.Endpoint{vector.remove}, records)
			} else {
				assert.Empty(t, records)
			}

			require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{Delete: []*endpoint.Endpoint{vector.remove}}))

			assert.Equal(t, vector.owned, len(fake.committed) == 0, "section left on the router: %v", fake.committed)
		})
	}
}

// TestCreatedSectionsAreOwned pins the other half of the contract: whatever
// the provider writes, it recognises as its own afterwards.
func TestCreatedSectionsAreOwned(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI()
	prov := newProvider(fake)
	created := []*endpoint.Endpoint{
		ep(aliasName, endpoint.RecordTypeCNAME, appName),
		ep(appName, endpoint.RecordTypeA, ipv4One, ipv4Two),
		ep(appName, endpoint.RecordTypeAAAA, ipv6One),
	}

	adjusted, err := prov.AdjustEndpoints(t.Context(), created)
	require.NoError(t, err)
	require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{Create: adjusted}))

	for id, sec := range fake.committed {
		assert.Equal(t, owner, sec[keyOwner], "section %s", id)
	}

	records, err := prov.Records(t.Context())
	require.NoError(t, err)
	assert.Equal(t, created, records)
}
