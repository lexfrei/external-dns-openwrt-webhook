package provider

import (
	"context"

	"sigs.k8s.io/external-dns/endpoint"
	"sigs.k8s.io/external-dns/plan"
)

// DNSProvider defines the interface for DNS record management operations.
type DNSProvider interface {
	// Records returns the records this provider owns that match the domain filter.
	Records(ctx context.Context) ([]*endpoint.Endpoint, error)

	ApplyChanges(ctx context.Context, changes *plan.Changes) error

	// AdjustEndpoints allows the provider to modify endpoints before they are applied.
	AdjustEndpoints(ctx context.Context, endpoints []*endpoint.Endpoint) ([]*endpoint.Endpoint, error)
}
