package capabilities

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/contractcheck"
)

func encryptionFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../schemas/fixtures/encryption-levels/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Both exports come from Interceptor's own CLI and tests at the approved
// source, so they carry its real field order, omissions and digest.
func TestInterceptorContractEncryptionCapabilities(t *testing.T) {
	d, err := contractcheck.Load("../interceptor/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ordinary-export.json", "pqc-reference-export.json"} {
		t.Run(name, func(t *testing.T) {
			raw := encryptionFixture(t, name)
			if err := d.Validate("#/components/schemas/adaptive.CapabilityManifest", raw); err != nil {
				t.Fatal(err)
			}
			if _, err := FromNative(catalogForTest(t), raw, "encryption-check"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEncryptionMetadataRejections(t *testing.T) {
	service := func(m map[string]any, id string) map[string]any { return discoveryService(m, id) }
	changes := map[string]func(map[string]any){
		"unknown service kind":     func(m map[string]any) { service(m, "mysql")["kind"] = "oracle" },
		"unknown transport":        func(m map[string]any) { service(m, "mysql")["transports"] = []string{"amqp"} },
		"unknown role":             func(m map[string]any) { service(m, "mysql")["role"] = "observer" },
		"transport role elsewhere": func(m map[string]any) { service(m, "mysql")["role"] = "transport" },
		"unknown feedback kind": func(m map[string]any) {
			f := m["feedback"].(map[string]any)
			f["kinds"] = append(f["kinds"].([]any), "packet_capture")
		},
		"unknown operation": func(m map[string]any) { m["cross_vm_operations"] = []string{"connection.intercept"} },
		"undefined level": func(m map[string]any) {
			service(m, "mysql")["encryption"].(map[string]any)["levels"] = []string{"ssl3"}
		},
		"default not listed": func(m map[string]any) { service(m, "mysql")["encryption"].(map[string]any)["default"] = "missing" },
		"unknown class": func(m map[string]any) {
			m["network"].(map[string]any)["transport"].(map[string]any)["key_exchanges"].([]any)[0].(map[string]any)["class"] = "quantum"
		},
		"unknown behavior": func(m map[string]any) {
			m["network"].(map[string]any)["transport"].(map[string]any)["levels"].([]any)[0].(map[string]any)["behavior"] = "downgrade"
		},
		"listener shares a service ID": func(m map[string]any) { m["listeners"].([]any)[0].(map[string]any)["id"] = "mysql" },
		"unknown field":                func(m map[string]any) { m["listeners"].([]any)[0].(map[string]any)["address"] = "127.0.0.1:1" },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			var m map[string]any
			if err := json.Unmarshal(encryptionFixture(t, "pqc-reference-export.json"), &m); err != nil {
				t.Fatal(err)
			}
			change(m)
			if _, _, err := verifyNative(resign(t, marshal(t, m))); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	var unchanged map[string]any
	if err := json.Unmarshal(encryptionFixture(t, "pqc-reference-export.json"), &unchanged); err != nil {
		t.Fatal(err)
	}
	if _, _, err := verifyNative(resign(t, marshal(t, unchanged))); err != nil {
		t.Fatal("control rejected:", err)
	}
}
