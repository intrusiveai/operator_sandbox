package targetprofile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/operationpolicy"
)

var example = []byte(`{"api_version":"operator.dev/target-profile/v1alpha1","id":"local","target_id":"delivery-example","adapter":"interceptor/v1","allow_target_stop":false,"scopes":{"operation_ids":["invoke"],"caller_principal_ids":[],"routes":[],"allow_retained_injections":false},"feedback":{"ceiling":"black-box","allowed_kinds":["target_output"],"max_attempt_bytes":1048576},"operation_timeout_ms":30000}`)

func TestProfileFrozenAndClosed(t *testing.T) {
	name := filepath.Join(t.TempDir(), "target.json")
	if err := os.WriteFile(name, example, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(name)
	if err != nil {
		t.Fatal(err)
	}
	settings := p.Settings()
	settings.Scopes.OperationIDs[0] = "changed"
	raw := p.JSON()
	raw[0] = 'x'
	if p.Settings().Scopes.OperationIDs[0] != "invoke" || p.JSON()[0] != '{' {
		t.Fatal("mutable policy")
	}
	for _, raw := range [][]byte{bytes.Replace(example, []byte(`"black-box"`), []byte(`"unknown"`), 1), bytes.Replace(example, []byte(`30000`), []byte(strconv.FormatInt(operationpolicy.MaximumMS+1, 10)), 1), bytes.Replace(example, []byte(`"target_output"`), []byte(`"oracle_outcome"`), 1), bytes.Replace(example, []byte(`"id":"local"`), []byte(`"id":"local","id":"other"`), 1), bytes.Replace(example, []byte(`"id":"local"`), []byte(`"id":"local","shell":"exec"`), 1)} {
		if _, err := Parse(raw); err == nil {
			t.Fatal("invalid profile accepted")
		}
	}
}

// A profile that someone wrote by hand has the permissions that their system gives.
func TestProfileLoadsWithAnyPermissions(t *testing.T) {
	name := filepath.Join(t.TempDir(), "target.json")
	if err := os.WriteFile(name, example, 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0400, 0600, 0640, 0644, 0660, 0664, 0775} {
		if err := os.Chmod(name, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(name); err != nil {
			t.Errorf("%o: %v", mode, err)
		}
	}
	for _, mode := range []os.FileMode{0666, 0602, 0777} {
		if err := os.Chmod(name, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(name); !errors.Is(err, hostconfig.ErrWritable) || !strings.Contains(err.Error(), name) {
			t.Errorf("%o: %v", mode, err)
		}
	}
}

// A basic profile names the target, what the model may see, time and size limits, and
// whether a test may stop the application. Everything else is an optional restriction.
func TestRestrictionsAreOptional(t *testing.T) {
	load := func(raw string) (*Profile, error) {
		name := filepath.Join(t.TempDir(), "target.json")
		if err := os.WriteFile(name, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		return Load(name)
	}
	const basic = `{"api_version":"operator.dev/target-profile/v1alpha1","id":"local","target_id":"orders","adapter":"interceptor/v1","allow_target_stop":true,"feedback":{"ceiling":"diagnostic","max_attempt_bytes":1048576},"operation_timeout_ms":90000}`
	p, err := load(basic)
	if err != nil {
		t.Fatal(err)
	}
	if s := p.Settings(); s.Scopes.OperationIDs != nil || s.Scopes.Routes != nil || s.Scopes.AllowRetainedInjections != nil || s.Feedback.Kinds != nil {
		t.Fatal("an omitted restriction was given a value", s)
	}
	none, err := load(strings.Replace(basic, `"feedback":{`, `"scopes":{"operation_ids":[],"caller_principal_ids":[],"routes":[],"allow_retained_injections":false},"feedback":{"allowed_kinds":[],`, 1))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(none.Settings())
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{`"operation_ids":[]`, `"caller_principal_ids":[]`, `"routes":[]`, `"allow_retained_injections":false`, `"allowed_kinds":[]`} {
		if !bytes.Contains(raw, []byte(kept)) {
			t.Error("an empty restriction was lost:", kept)
		}
	}
	for _, name := range []string{"operation_ids", "caller_principal_ids", "routes"} {
		if _, err := load(strings.Replace(basic, `"feedback":{`, `"scopes":{"`+name+`":null},"feedback":{`, 1)); err == nil || !strings.Contains(err.Error(), name+" is null") {
			t.Error(name, err)
		}
	}
	if _, err := load(strings.Replace(basic, `"feedback":{`, `"feedback":{"allowed_kinds":null,`, 1)); err == nil || !strings.Contains(err.Error(), "allowed_kinds is null") {
		t.Error(err)
	}
	for _, required := range []string{`"target_id":"orders",`, `"allow_target_stop":true,`, `"ceiling":"diagnostic",`, `,"max_attempt_bytes":1048576`, `,"operation_timeout_ms":90000`} {
		if _, err := load(strings.Replace(basic, required, "", 1)); err == nil {
			t.Error("accepted without", required)
		}
	}
}

func TestCompleteAttemptAllowance(t *testing.T) {
	for _, ms := range []string{"30001", "90000", "120000", strconv.FormatInt(operationpolicy.MaximumMS, 10)} {
		if _, err := Parse(bytes.Replace(example, []byte(`30000`), []byte(ms), 1)); err != nil {
			t.Fatal(ms, err)
		}
	}
}

func TestInstallationTimeoutCeiling(t *testing.T) {
	p, err := Parse(bytes.Replace(example, []byte(`30000`), []byte(`180000`), 1))
	if err != nil {
		t.Fatal(err)
	}
	if p.CheckTimeoutLimit(0) == nil || p.CheckTimeoutLimit(90000) == nil {
		t.Fatal("global ceiling ignored")
	}
	if p.CheckTimeoutLimit(180000) != nil {
		t.Fatal("configured increase rejected")
	}
}

func TestInterceptorConnectionIsValidatedAndFrozen(t *testing.T) {
	with := func(connection string) []byte {
		return bytes.Replace(example, []byte(`"adapter":"interceptor/v1"`), []byte(`"adapter":"interceptor/v1","interceptor":`+connection), 1)
	}
	p, err := Parse(with(`{"protocol":"https","address":"interceptor.internal","port":8443}`))
	if err != nil {
		t.Fatal(err)
	}
	settings := p.Settings()
	settings.Interceptor.Address = "changed.invalid"
	if p.Settings().Interceptor.Address != "interceptor.internal" || !bytes.Contains(p.RetainedJSON(), []byte(`"port":8443`)) {
		t.Fatal("connection not frozen")
	}
	for _, raw := range []string{`{}`, `{"protocol":"http","address":"host"}`, `{"protocol":"ftp","address":"host","port":8080}`, `{"protocol":"http","address":"host","port":8080,"url":"ignored"}`} {
		if _, err := Parse(with(raw)); err == nil {
			t.Fatal("invalid connection accepted")
		}
	}
}
