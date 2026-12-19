//go:build linux || darwin

package modelprovider

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

// CampaignHeader tells the INTRUSIVE.AI model gateway which campaign a request
// belongs to, so it can record usage per campaign. Other endpoints never get it.
const CampaignHeader = "X-Operator-Campaign-Id"

// ErrGatewayPrompt refuses a campaign that would change the system prompt
// before any model call: the gateway accepts only a release's shipped prompt.
var ErrGatewayPrompt = diagnostictext.New("the INTRUSIVE.AI model gateway accepts only the shipped system prompt and refuses campaigns that replace or extend it; start the campaign without --system-prompt and --system-prompt-append, or use a model profile for another endpoint")

// IsGateway reports whether a model endpoint is the INTRUSIVE.AI model gateway:
// any host under intrusive.ai. It decides both where the campaign header is
// sent and when changed system prompts are refused.
func IsGateway(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return strings.HasSuffix(host, ".intrusive.ai")
}

// ContextTooLong reports whether the provider refused a request because the
// conversation is longer than the model accepts. The model did no work.
func (d Diagnostic) ContextTooLong() bool {
	return d.Category == "http_rejection" && (d.HTTPStatus == http.StatusBadRequest || d.Reason == "late_rejection") && d.ProviderCode == "context_length_exceeded"
}

// SetCampaignID selects the campaign id sent to the gateway with every model
// request. Campaign ids already have the gateway's required form: 1 to 128
// characters matching [A-Za-z0-9][A-Za-z0-9._:-]*.
func (c *Client) SetCampaignID(campaignID string) error {
	if c == nil || !id.MatchString(campaignID) {
		return ErrRequest
	}
	c.campaignID = campaignID
	return nil
}

// CampaignID is the campaign id sent to the gateway, if one was set.
func (c *Client) CampaignID() string {
	if c == nil {
		return ""
	}
	return c.campaignID
}
