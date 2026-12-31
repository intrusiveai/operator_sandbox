//go:build linux || darwin

package hostconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

const minimal = "engine:\n  image: intrusive/attack_harness:dev\n"

func TestTargetProfileIsAnExplicitHostPath(t *testing.T) {
	c, err := Parse([]byte(minimal+"target:\n  profile_file: /etc/operator/target.json\n"), linuxDefaults(t))
	if err != nil || c.Target.ProfileFile != "/etc/operator/target.json" {
		t.Fatal(c, err)
	}
	for _, path := range []string{"relative.json", "~/target.json", "/etc/operator/../target.json"} {
		if _, err = Parse([]byte(minimal+"target:\n  profile_file: "+path+"\n"), linuxDefaults(t)); err == nil {
			t.Fatal("nonabsolute target profile accepted")
		}
	}
}

func linuxDefaults(t *testing.T) Paths {
	t.Helper()
	p, err := Defaults("linux", "")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaultsAndEffectiveSettings(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			p, err := Defaults(goos, "/Users/test")
			if err != nil {
				t.Fatal(err)
			}
			c, err := Parse([]byte(minimal), p)
			if err != nil {
				t.Fatal(err)
			}
			if c.State.Root != p.StateRoot || c.Docker.Endpoint != p.DockerEndpoint || c.Spool.MaxBytes != 536870912 || c.Evidence.MaxArchiveBytes != 4294967296 || c.Cache.ReleaseDirectory != "" || c.Docker.Executable != "" {
				t.Fatal(c)
			}
			if goos == "darwin" && (p.ConfigFile != "/Users/test/Library/Application Support/Operator/config/config.yaml" || p.DockerEndpoint != "unix:///Users/test/.docker/run/docker.sock") {
				t.Fatal(p)
			}
		})
	}
	if _, err := Defaults("windows", ""); err == nil {
		t.Fatal("unsupported OS accepted")
	}
	if _, err := Defaults("darwin", "relative"); err == nil {
		t.Fatal("relative home accepted")
	}
	raw := minimal + "docker:\n  endpoint: unix:///run/user/1000/docker.sock\n  executable: /opt/docker/bin/docker\ninterceptor:\n  executable: /opt/interceptor\nstate:\n  root: /srv/operator\nspool:\n  max_bytes: 9007199254740991\n"
	c, err := Parse([]byte(raw), linuxDefaults(t))
	if err != nil || c.Cache.ReleaseDirectory != "" || c.Spool.MaxBytes != contracts.MaxSafeInteger || c.Docker.Executable != "/opt/docker/bin/docker" || c.Interceptor.Executable != "/opt/interceptor" || c.Docker.Endpoint != "unix:///run/user/1000/docker.sock" {
		t.Fatal(c, err)
	}
	c, err = Parse([]byte(raw+"cache:\n  release_directory: /srv/approvals\n"), linuxDefaults(t))
	if err != nil || c.Cache.ReleaseDirectory != "/srv/approvals" {
		t.Fatal(c, err)
	}
}

func TestRejectAmbiguousOrUnsupportedConfiguration(t *testing.T) {
	cases := map[string]string{
		"empty": "", "missing image": "engine: {}", "null image": "engine: {image: null}",
		"boolean image": "engine: {image: true}", "number image": "engine: {image: 1}",
		"empty image": "engine: {image: ''}", "sequence": "[engine, image]",
		"duplicate section": minimal + minimal, "duplicate field": "engine: {image: first, image: second}",
		"unknown section": minimal + "secrets: {}", "unknown field": minimal + "docker: {context: default}",
		"release override": minimal + "cache: {release_url: 'https://evil.test'}",
		"alias":            "engine: &e {image: test}\ndocker: *e", "scalar anchor": "engine: {image: &i test}",
		"merge": "engine: {<<: {image: test}}", "custom tag": "engine: {image: !custom test}",
		"multiple documents": minimal + "---\n" + minimal, "empty trailing document": minimal + "---\n",
		"invalid yaml": "engine: [", "bad utf8": minimal + "#\xff",
		"oversize":             minimal + "#" + strings.Repeat("x", MaxBytes),
		"remote docker":        minimal + "docker: {endpoint: 'tcp://localhost:2375'}",
		"docker query":         minimal + "docker: {endpoint: 'unix:///run/docker.sock?x=y'}",
		"relative interceptor": minimal + "interceptor: {executable: interceptor}",
		"relative executable":  minimal + "docker: {executable: docker}",
		"relative state":       minimal + "state: {root: ./data}", "tilde": minimal + "state: {root: ~/data}",
		"unclean path": minimal + "state: {root: /srv/../data}", "root": minimal + "state: {root: /}",
		"path tab":          minimal + "state: {root: \"/srv/\\tdata\"}",
		"url image":         "engine: {image: 'https://registry.test/image'}",
		"image credentials": "engine: {image: 'user:password@registry.test/image'}",
		"bad digest":        "engine: {image: 'image@sha256:1234'}",
	}
	for _, n := range []string{"0", "-1", "1.5", "0x200", "010", "1_000", "+10", "'512'", "9007199254740992", "999999999999999999999999999999"} {
		cases["spool "+n] = minimal + "spool: {max_bytes: " + n + "}"
		cases["evidence "+n] = minimal + "evidence: {max_archive_bytes: " + n + "}"
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if c, err := Parse([]byte(raw), linuxDefaults(t)); err == nil {
				t.Fatalf("accepted: %+v", c)
			}
		})
	}
	_, err := Parse([]byte("engine: {unknown-super-secret-value: [password]}"), linuxDefaults(t))
	if err == nil || strings.Contains(err.Error(), "password") || strings.Contains(err.Error(), "super-secret") {
		t.Fatal(err)
	}
}

func TestEvidenceCapacityConfiguration(t *testing.T) {
	for _, n := range []string{"1", "4294967296", "9007199254740991"} {
		c, err := Parse([]byte(minimal+"evidence: {max_archive_bytes: "+n+"}"), linuxDefaults(t))
		if err != nil || fmt.Sprint(c.Evidence.MaxArchiveBytes) != n {
			t.Fatal(c, err)
		}
	}
	for _, section := range []string{"evidence: {max_archive_bytes: null}", "evidence: {other: 123}", "evidence: {max_archive_bytes: true}", "evidence: {max_archive_bytes: 1, max_archive_bytes: 2}"} {
		if _, err := Parse([]byte(minimal+section), linuxDefaults(t)); err == nil {
			t.Fatal("accepted", section)
		}
	}
}

func TestLiteralStringsAndLocalSelectors(t *testing.T) {
	for _, image := range []string{"registry.test:5000/attack_harness:dev", "sha256:" + strings.Repeat("a", 64), "repo/image@sha256:" + strings.Repeat("a", 64)} {
		c, err := Parse([]byte("engine: {image: '"+image+"'}\nstate: {root: '/srv/$USER/operator'}\n"), linuxDefaults(t))
		if err != nil || c.Engine.Image != image || c.State.Root != "/srv/$USER/operator" {
			t.Fatal(c, err)
		}
	}
}

func TestPrivateBoundedFileLoading(t *testing.T) {
	p := linuxDefaults(t)
	dir := t.TempDir()
	name := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(name, []byte(minimal), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(name, p)
	if err != nil || loaded.Path != name || loaded.Digest != contracts.RawDigest([]byte(minimal)) {
		t.Fatal(loaded, err)
	}
	if _, err = Load(filepath.Join(dir, "missing"), p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err = Load("relative.yaml", p); !errors.Is(err, ErrPath) {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err = os.Symlink(name, link); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(link, p); !errors.Is(err, ErrPrivate) {
		t.Fatal(err)
	}
	if err = os.Link(name, filepath.Join(dir, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(name, p); !errors.Is(err, ErrPrivate) {
		t.Fatal(err)
	}
	public := filepath.Join(dir, "public.yaml")
	if err = os.WriteFile(public, []byte(minimal), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(public, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(public, p); !errors.Is(err, ErrPrivate) {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err = syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(fifo, p); !errors.Is(err, ErrPrivate) {
		t.Fatal(err)
	}
	if _, err = Load(dir, p); !errors.Is(err, ErrPrivate) {
		t.Fatal(err)
	}
}

func TestSharedFileLoading(t *testing.T) {
	dir := t.TempDir()
	name, link, fifo := filepath.Join(dir, "file"), filepath.Join(dir, "link"), filepath.Join(dir, "fifo")
	if err := errors.Join(os.WriteFile(name, []byte("text"), 0644), os.Symlink("file", link), os.Link(name, filepath.Join(dir, "hardlink")), syscall.Mkfifo(fifo, 0600)); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{name, link} {
		if raw, err := ReadShared(file, 4); err != nil || string(raw) != "text" {
			t.Fatal(file, raw, err)
		}
	}
	for file, want := range map[string]error{dir: ErrFile, fifo: ErrFile, "relative": ErrPath, filepath.Join(dir, "missing"): os.ErrNotExist} {
		if _, err := ReadShared(file, 4); !errors.Is(err, want) {
			t.Error(file, err)
		}
	}
	if _, err := ReadShared(name, 3); !errors.Is(err, ErrFile) {
		t.Error("oversize", err)
	}
	if err := os.Chmod(name, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadShared(link, 4); !errors.Is(err, ErrWritable) {
		t.Error("a link hid the permissions", err)
	}
}

func TestInstalledContractPinIsComplete(t *testing.T) {
	valid := "contract:\n  directory: /opt/operator/contracts\n  version: '0.1.0'\n  digest: 'sha256:" + strings.Repeat("a", 64) + "'\n"
	if _, err := Parse([]byte(minimal+valid), linuxDefaults(t)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"contract: {directory: /opt/contracts}",
		strings.Replace(valid, "0.1.0", "01.0.0", 1),
		strings.Replace(valid, "/opt/operator/contracts", "relative", 1),
		strings.Replace(valid, "sha256:", "sha512:", 1),
		"contract: {version: '0.1.0'}",
	} {
		if _, err := Parse([]byte(minimal+bad), linuxDefaults(t)); err == nil {
			t.Fatal("accepted invalid pin", bad)
		}
	}
}

func TestJournalConfigurationBounds(t *testing.T) {
	c, err := Parse([]byte(minimal), linuxDefaults(t))
	if err != nil || c.Journal.MaxBytes != 8<<30 || c.Journal.SegmentBytes != 16<<20 || c.Journal.MinimumFreeBytes != 256<<20 {
		t.Fatal(c, err)
	}
	c, err = Parse([]byte(minimal+"journal: {max_bytes: 9007199254740991, segment_bytes: 262144}\n"), linuxDefaults(t))
	if err != nil || c.Journal.MaxBytes != contracts.MaxSafeInteger || c.Journal.SegmentBytes != 262144 {
		t.Fatal(c, err)
	}
	for _, raw := range []string{
		"{max_bytes: 9007199254740992}", "{max_bytes: 0}", "{max_bytes: 1000}",
		"{segment_bytes: 262143}", "{segment_bytes: 67108865}", "{max_bytes: '8589934592'}",
		"{minimum_free_bytes: 0}", "{minimum_free_bytes: 9007199254740992}", "{segment_bytes: 1.5}", "{unexpected: 10}", "{max_bytes: null}",
	} {
		if _, err := Parse([]byte(minimal+"journal: "+raw+"\n"), linuxDefaults(t)); err == nil {
			t.Fatal("accepted journal", raw)
		}
	}
}

func TestGlobalOperationTimeoutCeiling(t *testing.T) {
	defaults, _ := Defaults("linux", "")
	for _, ms := range []string{"1", "90000", "120000", "3600000"} {
		c, err := Parse([]byte(minimal+"target:\n  max_operation_timeout_ms: "+ms+"\n"), defaults)
		if err != nil || fmt.Sprint(c.Target.MaxOperationTimeoutMS) != ms {
			t.Fatal(ms, c, err)
		}
	}
	for _, ms := range []string{"0", "-1", "3600001", "1.5", "\"90000\""} {
		if _, err := Parse([]byte(minimal+"target:\n  max_operation_timeout_ms: "+ms+"\n"), defaults); err == nil {
			t.Fatal("invalid ceiling", ms)
		}
	}
}

func TestOperatingPolicies(t *testing.T) {
	for _, bad := range []string{
		"operation_timeouts_ms:\n  engine.attempt_execute: 0\n",
		"operation_timeouts_ms:\n  engine.unknown: 1000\n",
		"operation_timeouts_ms:\n  engine.finish: 3600001\n",
		"size_limits:\n  direct_input_bytes: 1048577\n",
		"size_limits:\n  artifact_part_bytes: 0\n",
		"size_limits:\n  unknown: 5\n",
	} {
		if _, err := Parse([]byte(minimal+bad), Paths{StateRoot: "/tmp/operator", DockerEndpoint: "unix:///var/run/docker.sock"}); err == nil {
			t.Fatal("accepted invalid policy", bad)
		}
	}
	c, err := Parse([]byte(minimal+"operation_timeouts_ms:\n  engine.finish: 75000\nsize_limits:\n  direct_input_bytes: 65536\n  artifact_part_bytes: 524288\n"), Paths{StateRoot: "/tmp/operator", DockerEndpoint: "unix:///var/run/docker.sock"})
	if err != nil || c.OperationTimeouts["engine.finish"] != 75000 || c.OperationTimeouts["engine.attempt_execute"] != 120000 || c.Sizes.DirectInput != 65536 || c.Sizes.ArtifactPart != 524288 {
		t.Fatal(c, err)
	}
}
