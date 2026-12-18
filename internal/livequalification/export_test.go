//go:build linux || darwin

package livequalification

import (
	"context"

	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
)

// ProbeProvider runs the provider conversation of `qualify --live` through the
// client it connects, so tests outside this package can see what it sends. The
// plan asks for the profile's whole completion allowance.
func ProbeProvider(ctx context.Context, profile *modelprovider.Profile) error {
	client, err := probeClient(ctx, profile, nil)
	if err != nil {
		return err
	}
	defer client.Close()
	q := &Prepared{plan: Plan{APIVersion: Version, Kind: "provider", CaseID: "case-1", MaximumModelCalls: 3, MaximumOutputTokens: profile.Settings().MaximumCompletionTokens, TimeoutSeconds: 60}, profile: profile}
	e := &execution{q: q, sink: func(Record) error { return nil }}
	return e.provider(ctx, client)
}
