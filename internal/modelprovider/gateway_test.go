//go:build linux || darwin

package modelprovider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestIsGatewayMatchesOnlyIntrusiveAIHosts(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"https://api.east.us.intrusive.ai/v1/chat/completions":        true,
		"https://api.west.us.intrusive.ai/v1/chat/completions":        true,
		"https://apixyz.dev.intrusive.ai/v1/chat/completions":         true,
		"https://API.EAST.US.INTRUSIVE.AI/v1/chat/completions":        true,
		"https://api.east.us.intrusive.ai.:443/v1/chat/completions":   true,
		"https://intrusive.ai/v1/chat/completions":                    false,
		"https://notintrusive.ai/v1/chat/completions":                 false,
		"https://api.intrusive.ai.example.com/v1/chat/completions":    false,
		"https://api.openai.com/v1/chat/completions":                  false,
		"https://private.example/v1/chat/completions?x=.intrusive.ai": false,
		"": false,
	} {
		if IsGateway(endpoint) != want {
			t.Errorf("IsGateway(%q) = %v", endpoint, !want)
		}
	}
}

// gatewayClient sends requests for profile's endpoint to server, whatever the
// endpoint's host, so a local server can stand in for the gateway.
func gatewayClient(t *testing.T, endpoint string, server *httptest.Server) *Client {
	t.Helper()
	client, err := New(context.Background(), profile(t, "openai-chat", endpoint), &secretResolver{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	transport := client.http.Transport.(*http.Transport)
	transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	transport.TLSClientConfig.ServerName = "example.com" // in the test server's certificate
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return client
}

func TestCampaignHeaderGoesOnlyToTheGateway(t *testing.T) {
	var headers []http.Header
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = append(headers, r.Header.Clone())
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{}")
	}))
	defer server.Close()
	request := nativeRequest("openai-chat-text-tools-v1")
	// The gateway's own rule for the id (iservice R7.2).
	wellFormed := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	for _, campaign := range []string{"campaign-0123456789abcdef0123456789abcdef", "qualification-0123456789abcdef0123456789abcdef"} {
		for _, endpoint := range []string{"https://api.east.us.intrusive.ai/v1", "https://api.west.us.intrusive.ai/v1", "https://apixyz.dev.intrusive.ai/v1"} {
			client := gatewayClient(t, endpoint, server)
			if err := client.SetCampaignID(campaign); err != nil {
				t.Fatal(err)
			}
			headers = nil
			if _, err := client.Generate(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			if len(headers) != 1 || len(headers[0].Values(CampaignHeader)) != 1 || headers[0].Get(CampaignHeader) != campaign || !wellFormed.MatchString(headers[0].Get(CampaignHeader)) {
				t.Fatalf("%s: campaign header %q", endpoint, headers)
			}
		}
	}
	// Other vendors may reject unknown headers, so they never receive it.
	for _, endpoint := range []string{"https://api.openai.com/v1", server.URL + "/v1"} {
		client := gatewayClient(t, endpoint, server)
		if err := client.SetCampaignID("campaign-1"); err != nil {
			t.Fatal(err)
		}
		headers = nil
		if _, err := client.Generate(context.Background(), request); err != nil {
			t.Fatal(err)
		}
		if len(headers) != 1 || headers[0].Get(CampaignHeader) != "" {
			t.Fatalf("%s: campaign header sent: %v", endpoint, headers)
		}
	}
}

func TestGatewayRequestWithoutCampaignIsRefusedBeforeDispatch(t *testing.T) {
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer server.Close()
	client := gatewayClient(t, "https://api.east.us.intrusive.ai/v1", server)
	resolver := client.resolver.(*secretResolver)
	_, err := client.Generate(context.Background(), nativeRequest("openai-chat-text-tools-v1"))
	d := Details(err)
	if !errors.Is(err, ErrRequest) || d == nil || d.Reason != "campaign_id_missing" || !strings.Contains(err.Error(), "campaign id") || calls != 0 || resolver.calls != 0 {
		t.Fatalf("calls=%d credential reads=%d: %v", calls, resolver.calls, err)
	}
	for _, invalid := range []string{"", "-leading", "has space", strings.Repeat("a", 129), "line\nbreak"} {
		if client.SetCampaignID(invalid) == nil {
			t.Fatalf("accepted campaign id %q", invalid)
		}
	}
}
