package provider

import (
	"github.com/cockroachdb/errors"
	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// ValidateEndpoints rejects null entries, not unsupported records. The latter
// are left out independently so they cannot block unrelated changes.
func ValidateEndpoints(endpoints []*endpoint.Endpoint) error {
	for index, endp := range endpoints {
		if endp == nil {
			return errors.Errorf("endpoint %d is null", index)
		}
	}

	return nil
}

// ValidateChanges checks the whole request before any staging is allowed.
func ValidateChanges(changes *plan.Changes) error {
	if changes == nil {
		return errors.New("changes must not be null")
	}

	for _, list := range []struct {
		name      string
		endpoints []*endpoint.Endpoint
	}{
		{"create", changes.Create},
		{"delete", changes.Delete},
		{"updateOld", changes.UpdateOld},
		{"updateNew", changes.UpdateNew},
	} {
		err := ValidateEndpoints(list.endpoints)
		if err != nil {
			return errors.Wrap(err, list.name)
		}
	}

	return nil
}
