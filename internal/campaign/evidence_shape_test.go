//go:build linux || darwin

package campaign

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

// fill gives every field a value, so that no part of a record is left out when saved.
func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			v.Set(reflect.ValueOf(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))
			return
		}
		for i := range v.NumField() {
			fill(v.Field(i))
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0))
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(7)
	case reflect.Uint64:
		v.SetUint(7)
	default:
		panic("fill needs a case for " + v.Type().String())
	}
}

// Whatever Operator saves about an archive, its strict reader must accept again.
func TestSavedEvidenceCanBeReadBack(t *testing.T) {
	var saved, read NativeEvidence
	fill(reflect.ValueOf(&saved).Elem())
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err = interceptor.DecodeTypedBody(raw, &read, MaxContentBytes); err != nil || !reflect.DeepEqual(saved, read) {
		t.Fatalf("%v\n%s", err, raw)
	}
	for name, changed := range map[string][]byte{
		"a field of a handshake is missing": bytes.Replace(raw, []byte(`"role":"x",`), nil, 1),
		"an unknown field in a handshake":   bytes.Replace(raw, []byte(`"role":"x",`), []byte(`"role":"x","other":1,`), 1),
	} {
		if bytes.Equal(changed, raw) || interceptor.DecodeTypedBody(changed, &read, MaxContentBytes) == nil {
			t.Error("accepted although", name)
		}
	}
}
