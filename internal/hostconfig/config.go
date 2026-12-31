//go:build linux || darwin

// Package hostconfig reads administrator-owned installation settings. It never
// sources settings from campaigns, the current directory or Docker environment.
package hostconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/campaignlimits"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/dockercontrol"
	"github.com/intrusiveai/operator_sandbox/internal/operationpolicy"
)

const MaxBytes = 64 << 10
const DefaultOperationTimeoutMS int64 = 120000

// No attempt can outlive the supported campaign lifetime.
const MaximumOperationTimeoutMS int64 = operationpolicy.MaximumMS

const DefaultSpoolBytes int64 = 512 << 20
const DefaultEvidenceBytes int64 = 4 << 30
const DefaultJournalBytes int64 = 8 << 30
const DefaultSegmentBytes int64 = 16 << 20
const DefaultMinimumFreeBytes int64 = 256 << 20

var (
	ErrInvalid  = diagnostictext.New("invalid configuration: use only documented sections, fields and scalar types")
	ErrPrivate  = diagnostictext.New("configuration must be a private regular file owned by the service user or root")
	ErrFile     = diagnostictext.New("it must be a regular file within its size limit")
	ErrChanged  = diagnostictext.New("it changed while it was read; try again")
	ErrWritable = diagnostictext.New("every account on this machine can change it; take that permission away, for example with chmod o-w")
	ErrImage    = diagnostictext.New("engine.image must select a local Docker image name, repository digest or full image ID")
	ErrPath     = diagnostictext.New("configuration paths must be absolute and clean, without control characters")
	ErrSpool    = diagnostictext.New("spool.max_bytes must be a positive decimal integer no greater than 9007199254740991")
	ErrEvidence = diagnostictext.New("evidence.max_archive_bytes must be a positive decimal integer no greater than 9007199254740991")
)

type Paths struct{ ConfigFile, StateRoot, DockerEndpoint string }

// Defaults uses host facts resolved once by the installation/service caller.
func Defaults(goos, home string) (Paths, error) {
	switch goos {
	case "linux":
		return Paths{"/etc/operator/config.yaml", "/var/lib/operator", "unix:///var/run/docker.sock"}, nil
	case "darwin":
		if !absolute(home) {
			return Paths{}, ErrPath
		}
		base := filepath.Join(home, "Library", "Application Support", "Operator")
		return Paths{filepath.Join(base, "config", "config.yaml"), filepath.Join(base, "data"), "unix://" + filepath.Join(home, ".docker", "run", "docker.sock")}, nil
	default:
		return Paths{}, diagnostictext.New("unsupported Operator host OS")
	}
}

type Config struct {
	Sizes             contracts.SizeLimits `json:"size_limits"`
	OperationTimeouts map[string]int64     `json:"operation_timeouts_ms"`
	Journal           struct {
		MinimumFreeBytes int64 `json:"minimum_free_bytes"`
		MaxBytes         int64 `json:"max_bytes"`
		SegmentBytes     int64 `json:"segment_bytes"`
	} `json:"journal"`
	Limits campaignlimits.Host `json:"limits"`
	Model  struct {
		ProfileFile string `json:"profile_file"`
	} `json:"model"`
	Credentials struct {
		File string `json:"file"`
	} `json:"credentials"`
	Contract struct {
		Directory string `json:"directory"`
		Version   string `json:"version"`
		Digest    string `json:"digest"`
	} `json:"contract"`
	Target struct {
		MaxOperationTimeoutMS int64  `json:"max_operation_timeout_ms"`
		ProfileFile           string `json:"profile_file"`
	} `json:"target"`
	Engine struct {
		Image string `json:"image"`
	} `json:"engine"`
	Docker struct {
		Endpoint   string `json:"endpoint"`
		Executable string `json:"executable"`
	} `json:"docker"`
	// Interceptor is the local program that checks generated blueprints.
	Interceptor struct {
		Executable string `json:"executable"`
	} `json:"interceptor"`
	Console Console `json:"console"`
	State   struct {
		Root string `json:"root"`
	} `json:"state"`
	// Cache is accepted only for legacy configuration compatibility; it is unused.
	Cache struct {
		ReleaseDirectory string `json:"release_directory"`
	} `json:"cache"`
	Spool struct {
		MaxBytes int64 `json:"max_bytes"`
	} `json:"spool"`
	Evidence struct {
		MaxArchiveBytes int64 `json:"max_archive_bytes"`
	} `json:"evidence"`
}

type Loaded struct {
	Path   string `json:"source"`
	Digest string `json:"source_digest"`
	Config Config `json:"settings"`
}

func absolute(s string) bool {
	return len(s) <= 4096 && filepath.IsAbs(s) && filepath.Clean(s) == s && s != "/" && strings.IndexFunc(s, func(r rune) bool { return r < 32 || r == 127 }) < 0
}

func mapping(n *yaml.Node) (map[string]*yaml.Node, error) {
	if n.Kind != yaml.MappingNode || n.Tag != "!!map" || n.Anchor != "" {
		return nil, ErrInvalid
	}
	result := map[string]*yaml.Node{}
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || k.Anchor != "" || v.Anchor != "" || result[k.Value] != nil {
			return nil, ErrInvalid
		}
		result[k.Value] = v
	}
	return result, nil
}

var decimal = regexp.MustCompile(`^[1-9][0-9]*$`)

// Parse accepts a closed YAML map with one nested harness-limits map. Aliases, anchors, merge keys, multiple
// documents, coercions, unknown/duplicate fields and nulls are rejected. Errors do
// not include parser excerpts or unrecognized values.
func Parse(raw []byte, defaults Paths) (Config, error) {
	var c Config
	if len(raw) == 0 || len(raw) > MaxBytes || !utf8.Valid(raw) {
		return c, ErrInvalid
	}
	if !absolute(defaults.StateRoot) || campaign.ValidateDockerEndpoint(defaults.DockerEndpoint) != nil {
		return c, ErrPath
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	var doc, extra yaml.Node
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || !errors.Is(d.Decode(&extra), io.EOF) {
		return c, ErrInvalid
	}
	sections, err := mapping(doc.Content[0])
	if err != nil {
		return c, err
	}
	c.OperationTimeouts, err = operationpolicy.Resolve(nil)
	if err != nil {
		return Config{}, err
	}
	c.Sizes = operationpolicy.SizeDefaults()
	c.Target.MaxOperationTimeoutMS = DefaultOperationTimeoutMS
	c.State.Root = defaults.StateRoot
	c.Docker.Endpoint = defaults.DockerEndpoint
	c.Spool.MaxBytes = DefaultSpoolBytes
	c.Evidence.MaxArchiveBytes = DefaultEvidenceBytes
	c.Journal.MaxBytes, c.Journal.SegmentBytes = DefaultJournalBytes, DefaultSegmentBytes
	c.Journal.MinimumFreeBytes = DefaultMinimumFreeBytes
	c.Limits, err = campaignlimits.ParseHost([]byte(`{}`))
	if err != nil {
		return Config{}, err
	}
	fields := map[string]map[string]*string{
		"model":       {"profile_file": &c.Model.ProfileFile},
		"credentials": {"file": &c.Credentials.File},
		"contract":    {"directory": &c.Contract.Directory, "version": &c.Contract.Version, "digest": &c.Contract.Digest},
		"target":      {"profile_file": &c.Target.ProfileFile},
		"engine":      {"image": &c.Engine.Image},
		"docker":      {"endpoint": &c.Docker.Endpoint, "executable": &c.Docker.Executable},
		"interceptor": {"executable": &c.Interceptor.Executable},
		"console":     {"url": &c.Console.URL, "authentication": &c.Console.Authentication, "credential_id": &c.Console.CredentialID, "api_key_env": &c.Console.APIKeyEnvironment},
		"state":       {"root": &c.State.Root},
		"cache":       {"release_directory": &c.Cache.ReleaseDirectory},
	}
	for section, node := range sections {
		if section == "size_limits" || section == "operation_timeouts_ms" {
			values, e := mapping(node)
			if e != nil {
				return Config{}, ErrInvalid
			}
			overrides := map[string]int64{}
			for name, value := range values {
				if value.Kind != yaml.ScalarNode || value.Tag != "!!int" || !decimal.MatchString(value.Value) {
					return Config{}, ErrInvalid
				}
				n, e := strconv.ParseInt(value.Value, 10, 64)
				if e != nil {
					return Config{}, ErrInvalid
				}
				overrides[name] = n
			}
			if section == "size_limits" {
				c.Sizes, e = operationpolicy.ResolveSizes(overrides)
			} else {
				c.OperationTimeouts, e = operationpolicy.Resolve(overrides)
			}
			if e != nil {
				return Config{}, e
			}
			continue
		}
		if section == "limits" {
			raw, e := limitsJSON(node, true)
			if e != nil {
				return Config{}, e
			}
			c.Limits, e = campaignlimits.ParseHost(raw)
			if e != nil {
				return Config{}, e
			}
			continue
		}
		allowed, ok := fields[section]
		if !ok && section != "spool" && section != "evidence" && section != "journal" {
			return Config{}, ErrInvalid
		}
		values, err := mapping(node)
		if err != nil {
			return Config{}, err
		}
		for name, value := range values {
			if value.Kind != yaml.ScalarNode || value.Anchor != "" {
				return Config{}, ErrInvalid
			}
			if section == "target" && name == "max_operation_timeout_ms" {
				if value.Tag != "!!int" || !decimal.MatchString(value.Value) {
					return Config{}, ErrInvalid
				}
				n, err := strconv.ParseInt(value.Value, 10, 64)
				if err != nil || n > MaximumOperationTimeoutMS {
					return Config{}, ErrInvalid
				}
				c.Target.MaxOperationTimeoutMS = n
				continue
			}
			if section == "spool" || section == "evidence" || section == "journal" {
				key, dst, invalid := "max_bytes", &c.Spool.MaxBytes, ErrSpool
				if section == "evidence" {
					key, dst, invalid = "max_archive_bytes", &c.Evidence.MaxArchiveBytes, ErrEvidence
				}
				if section == "journal" {
					key, dst, invalid = "max_bytes", &c.Journal.MaxBytes, ErrInvalid
					if name == "minimum_free_bytes" {
						key, dst = "minimum_free_bytes", &c.Journal.MinimumFreeBytes
					}
					if name == "segment_bytes" {
						key, dst = "segment_bytes", &c.Journal.SegmentBytes
					}
				}
				if name != key || value.Tag != "!!int" || !decimal.MatchString(value.Value) {
					return Config{}, invalid
				}
				n, err := strconv.ParseInt(value.Value, 10, 64)
				if err != nil || n > contracts.MaxSafeInteger {
					return Config{}, invalid
				}
				*dst = n
				continue
			}
			dst, ok := allowed[name]
			if !ok || value.Tag != "!!str" || value.Value == "" {
				return Config{}, ErrInvalid
			}
			*dst = value.Value
		}
	}
	if c.Console, err = c.Console.complete(); err != nil {
		return Config{}, err
	}
	if c.Journal.SegmentBytes < campaign.MaxEventBytes || c.Journal.SegmentBytes > 64<<20 || c.Journal.MaxBytes < c.Journal.SegmentBytes {
		return Config{}, ErrInvalid
	}
	if dockercontrol.ValidateImageSelector(c.Engine.Image) != nil {
		return Config{}, ErrImage
	}
	if c.Contract.Directory != "" || c.Contract.Version != "" || c.Contract.Digest != "" {
		if !absolute(c.Contract.Directory) || !regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`).MatchString(c.Contract.Version) || !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(c.Contract.Digest) {
			return Config{}, diagnostictext.New("contract requires an absolute directory, release version and independently installed SHA-256 digest")
		}
	}
	if campaign.ValidateDockerEndpoint(c.Docker.Endpoint) != nil {
		return Config{}, diagnostictext.New("docker.endpoint must be a canonical local unix:/// socket")
	}
	if !absolute(c.State.Root) || (c.Docker.Executable != "" && !absolute(c.Docker.Executable)) || (c.Interceptor.Executable != "" && !absolute(c.Interceptor.Executable)) {
		return Config{}, ErrPath
	}
	if (c.Target.ProfileFile != "" && !absolute(c.Target.ProfileFile)) || (c.Credentials.File != "" && !absolute(c.Credentials.File)) || (c.Model.ProfileFile != "" && !absolute(c.Model.ProfileFile)) {
		return Config{}, ErrPath
	}
	return c, nil
}

// Preserve strict YAML integer handling before the shared JSON-safe validator.
func limitsJSON(node *yaml.Node, allowHarness bool) ([]byte, error) {
	values, err := mapping(node)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for key, value := range values {
		if key == "harness" && allowHarness {
			raw, err := limitsJSON(value, false)
			if err != nil {
				return nil, err
			}
			out[key] = json.RawMessage(raw)
			continue
		}
		if value.Kind != yaml.ScalarNode || value.Tag != "!!int" || value.Anchor != "" || (value.Value != "0" && !decimal.MatchString(value.Value)) {
			return nil, ErrInvalid
		}
		n, err := strconv.ParseInt(value.Value, 10, 64)
		if err != nil || n > contracts.MaxSafeInteger {
			return nil, ErrInvalid
		}
		out[key] = n
	}
	return json.Marshal(out)
}

func privateFile(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && st.Nlink == 1 && (st.Uid == 0 || st.Uid == uint32(os.Geteuid()))
}

// Load reads one absolute explicit host path without following its final link.
// os.ErrNotExist is preserved; malformed/unreadable files are not absence.
// Loading creates no directories and contacts neither Docker nor the network.
func Load(name string, defaults Paths) (Loaded, error) {
	raw, err := ReadPrivate(name, MaxBytes)
	if err != nil {
		return Loaded{}, err
	}
	c, err := Parse(raw, defaults)
	if err != nil {
		return Loaded{}, err
	}
	return Loaded{name, contracts.RawDigest(raw), c}, nil
}

// ReadPrivate captures an administrator-owned bounded file using the same
// ownership, no-follow and stability checks as installation configuration.
func ReadPrivate(name string, maximum int64) ([]byte, error) {
	if !absolute(name) {
		return nil, ErrPath
	}
	return readStable(name, maximum, func(info os.FileInfo) error {
		if !privateFile(info) || info.Size() > maximum {
			return ErrPrivate
		}
		return nil
	})
}

// ReadShared captures a bounded file that holds no secrets. Its owner and permissions do
// not matter, unless they let every account change it.
func ReadShared(name string, maximum int64) ([]byte, error) {
	if !absolute(name) {
		return nil, ErrPath
	}
	file, err := filepath.EvalSymlinks(name)
	if err != nil {
		return nil, err
	}
	return readStable(file, maximum, func(info os.FileInfo) error {
		if !info.Mode().IsRegular() || info.Size() > maximum {
			return fmt.Errorf("%s: %w", name, ErrFile)
		}
		return CheckWritable(name, info)
	})
}

// CheckWritable refuses a file or directory that every account on the machine can change.
func CheckWritable(name string, info os.FileInfo) error {
	if info.Mode().Perm()&0002 != 0 {
		return fmt.Errorf("%s: %w", name, ErrWritable)
	}
	return nil
}

// readStable reads a file that is accepted before and after, and does not change meanwhile.
func readStable(name string, maximum int64, accept func(os.FileInfo) error) ([]byte, error) {
	if maximum < 1 || maximum > 1<<20 {
		return nil, ErrInvalid
	}
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if err = accept(info); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if err = accept(before); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maximum+1))
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || accept(after) != nil || !os.SameFile(info, after) || before.Size() != after.Size() || after.Size() != int64(len(raw)) || !before.ModTime().Equal(after.ModTime()) || int64(len(raw)) > maximum {
		return nil, fmt.Errorf("%s: %w", name, ErrChanged)
	}
	return raw, nil
}
