// Package provider manages dnsmasq records on an OpenWrt router through the
// rpcd uci object.
package provider

import (
	"cmp"
	"context"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/dnsmetrics"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/ubus"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// The rpcd contract: the provider calls the uci methods get, add, delete,
// apply with rollback false, and revert, always on the dhcp config.
// hack/rpcd-acl.json grants exactly these calls, and
// TestRPCDContract_ACLGrantsExactlyTheCallsMade pins both. apply is called
// only after at least one change was staged, and any error from it, no data
// included, fails the batch. delete answering ubus.ErrNotFound means the
// section is already gone. revert with nothing staged answers success on a
// real rpcd; the provider accepts ubus.ErrNoData there as well. apply and
// revert act on the batch session's staged changes only: changes pending in
// another session, such as unsaved LuCI edits, or in root's own save
// directory are neither committed nor dropped, as
// TestBatchesLeaveForeignPendingChangesAlone checks.
const (
	uciObject  = "uci"
	uciConfig  = "dhcp"
	argConfig  = "config"
	typeDomain = "domain"
	typeCNAME  = "cname"

	// Options of a cname section; the alias option shares the type's name.
	optionCNAME  = typeCNAME
	optionTarget = "target"

	// ownerOption carries the ownership contract. A section is the
	// provider's when this option equals the owner ID, which config.Load
	// limits to 1 to 63 ASCII letters, digits, ".", "_" or "-". The provider
	// returns and deletes only such sections and writes the option on every
	// section it adds. TestOwnershipContract pins it. dnsmasq's init script
	// ignores options it does not know.
	ownerOption = "external_dns"

	maxHostnameLength = 253
	maxLabelLength    = 63
)

// Router is the connection to rpcd; *ubus.Client implements it. Call may log
// in again when rpcd drops the session. Session returns a Caller bound to a
// new session that never logs in again, so a batch cannot span two sessions.
type Router interface {
	ubus.Caller
	Session(ctx context.Context) (ubus.Caller, error)
}

// Provider implements DNSProvider on top of /etc/config/dhcp.
type Provider struct {
	client  Router
	ownerID string
	filter  endpoint.DomainFilterInterface

	// Serializes batches. Each runs in its own rpcd session and checks its
	// CNAMEs against the committed config, so two at once could each pass
	// and together commit a duplicate alias. Records reads only committed
	// sections through the shared session and AdjustEndpoints reads nothing,
	// so neither waits for a batch; TestReadsDoNotWaitForABatch pins that.
	mu sync.Mutex

	// Keeps the reset and refill of DNSRecordsManaged from interleaving
	// between concurrent reads.
	gaugeMu sync.Mutex
}

// New returns a provider that manages only the sections marked with ownerID.
func New(client Router, ownerID string, filter endpoint.DomainFilterInterface) *Provider {
	return &Provider{client: client, ownerID: ownerID, filter: filter}
}

// record is one owned uci section: a single name-to-target mapping.
type record struct {
	section    string
	name       string
	recordType string
	target     string
}

// Records returns the records owned by this provider that match the domain filter.
func (p *Provider) Records(ctx context.Context) ([]*endpoint.Endpoint, error) {
	sections, err := p.read(ctx, p.client)
	if err != nil {
		return nil, err
	}

	records := p.owned(sections)

	var endpoints []*endpoint.Endpoint

	counts := map[string]float64{}

	for _, rec := range records {
		if !p.filter.Match(rec.name) {
			continue
		}

		counts[rec.recordType]++

		last := len(endpoints) - 1
		if last >= 0 && endpoints[last].DNSName == rec.name && endpoints[last].RecordType == rec.recordType {
			endpoints[last].Targets = append(endpoints[last].Targets, rec.target)

			continue
		}

		endpoints = append(endpoints, &endpoint.Endpoint{
			DNSName:    rec.name,
			RecordType: rec.recordType,
			Targets:    endpoint.Targets{rec.target},
		})
	}

	p.gaugeMu.Lock()
	dnsmetrics.DNSRecordsManaged.Reset()

	for recordType, count := range counts {
		dnsmetrics.DNSRecordsManaged.WithLabelValues(recordType).Set(count)
	}

	p.gaugeMu.Unlock()

	return endpoints, nil
}

func parseSection(options map[string]any) (record, bool) {
	str := func(key string) string {
		value, _ := options[key].(string)

		return value
	}

	switch options[".type"] {
	case typeDomain:
		addr, err := netip.ParseAddr(str("ip"))
		if err != nil || str("name") == "" {
			return record{}, false
		}

		recordType := endpoint.RecordTypeAAAA
		if addr.Is4() {
			recordType = endpoint.RecordTypeA
		}

		return record{name: str("name"), recordType: recordType, target: str("ip")}, true
	case typeCNAME:
		if str(optionCNAME) == "" || str(optionTarget) == "" {
			return record{}, false
		}

		return record{name: str(optionCNAME), recordType: endpoint.RecordTypeCNAME, target: str(optionTarget)}, true
	default:
		return record{}, false
	}
}

// ApplyChanges reads dhcp and, when the batch would change anything, opens an
// rpcd session of its own, reads dhcp again there, stages every deletion and
// creation and commits them with a single uci apply, so dnsmasq reloads once
// per batch. A batch that fails before the apply commits nothing: rpcd keeps
// staged changes in the session, and the provider reverts them, or they are
// gone with a lost session.
// TestApplyChanges_SessionLostMidBatchFailsWithNothingCommitted pins this.
//
// ApplyChanges is the one place that decides what reaches the router; see
// admit. One record it refuses never blocks the others: the record is left
// out of the batch, logged and counted by dnsmetrics.CountRefusal, and the
// rest is committed together. An error fails the whole batch only when the
// router or the session does.
// TestApplyChanges_RefusedRecordsDoNotBlockTheBatch pins this.
func (p *Provider) ApplyChanges(ctx context.Context, changes *plan.Changes) error {
	err := ValidateChanges(changes)
	if err != nil {
		return err
	}

	dnsmetrics.DNSChangesApplied.WithLabelValues("create").Observe(float64(len(changes.Create)))
	dnsmetrics.DNSChangesApplied.WithLabelValues("update").Observe(float64(len(changes.UpdateNew)))
	dnsmetrics.DNSChangesApplied.WithLabelValues("delete").Observe(float64(len(changes.Delete)))

	if len(changes.Create)+len(changes.UpdateNew)+len(changes.UpdateOld)+len(changes.Delete) == 0 {
		return nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	start := time.Now()
	status := dnsmetrics.StatusSuccess

	// A batch that would stage nothing, such as one whose only record is
	// refused on every sync, needs no session of its own and no apply.
	current, err := p.read(ctx, p.client)
	if err == nil {
		creates, deleted, refused := p.admit(current, changes)
		if len(creates)+len(deleted) == 0 {
			logRefusals(ctx, refused)

			return nil
		}

		var session ubus.Caller

		session, err = p.client.Session(ctx)
		if err == nil {
			err = p.stageAndApply(ctx, session, changes)
		}
	}

	if err != nil {
		status = dnsmetrics.StatusError
	}

	dnsmetrics.DNSOperationsTotal.WithLabelValues(dnsmetrics.OperationApply, status).Inc()
	dnsmetrics.DNSOperationDuration.WithLabelValues(dnsmetrics.OperationApply).Observe(time.Since(start).Seconds())

	return err
}

type newSection struct {
	sectionType string
	values      map[string]string
}

func sectionsToCreate(endpoints []*endpoint.Endpoint, ownerID string) []newSection {
	var sections []newSection

	for _, endp := range endpoints {
		for _, target := range endp.Targets {
			if endp.RecordType == endpoint.RecordTypeCNAME {
				sections = append(sections, newSection{typeCNAME, map[string]string{
					optionCNAME: normalize(endp.DNSName), optionTarget: normalize(target), ownerOption: ownerID,
				}})

				continue
			}

			sections = append(sections, newSection{typeDomain, map[string]string{
				"name": normalize(endp.DNSName), "ip": target, ownerOption: ownerID,
			}})
		}
	}

	return sections
}

// refuse logs and counts a record the provider leaves out.
func refuse(ctx context.Context, endp *endpoint.Endpoint, reason dnsmetrics.RefusalReason, detail string) {
	slog.WarnContext(ctx, "refusing record", "name", endp.DNSName, "type", endp.RecordType,
		"targets", strings.Join(endp.Targets, ","), "reason", reason.String(), "detail", detail)

	err := dnsmetrics.CountRefusal(reason)
	if err != nil {
		slog.ErrorContext(ctx, "refusal not counted", "name", endp.DNSName, "error", err)
	}
}

// supported reports whether dnsmasq can serve the endpoint from a domain or
// cname section: a hostname, no set identifier (dnsmasq has no routing
// policies, and Records could not return one), one target per alias, and
// addresses of the record's family, so that parseSection reads back the
// record that was written. What a CNAME may not do next to other sections is
// checked in cname.go.
func supported(endp *endpoint.Endpoint) bool {
	if endp == nil || !isHostname(endp.DNSName) || len(endp.Targets) == 0 || endp.SetIdentifier != "" {
		return false
	}

	switch endp.RecordType {
	case endpoint.RecordTypeA, endpoint.RecordTypeAAAA:
		return !slices.ContainsFunc(endp.Targets, func(target string) bool {
			addr, err := netip.ParseAddr(target)

			return err != nil || addr.Zone() != "" || addr.Is4() != (endp.RecordType == endpoint.RecordTypeA)
		})
	case endpoint.RecordTypeCNAME:
		return len(endp.Targets) == 1 && isHostname(endp.Targets[0])
	default:
		return false
	}
}

// isHostname is the name contract: every name and CNAME target the provider
// writes passes it, because the dnsmasq init script copies both verbatim into
// dnsmasq's config and hosts files, where a newline or a comma would start a
// directive of its own. The grammar is RFC 1123 host name syntax plus "_",
// which external-dns uses in names such as _acme-challenge: dot-separated
// labels of 1 to 63 ASCII letters, digits, "-" or "_", none starting or
// ending with "-", 253 characters in all, and an optional trailing dot.
// TestApplyChanges_LeavesOutNamesThatAreNotHostnames pins it.
func isHostname(name string) bool {
	name = normalize(name)
	if name == "" || len(name) > maxHostnameLength {
		return false
	}

	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > maxLabelLength || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}

		for _, char := range []byte(label) {
			if !isLabelByte(char) {
				return false
			}
		}
	}

	return true
}

func isLabelByte(char byte) bool {
	return char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_'
}

func normalize(name string) string {
	return strings.TrimSuffix(name, ".")
}

// AdjustEndpoints drops what the router cannot serve or the domain filter
// excludes, and clears what the router does not store: the TTL,
// provider-specific properties and the trailing dot of a CNAME target.
// external-dns compares these with what Records returns, so a value Records
// cannot return would make it plan the same update on every sync.
// TestSyncConverges pins this. It decides from each endpoint alone: what the
// router holds and which of several endpoints for one name the planner keeps
// are known only to ApplyChanges.
func (p *Provider) AdjustEndpoints(ctx context.Context, endpoints []*endpoint.Endpoint) ([]*endpoint.Endpoint, error) {
	err := ValidateEndpoints(endpoints)
	if err != nil {
		return nil, err
	}

	adjusted := slices.DeleteFunc(slices.Clone(endpoints), func(endp *endpoint.Endpoint) bool {
		refused := p.staticRefusal(endp)
		if refused != nil {
			refuse(ctx, endp, refused.reason, refused.detail)
		}

		return refused != nil
	})

	for _, endp := range adjusted {
		endp.RecordTTL = 0
		endp.ProviderSpecific = nil

		if endp.RecordType == endpoint.RecordTypeCNAME {
			endp.Targets = endpoint.Targets{normalize(endp.Targets[0])}
		}
	}

	return adjusted, nil
}

func logRefusals(ctx context.Context, refused []refusal) {
	for _, refusal := range refused {
		refuse(ctx, refusal.endp, refusal.reason, refusal.detail)
	}
}

// refusal is a record ApplyChanges leaves out, and why.
type refusal struct {
	endp   *endpoint.Endpoint
	reason dnsmetrics.RefusalReason
	detail string
}

// admit decides what the batch writes: the creations it accepts, in batch
// order, and the owned sections it deletes. A record it refuses is left out,
// and so is the deletion of its old version when it was the new half of an
// update: an update never loses the old record without writing the new one.
// Plain deletions are always performed. Among created CNAMEs that conflict
// with each other, the first in batch order (UpdateNew, then Create) wins.
// Refusing an update keeps its old section, which can make a later CNAME
// conflict with it, so admit repeats until the refusals stop changing.
func (p *Provider) admit(current map[string]map[string]any, changes *plan.Changes) ([]*endpoint.Endpoint, []record, []refusal) {
	// The UpdateNew endpoints refused so far; their UpdateOld halves stay.
	kept := map[string]bool{}
	key := func(endp *endpoint.Endpoint) string { return nameKey(endp.DNSName) + " " + endp.RecordType }

	for {
		deleted := slices.DeleteFunc(p.owned(current), func(rec record) bool {
			matches := func(endp *endpoint.Endpoint) bool {
				return normalize(endp.DNSName) == rec.name && endp.RecordType == rec.recordType
			}

			return !slices.ContainsFunc(changes.Delete, matches) &&
				!slices.ContainsFunc(changes.UpdateOld, func(endp *endpoint.Endpoint) bool {
					return matches(endp) && !kept[key(endp)]
				})
		})

		creates, refused := p.admitCreates(keptCNAMEs(current, deleted), slices.Concat(changes.UpdateNew, changes.Create))

		changed := false

		for _, refusal := range refused {
			if slices.Contains(changes.UpdateNew, refusal.endp) && !kept[key(refusal.endp)] {
				kept[key(refusal.endp)] = true
				changed = true
			}
		}

		if !changed {
			return creates, deleted, refused
		}
	}
}

// admitCreates accepts each creation that the router can take next to the
// remaining sections and the creations accepted before it.
func (p *Provider) admitCreates(sections []cnameSection, toCreate []*endpoint.Endpoint) ([]*endpoint.Endpoint, []refusal) {
	var (
		accepted []*endpoint.Endpoint
		refused  []refusal
	)

	for _, endp := range toCreate {
		static := p.staticRefusal(endp)

		switch {
		case static != nil:
			refused = append(refused, *static)
		case endp.RecordType != endpoint.RecordTypeCNAME:
			accepted = append(accepted, endp)
		default:
			reason := cnameConflict(sections, endp.DNSName, endp.Targets[0])
			if reason != "" {
				refused = append(refused, refusal{endp, dnsmetrics.ReasonCNAMEConflict, reason + ", and dnsmasq would not start"})

				continue
			}

			accepted = append(accepted, endp)
			sections = append(sections, cnameSection{aliases: []string{endp.DNSName}, targets: []string{endp.Targets[0]}})
		}
	}

	return accepted, refused
}

// staticRefusal decides what can be decided from the endpoint alone; it is
// the only check AdjustEndpoints makes, and admitCreates makes it again.
func (p *Provider) staticRefusal(endp *endpoint.Endpoint) *refusal {
	switch {
	case !supported(endp):
		return &refusal{endp, dnsmetrics.ReasonUnsupported, "dnsmasq cannot serve it from a domain or cname section"}
	case !p.filter.Match(endp.DNSName):
		return &refusal{endp, dnsmetrics.ReasonDomainFilter, "the name is outside the domain filter"}
	default:
		return nil
	}
}

// read rejects multi-instance configurations: OpenWrt includes domain and
// cname sections without an instance option in every dnsmasq instance, not
// just a default one. Zero configured instances is an inert config, allowed
// but serving no DNS. This application-level check runs before admission
// and again in the batch session, not as isolation against external writers.
// TestTopology_RecheckedInsideTheMutationSession pins the second check.
func (p *Provider) read(ctx context.Context, caller ubus.Caller) (map[string]map[string]any, error) {
	var reply struct {
		Values map[string]map[string]any `json:"values"`
	}

	err := caller.Call(ctx, uciObject, "get", map[string]any{argConfig: uciConfig}, &reply)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read dhcp config")
	}

	instances := 0

	for _, options := range reply.Values {
		if options[".type"] == "dnsmasq" {
			instances++
		}
	}

	if instances > 1 {
		return nil, errors.New("multiple dnsmasq instances are unsupported: use a router with one configured dnsmasq instance")
	}

	return reply.Values, nil
}

// ownedRecord returns the record of a section the provider owns.
func (p *Provider) ownedRecord(options map[string]any) (record, bool) {
	if options[ownerOption] != p.ownerID {
		return record{}, false
	}

	return parseSection(options)
}

// owned returns the provider's sections sorted by name, type and target, so
// that equal name and type are adjacent.
func (p *Provider) owned(sections map[string]map[string]any) []record {
	var records []record

	for sectionID, options := range sections {
		rec, ok := p.ownedRecord(options)
		if !ok {
			continue
		}

		rec.section = sectionID
		records = append(records, rec)
	}

	slices.SortFunc(records, func(a, b record) int {
		return cmp.Or(
			cmp.Compare(a.name, b.name),
			cmp.Compare(a.recordType, b.recordType),
			cmp.Compare(a.target, b.target),
		)
	})

	return records
}

// revert drops what the failed batch staged. The request context may already
// be cancelled; the staged changes must not outlive it. A lost session took
// them with it.
func revert(ctx context.Context, session ubus.Caller) {
	err := session.Call(context.WithoutCancel(ctx), uciObject, "revert", map[string]any{argConfig: uciConfig}, nil)
	if err != nil && !errors.Is(err, ubus.ErrNoData) && !errors.Is(err, ubus.ErrPermissionDenied) {
		slog.ErrorContext(ctx, "failed to revert staged uci changes", "error", err)
	}
}

// stageAndApply stages the entire admitted plan before applying it. A prefix
// of a safe final CNAME graph can contain a loop; stopping between updates is
// not safe. TestTransaction_NeverCommitsAnUnsafePrefix pins this.
func (p *Provider) stageAndApply(ctx context.Context, session ubus.Caller, changes *plan.Changes) error {
	current, err := p.read(ctx, session)
	if err != nil {
		return err
	}

	creates, deleted, refused := p.admit(current, changes)
	logRefusals(ctx, refused)

	staged, err := p.stage(ctx, session, deleted, creates)
	if err != nil {
		revert(ctx, session)

		return err
	}

	if staged == 0 {
		return nil
	}

	err = session.Call(ctx, uciObject, "apply", map[string]any{"rollback": false}, nil)
	if err != nil {
		revert(ctx, session)
	}

	return errors.Wrap(err, "failed to apply dhcp config")
}

func (p *Provider) stage(ctx context.Context, session ubus.Caller, deleted []record, creates []*endpoint.Endpoint) (int, error) {
	staged := 0

	for _, rec := range deleted {
		// ErrNotFound: someone else removed the section after it was read.
		err := session.Call(ctx, uciObject, "delete", map[string]any{argConfig: uciConfig, "section": rec.section}, nil)
		if errors.Is(err, ubus.ErrNotFound) {
			continue
		}

		if err != nil {
			return staged, errors.Wrapf(err, "failed to delete %s record %s", rec.recordType, rec.name)
		}

		staged++
	}

	for _, sec := range sectionsToCreate(creates, p.ownerID) {
		args := map[string]any{argConfig: uciConfig, "type": sec.sectionType, "values": sec.values}

		err := session.Call(ctx, uciObject, "add", args, nil)
		if err != nil {
			return staged, errors.Wrapf(err, "failed to add %s section %v", sec.sectionType, sec.values)
		}

		staged++
	}

	return staged, nil
}
