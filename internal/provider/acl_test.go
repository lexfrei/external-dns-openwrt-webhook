package provider_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

const (
	repoRoot = "../.."
	aclFile  = "hack/rpcd-acl.json"
	aclName  = "external-dns"
)

type aclScope struct {
	Ubus map[string][]string `json:"ubus"`
	UCI  []string            `json:"uci"`
}

type aclGroup struct {
	Description string   `json:"description"`
	Read        aclScope `json:"read"`
	Write       aclScope `json:"write"`
}

// decodeACL rejects keys the types above do not know, so that a grant this
// test does not model cannot slip through unchecked.
func decodeACL(t *testing.T, text, source string) map[string]aclGroup {
	t.Helper()

	var acl map[string]aclGroup

	// UnmarshalDecode reads the first JSON value and leaves the rest of a
	// documentation page alone.
	err := json.UnmarshalDecode(jsontext.NewDecoder(strings.NewReader(text)), &acl, json.RejectUnknownMembers(true))
	require.NoError(t, err, source)

	return acl
}

func readACL(t *testing.T) map[string]aclGroup {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(repoRoot, aclFile))
	require.NoError(t, err)

	return decodeACL(t, string(raw), aclFile)
}

// everyCall drives the provider through every path that reaches the router:
// reading, a committed batch, and a failed batch that is reverted.
func everyCall(t *testing.T) []string {
	t.Helper()

	fake := newFakeUCI(domain(appName, ipv4One, owner))
	prov := newProvider(fake)

	_, err := prov.Records(t.Context())
	require.NoError(t, err)

	require.NoError(t, prov.ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{ep(aliasName, endpoint.RecordTypeCNAME, appName)},
	}))

	fake.failOn = callApply + "#2"

	require.ErrorIs(t, prov.ApplyChanges(t.Context(), &plan.Changes{
		Delete: []*endpoint.Endpoint{ep(appName, endpoint.RecordTypeA, ipv4One)},
	}), errInjected)

	return slices.Sorted(maps.Keys(fake.seen))
}

// TestRPCDContract_ACLGrantsExactlyTheCallsMade pins the provider's contract
// with rpcd against the ACL operators install: every uci method the provider
// calls is granted, nothing else is, and no config but dhcp is reachable.
// The fake rejects any config but dhcp, so the calls themselves stay on it.
func TestRPCDContract_ACLGrantsExactlyTheCallsMade(t *testing.T) {
	t.Parallel()

	acl := readACL(t)
	require.Equal(t, []string{aclName}, slices.Collect(maps.Keys(acl)))

	group := acl[aclName]

	var granted []string

	for _, scope := range []aclScope{group.Read, group.Write} {
		assert.Equal(t, []string{"uci"}, slices.Collect(maps.Keys(scope.Ubus)), "ubus objects")
		assert.Equal(t, []string{configDHCP}, scope.UCI, "uci configs")

		for _, method := range scope.Ubus["uci"] {
			granted = append(granted, "uci."+method)
		}
	}

	slices.Sort(granted)
	assert.Equal(t, everyCall(t), granted)
}

// The documentation quotes the ACL for operators to paste onto the router; a
// copy that drifts from hack/rpcd-acl.json breaks the provider or grants more
// than it needs.
func TestDocumentedACLsMatchTheFile(t *testing.T) {
	t.Parallel()

	want := readACL(t)
	pages := []string{filepath.Join(repoRoot, "README.md")}

	err := filepath.WalkDir(filepath.Join(repoRoot, "docs"), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".md") {
			pages = append(pages, path)
		}

		return err
	})
	require.NoError(t, err)

	quoted := 0

	for _, page := range pages {
		raw, err := os.ReadFile(page)
		require.NoError(t, err)

		text := string(raw)
		marker := `"` + aclName + `": {`

		for offset := strings.Index(text, marker); offset >= 0; offset = nextIndex(text, marker, offset) {
			start := strings.LastIndex(text[:offset], "{")

			assert.Equal(t, want, decodeACL(t, text[start:], page), page)

			quoted++
		}
	}

	assert.Positive(t, quoted, "no page quotes the ACL")
}

func nextIndex(text, marker string, offset int) int {
	next := strings.Index(text[offset+1:], marker)
	if next < 0 {
		return -1
	}

	return offset + 1 + next
}
