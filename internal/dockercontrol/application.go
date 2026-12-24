//go:build linux || darwin

package dockercontrol

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
)

// The same form that a blueprint accepts for application.image.
var applicationReference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}$`)

const applicationFormat = `{"id":{{json .Id}},"os":{{json .Os}},"architecture":{{json .Architecture}},"config":{{json .Config}}}`

// InspectApplication reads the settings of a customer's image from the local Docker
// store. It never pulls or runs an image. The hash after the name is a published
// digest or a local image ID.
func (c *Client) InspectApplication(ctx context.Context, endpoint, reference string) (modes.Image, error) {
	if len(reference) > 512 || !applicationReference.MatchString(reference) {
		return modes.Image{}, diagnostictext.New("the image must have the form NAME@sha256:HASH, where HASH is a published digest or a local image ID")
	}
	name, digest, _ := strings.Cut(reference, "@")
	raw, err := c.run(ctx, endpoint, "image", "inspect", "--format", applicationFormat, "--", reference)
	if isMissingImage(err) { // The hash may be the ID of an image that was never published.
		raw, err = c.run(ctx, endpoint, "image", "inspect", "--format", applicationFormat, "--", digest)
	}
	if isMissingImage(err) {
		return modes.Image{}, diagnostictext.New(fmt.Sprintf("the image %s is not in the local Docker store. Build or pull it first; Operator does not download images.", name+"@"+digest))
	}
	if err != nil {
		return modes.Image{}, dockerFailure(ctx, "application image inspection", ErrImage, err)
	}
	var v struct {
		ID, OS, Architecture string
		Config               struct {
			Env, Cmd, Entrypoint  []string
			WorkingDir, User      string
			ExposedPorts, Volumes map[string]any
			Healthcheck           struct{ Test []string }
		}
	}
	if json.Unmarshal(raw, &v) != nil || !imageDigest.MatchString(v.ID) || v.OS == "" || v.Architecture == "" {
		return modes.Image{}, ErrImageIdentity
	}
	list := func(values []string) []string { return append([]string{}, values...) }
	return modes.Image{Platform: v.OS + "/" + v.Architecture, Folder: v.Config.WorkingDir, User: v.Config.User,
		Entrypoint: list(v.Config.Entrypoint), Command: list(v.Config.Cmd), HealthCheck: list(v.Config.Healthcheck.Test), Settings: list(v.Config.Env),
		Ports: list(slices.Sorted(maps.Keys(v.Config.ExposedPorts))), Volumes: list(slices.Sorted(maps.Keys(v.Config.Volumes)))}, nil
}
