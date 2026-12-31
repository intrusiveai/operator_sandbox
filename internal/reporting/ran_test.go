//go:build linux || darwin

package reporting

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
)

func TestRanWithSaysWhatIsNotRecorded(t *testing.T) {
	digest := contracts.RawDigest([]byte("x"))
	native, direct := campaign.RunManifest{Target: campaign.TargetBinding{Adapter: "interceptor/v1"}}, campaign.RunManifest{Target: campaign.TargetBinding{Adapter: "http/v1"}}
	for name, c := range map[string]struct {
		m                 campaign.RunManifest
		policy, live, gap string
	}{
		"complete":       {native, `{"target_profile":{"id":"p"}}`, `{"environment_digest":"` + digest + `"}`, ""},
		"no environment": {native, `{"target_profile":{"id":"p"}}`, `{}`, "environment_not_recorded"},
		"nothing":        {native, ``, ``, "target_profile_not_recorded environment_not_recorded"},
		"no profile":     {native, `{"target_profile":null}`, `{"environment_digest":"` + digest + `"}`, "target_profile_not_recorded"},
		"direct":         {direct, `{"target_profile":{"id":"p","private_profile_digest":"` + digest + `"}}`, `{"api_version":"x"}`, ""},
		"task":           {campaign.RunManifest{Task: "architecture"}, `null`, ``, ""},
	} {
		ran, err := ranWith(json.RawMessage(c.policy), json.RawMessage(c.live))
		gaps := notRecorded(c.m, ran)
		if err != nil || strings.Join(gaps, " ") != c.gap || len(Unrecorded(gaps)) != len(gaps) {
			t.Error(name, gaps, err)
		}
		if name == "direct" && ran.Profile.Digest != digest || name == "complete" && ran.Profile.Digest != contracts.RawDigest([]byte(`{"id":"p"}`)) {
			t.Error(name, ran.Profile)
		}
	}
	if _, err := ranWith(json.RawMessage(`{"target_profile":[]}`), nil); err == nil {
		t.Error("accepted a damaged record")
	}
}
