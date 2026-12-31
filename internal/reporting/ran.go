//go:build linux || darwin

package reporting

import (
	"encoding/json"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
)

const (
	profileNotRecorded     = "target_profile_not_recorded"
	environmentNotRecorded = "environment_not_recorded"
)

// ranWith reads what the campaign ran with from its preparation, which was saved before
// it started. So a profile file that has changed since makes no difference.
func ranWith(hostPolicy, environment json.RawMessage) (ran campaign.Ran, err error) {
	var policy struct {
		Profile json.RawMessage `json:"target_profile"`
	}
	var profile struct {
		ID string `json:"id"`
		// The saved copy of a profile for a direct HTTP target leaves out its private
		// details, and gives the digest of the whole.
		Digest string `json:"private_profile_digest"`
	}
	var live struct {
		Digest string `json:"environment_digest"`
	}
	if len(hostPolicy) > 0 && json.Unmarshal(hostPolicy, &policy) != nil || len(policy.Profile) > 0 && json.Unmarshal(policy.Profile, &profile) != nil || len(environment) > 0 && json.Unmarshal(environment, &live) != nil {
		return ran, campaign.ErrCorrupt
	}
	ran.Environment = live.Digest
	if profile.ID == "" {
		return ran, nil
	}
	if profile.Digest == "" {
		profile.Digest, err = contracts.CanonicalDigest(policy.Profile, campaign.DerivedManifestLimit)
	}
	ran.Profile = &campaign.TargetProfile{ID: profile.ID, Digest: profile.Digest}
	return ran, err
}

// notRecorded lists what a test campaign's records do not say about what it ran with.
func notRecorded(m campaign.RunManifest, ran campaign.Ran) (missing []string) {
	if m.Tests() && ran.Profile == nil {
		missing = append(missing, profileNotRecorded)
	}
	if m.Tests() && ran.Environment == "" && m.Target.Native() {
		missing = append(missing, environmentNotRecorded)
	}
	return missing
}

// Unrecorded explains the gaps that are about what the campaign ran with.
func Unrecorded(gaps []string) []string {
	said := []string{}
	for _, gap := range gaps {
		switch gap {
		case profileNotRecorded:
			said = append(said, "The campaign's records do not say which target profile it ran with.")
		case environmentNotRecorded:
			said = append(said, "The campaign's records do not say which environment it ran against.")
		}
	}
	return said
}
