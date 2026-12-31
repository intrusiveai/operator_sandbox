//go:build linux || darwin

package hostconfig

import (
	"net/url"
	"regexp"

	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

// Console says where push and pull send and fetch files, and where their key is. It
// never holds the key.
type Console struct {
	URL               string `json:"url"`
	Authentication    string `json:"authentication"`
	CredentialID      string `json:"credential_id,omitempty"`
	APIKeyEnvironment string `json:"api_key_env,omitempty"`
}

var (
	errConsoleURL = diagnostictext.New("console.url must be an https address without a path, such as https://console.us.intrusive.ai")
	errConsoleKey = diagnostictext.New("console.authentication must be secret-store with console.credential_id, or api-key-env with console.api_key_env")
	environment   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// DefaultConsole is what applies without a console section, so that CI needs no file.
func DefaultConsole() Console {
	return Console{URL: "https://console.us.intrusive.ai", Authentication: "api-key-env", APIKeyEnvironment: "INTRUSIVE_CONSOLE_API_KEY"}
}

func (c Console) complete() (Console, error) {
	standard := DefaultConsole()
	if c.URL == "" {
		c.URL = standard.URL
	}
	if u, err := url.Parse(c.URL); err != nil || u.Host == "" || c.URL != "https://"+u.Host {
		return Console{}, errConsoleURL
	}
	switch {
	case c.Authentication+c.CredentialID+c.APIKeyEnvironment == "":
		c.Authentication, c.APIKeyEnvironment = standard.Authentication, standard.APIKeyEnvironment
	case c.Authentication == "api-key-env" && c.CredentialID == "" && environment.MatchString(c.APIKeyEnvironment):
	case c.Authentication == "secret-store" && c.CredentialID != "" && c.APIKeyEnvironment == "":
	default:
		return Console{}, errConsoleKey
	}
	return c, nil
}
