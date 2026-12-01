package provider

import (
	"slices"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	"sigs.k8s.io/external-dns/endpoint"
)

// The dnsmasq contract: a batch never adds a cname section that, together
// with the config committed when the batch reads it, makes dnsmasq refuse
// its configuration, because dnsmasq then does not start and the whole
// network loses DNS and DHCP. Tried by hand on OpenWrt 24.10 and 25.12,
// dnsmasq refuses two things a cname section can cause, comparing names
// case-insensitively: a second cname section with the same alias ("duplicate
// CNAME"), and a chain of cname sections that leads back to an alias in it,
// a CNAME to itself included ("CNAME loop"). It accepts an alias that is also
// a domain or host name, a target that does not exist, and identical domain
// sections. Every cname section in the dhcp config counts, whoever made it,
// read the way dnsmasq reads it (see cnameNames). The guarantee holds within
// one webhook instance, against the config committed when its batch reads
// dhcp; uci has no lock another writer would honour.
// ApplyChanges checks every batch inside its session, against the sections
// that remain after the batch's deletions, and refuses a batch that would
// cause either; TestApplyChanges_RefusesCNAMEsDnsmasqRejects pins it and the
// e2e test restarts dnsmasq after each attempt.

// cnameSection is what dnsmasq makes of one cname section: every alias in it
// points to each of targets, which holds at most one name unless the section
// could not be read with certainty.
type cnameSection struct {
	aliases, targets []string
}

// nameKey compares names the way dnsmasq does.
func nameKey(name string) string {
	return strings.ToLower(normalize(strings.TrimSpace(name)))
}

// cnameNames reads a cname section the way dnsmasq reads the
// --cname=<cname>,<target> line the init script writes from it:
// <alias>[,<alias>...],<target>[,<ttl>]. A hand-made section can carry
// several aliases in cname and a TTL or more names in target. A list value,
// which the init script joins with spaces, or a name with a space in it is
// read conservatively: each of its names counts as an alias and as a target.
func cnameNames(options map[string]any) cnameSection {
	if skippedByInitScript(options) {
		return cnameSection{}
	}

	var names []string

	certain := true

	for _, key := range []string{optionCNAME, optionTarget} {
		switch value := options[key].(type) {
		case string:
			names = append(names, strings.Split(value, ",")...)
		case []any:
			certain = false

			for _, item := range value {
				text, _ := item.(string)
				names = append(names, strings.Split(text, ",")...)
			}
		}
	}

	names = slices.DeleteFunc(names, func(name string) bool { return strings.TrimSpace(name) == "" })

	// dnsmasq reads a numeric last field as a TTL only after an alias and a
	// target: in --cname=b,300 the target is 300.
	if len(names) > 2 {
		_, err := strconv.Atoi(strings.TrimSpace(names[len(names)-1]))
		if err == nil {
			names = names[:len(names)-1]
		}
	}

	if slices.ContainsFunc(names, func(name string) bool { return strings.ContainsAny(strings.TrimSpace(name), " \t") }) {
		certain = false
	}

	if !certain {
		fields := make([]string, 0, len(names))

		for _, name := range names {
			fields = append(fields, strings.Fields(name)...)
		}

		return cnameSection{aliases: fields, targets: fields}
	}

	if len(names) < 2 {
		return cnameSection{aliases: names}
	}

	return cnameSection{aliases: names[:len(names)-1], targets: names[len(names)-1:]}
}

// skippedByInitScript reports whether the init script writes nothing for the
// section because its cname or target is empty, so dnsmasq never sees it.
func skippedByInitScript(options map[string]any) bool {
	for _, key := range []string{optionCNAME, optionTarget} {
		value, isString := options[key].(string)
		if options[key] == nil || isString && strings.TrimSpace(value) == "" {
			return true
		}
	}

	return false
}

func appendCNAME(sections []cnameSection, options map[string]any) []cnameSection {
	if options[".type"] != typeCNAME {
		return sections
	}

	return append(sections, cnameNames(options))
}

// cnameConflict returns why adding the CNAME alias -> target next to the
// sections would stop dnsmasq, or "" if it would not. A loop made only of the
// sections is not the CNAME's doing and is not reported.
func cnameConflict(sections []cnameSection, alias, target string) string {
	next := map[string][]string{}

	for _, section := range sections {
		for _, name := range section.aliases {
			if nameKey(name) == nameKey(alias) {
				return "another cname section has the same alias"
			}

			for _, to := range section.targets {
				next[nameKey(name)] = append(next[nameKey(name)], nameKey(to))
			}
		}
	}

	if reaches(next, nameKey(target), nameKey(alias)) {
		return "the CNAME chain leads back to its alias"
	}

	return ""
}

// reaches reports whether a chain of CNAMEs leads from name to goal.
func reaches(next map[string][]string, name, goal string) bool {
	visited := map[string]bool{}
	queue := []string{name}

	for len(queue) > 0 {
		name, queue = queue[0], queue[1:]

		if name == goal {
			return true
		}

		if !visited[name] {
			visited[name] = true
			queue = append(queue, next[name]...)
		}
	}

	return false
}

// checkCNAMEs refuses a batch whose cname sections dnsmasq would reject once
// the deleted sections are gone and the created ones are added, in batch
// order.
func checkCNAMEs(current map[string]map[string]any, deleted []record, created []*endpoint.Endpoint) error {
	var sections []cnameSection

	for sectionID, options := range current {
		if !slices.ContainsFunc(deleted, func(rec record) bool { return rec.section == sectionID }) {
			sections = appendCNAME(sections, options)
		}
	}

	for _, endp := range created {
		if endp.RecordType != endpoint.RecordTypeCNAME || len(endp.Targets) != 1 {
			continue
		}

		reason := cnameConflict(sections, endp.DNSName, endp.Targets[0])
		if reason != "" {
			return errors.Errorf("refusing CNAME %s -> %s: %s, and dnsmasq would not start", endp.DNSName, endp.Targets[0], reason)
		}

		sections = append(sections, cnameSection{aliases: []string{endp.DNSName}, targets: []string{endp.Targets[0]}})
	}

	return nil
}
