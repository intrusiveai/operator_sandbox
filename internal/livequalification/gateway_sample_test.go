//go:build linux || darwin

package livequalification_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/gatewayrelease"
	"github.com/intrusiveai/operator_sandbox/internal/livequalification"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
)

// The gateway's release checks send the published gateway sample as if a
// Sandbox had, so it must be the body `qualify --live` puts on the wire. The
// test server stands in for the gateway: only its address and certificate
// differ from the gateway's documented profile, and neither is in the body.
// The campaign-id header that only the gateway gets is tested with the client.
func TestPublishedGatewaySampleIsTheBodyTheProbeSends(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, raw)
		mu.Unlock()
		http.Error(w, `{"error":{"message":"the test stops after the first request"}}`, http.StatusServiceUnavailable)
	}))
	defer server.Close()
	gateway, err := gatewayrelease.Profile()
	if err != nil {
		t.Fatal(err)
	}
	s := gateway.Settings()
	s.Endpoint = server.URL + "/v1/chat/completions"
	s.CACertificatesPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := modelprovider.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(s.APIKeyEnvironment, "test-key")
	if err = livequalification.ProbeProvider(context.Background(), profile); err == nil {
		t.Fatal("the probe went on after its request was refused")
	}
	sample, err := gatewayrelease.Sample()
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("the probe sent %d requests before stopping", len(bodies))
	}
	if !bytes.Equal(bodies[0], sample) {
		t.Fatalf("the probe sent\n%s\nbut the published sample is\n%s", bodies[0], sample)
	}
}
