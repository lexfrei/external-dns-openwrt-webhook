package provider_test

import (
	"context"
	"testing"
	"testing/synctest"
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
	firstAdd          = "uci.add#1"
	transactionTarget = "x.example.net"
)

func directionSwap() *plan.Changes {
	return &plan.Changes{
		UpdateOld: []*endpoint.Endpoint{ep(nameB, endpoint.RecordTypeCNAME, transactionTarget), ep(nameA, endpoint.RecordTypeCNAME, nameB)},
		UpdateNew: []*endpoint.Endpoint{ep(nameB, endpoint.RecordTypeCNAME, nameA), ep(nameA, endpoint.RecordTypeCNAME, transactionTarget)},
	}
}

func TestTransaction_NeverCommitsAnUnsafePrefix(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		fake := newFakeUCI(cname(nameA, nameB, owner), cname(nameB, transactionTarget, owner))
		fake.before = map[string]func(){firstAdd: func() { time.Sleep(6 * time.Second) }}

		require.NoError(t, newProvider(fake).ApplyChanges(t.Context(), directionSwap()))
		assert.ElementsMatch(t, []string{"cname " + nameA + " " + transactionTarget, "cname " + nameB + " " + nameA}, fake.owned(owner))
		assert.Equal(t, 1, fake.count(callApply))
	})
}

func TestTransaction_CancellationBeforeSecondUpdateCommitsNothing(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		fake := newFakeUCI(cname(nameA, nameB, owner), cname(nameB, transactionTarget, owner))
		ctx, cancel := context.WithCancel(t.Context())

		defer cancel()

		fake.before = map[string]func(){firstAdd: func() {
			time.Sleep(6 * time.Second)
			cancel()
		}}
		prov := provider.New(&cancelAwareRouter{fakeUCI: fake}, owner, endpoint.NewDomainFilter(nil))

		require.ErrorIs(t, prov.ApplyChanges(ctx, directionSwap()), context.Canceled)
		assert.ElementsMatch(t, []string{"cname " + nameA + " " + nameB, "cname " + nameB + " " + transactionTarget}, fake.owned(owner))
		assert.Zero(t, fake.count(callApply))
		assert.Equal(t, fake.committed, fake.staged)
	})
}

func TestApplyChanges_NothingWritableOpensNoSession(t *testing.T) {
	t.Parallel()

	fake := newFakeUCI(handMade(nameB, nameA))

	require.NoError(t, newProvider(fake).ApplyChanges(t.Context(), &plan.Changes{
		Create: []*endpoint.Endpoint{ep(nameA, endpoint.RecordTypeCNAME, nameB), ep("bad name.example.com", endpoint.RecordTypeA, ipv4One)},
	}))
	assert.Zero(t, fake.sessions)
	assert.Zero(t, fake.count(callApply))
}

type cancelAwareRouter struct{ *fakeUCI }

func (r *cancelAwareRouter) Session(ctx context.Context) (ubus.Caller, error) {
	session, err := r.fakeUCI.Session(ctx)

	return cancelAwareSession{session}, err
}

type cancelAwareSession struct{ ubus.Caller }

func (s cancelAwareSession) Call(ctx context.Context, object, method string, args, out any) error {
	err := ctx.Err()
	if err != nil {
		return errors.WithStack(err)
	}

	return s.Caller.Call(ctx, object, method, args, out) //nolint:wrapcheck // preserve the router's error identity
}
