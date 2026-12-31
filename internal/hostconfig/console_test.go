//go:build linux || darwin

package hostconfig

import "testing"

func TestConsoleSection(t *testing.T) {
	standard := DefaultConsole()
	for section, want := range map[string]Console{
		"":            standard,
		"console: {}": standard,
		"console: {url: 'https://console.example:8443'}":                                    {"https://console.example:8443", standard.Authentication, "", standard.APIKeyEnvironment},
		"console: {authentication: api-key-env, api_key_env: MY_KEY}":                       {standard.URL, "api-key-env", "", "MY_KEY"},
		"console: {authentication: secret-store, credential_id: console, url: 'https://c'}": {"https://c", "secret-store", "console", ""},
	} {
		if c, err := Parse([]byte(minimal+section), linuxDefaults(t)); err != nil || c.Console != want {
			t.Error(section, c.Console, err)
		}
	}
	for section, want := range map[string]error{
		"url: 'http://console.example'": errConsoleURL, "url: 'https://console.example/'": errConsoleURL, "url: 'https://console.example/api'": errConsoleURL, "url: 'https://a@console.example'": errConsoleURL, "url: 'https://'": errConsoleURL, "url: console.example": errConsoleURL, "url: 'https://console.example?x=y'": errConsoleURL,
		"authentication: api-key-env": errConsoleKey, "authentication: secret-store": errConsoleKey, "api_key_env: MY_KEY": errConsoleKey, "credential_id: x": errConsoleKey, "authentication: none": errConsoleKey,
		"authentication: api-key-env, api_key_env: 1KEY": errConsoleKey, "authentication: secret-store, credential_id: a, api_key_env: B": errConsoleKey, "authentication: api-key-env, api_key_env: isk_not-a-name": errConsoleKey,
		"api_key: isk_x": ErrInvalid,
	} {
		if _, err := Parse([]byte(minimal+"console: {"+section+"}"), linuxDefaults(t)); err != want {
			t.Error(section, err)
		}
	}
}
