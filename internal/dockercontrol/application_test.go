//go:build linux || darwin

package dockercontrol

import (
	"context"
	"strings"
	"testing"
)

func TestApplicationImageIsOnlyInspected(t *testing.T) {
	digest := "sha256:" + strings.Repeat("b", 64)
	reply := `{"id": "sha256:` + strings.Repeat("a", 64) + `", "os": "linux", "architecture": "amd64", "config": {"Env": ["A=1"], "Cmd": null, "Entrypoint": ["/start"], "WorkingDir": "/app", "User": "app", "ExposedPorts": {"9000/tcp": {}, "8080/tcp": {}}, "Volumes": {"/data": {}}}}`
	missing := &commandFailure{category: "image reference is not available in the local Docker store", exit: 1}
	for _, published := range []bool{true, false} {
		asked := []string{}
		c := &Client{run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if strings.Join(args[:2], " ") != "image inspect" {
				t.Fatal("unexpected Docker action", args)
			}
			last := args[len(args)-1]
			if asked = append(asked, last); !published && strings.Contains(last, "@") {
				return nil, missing
			}
			return []byte(reply), nil
		}}
		v, err := c.InspectApplication(context.Background(), "unix:///docker.sock", "team/app:1.2@"+digest)
		if err != nil || v.Platform != "linux/amd64" || v.Folder != "/app" || v.User != "app" || v.Entrypoint[0] != "/start" || strings.Join(v.Ports, " ") != "8080/tcp 9000/tcp" || v.Volumes[0] != "/data" || v.Settings[0] != "A=1" {
			t.Fatal(v, err)
		}
		if published && len(asked) != 1 || !published && (len(asked) != 2 || asked[1] != digest) {
			t.Fatal(asked)
		}
	}
	c := &Client{run: func(context.Context, string, ...string) ([]byte, error) { return nil, missing }}
	if _, err := c.InspectApplication(context.Background(), "", "app@"+digest); err == nil || !strings.Contains(err.Error(), "does not download images") {
		t.Fatal(err)
	}
	c.run = func(context.Context, string, ...string) ([]byte, error) { t.Fatal("Docker was asked"); return nil, nil }
	for _, bad := range []string{"app", "app:latest", digest, "app@sha256:abc", "-app@" + digest, "app@" + digest + " x"} {
		if _, err := c.InspectApplication(context.Background(), "", bad); err == nil || !strings.Contains(err.Error(), "NAME@sha256:HASH") {
			t.Fatal(bad, err)
		}
	}
}
