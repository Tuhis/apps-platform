package worker

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Config comes from the VM's NixOS config (nixos/modules/worker.nix). Nothing
// in it can be changed by a request.
type Config struct {
	Listen     string // the publisher's API, mTLS
	CertFile   string
	KeyFile    string
	CAFile     string
	ClientName string // the one DNS name a client certificate must carry
	SecretKeys string // a directory with the private keys that open apps' secrets

	Metrics string // plain HTTP, for Prometheus

	Domain       string // apps are <name>.<Domain>
	AppData      string // XFS with project quotas: apps' data, secrets and state
	Scratch      string // a disk that may be lost: uploads and builds in progress
	DockerSocket string
	CaddySocket  string
	CaddyConfig  string // what Caddy starts from, kept in step with what it runs
	CaddyBusyLog string // what it writes about requests over MaxRequests
	OutputCounts string // where cmd/runsc-output counts the lines it leaves out
	ResolvConf   string // mounted in every container, see containers.nix
	Runtime      string
	Cgroups      string // where the kernel shows them, /sys/fs/cgroup
	// Which build of the runtime that is. An app that was started with another
	// one is started again.
	RuntimeVersion string
	BuilderImage   string // a tag that is already loaded
	Toolchain      Toolchain

	FirstPort int
	LastPort  int

	StartTimeout  Duration
	LookEvery     Duration // at what apps use
	SettleEvery   Duration // what failed is tried again, and the trash emptied
	BuildTimeout  Duration
	TrashFor      Duration
	KeepVersions  int
	MaxUpload     int64
	MaxImage      int64
	BuildDisk     int64
	BuildMemory   int64
	SystemMemory  int64 // kept from apps and builds
	Promise       int64 // memory that each app can count on
	BuildCPUs     float64
	MaxLog        int64
	MaxSecret     int64
	MaxRequests   int // of one app, at a time
	DefaultLimits Limits
	MaxLimits     Limits
	DefaultOwner  OwnerLimits
	MaxOwner      OwnerLimits
	AppImages     int64 // of all versions of one app
	AppSpeed      DiskSpeed
	BuildSpeed    DiskSpeed
}

// Toolchain is an image that builds find ready to use (toolchain.go).
type Toolchain struct {
	Name    string   `json:"name"`    // what Dockerfiles call it. "": there is none
	Source  string   `json:"source"`  // a .tar.gz with the Dockerfile that makes it
	Refresh Duration `json:"refresh"` // how old it may get
}

// Limits of one app. The publisher may ask for others than the default, never
// for more than the maximum.
type Limits struct {
	MemoryMB int64 `json:"memory_mb"`
	MilliCPU int64 `json:"milli_cpu"`
	DataMB   int64 `json:"data_mb"`
}

// OwnerLimits are for all apps of one person together.
type OwnerLimits struct {
	MemoryMB int64 `json:"memory_mb"`
	DiskMB   int64 `json:"disk_mb"`
}

func (l OwnerLimits) orDefault(d OwnerLimits) OwnerLimits {
	if l.MemoryMB == 0 {
		l.MemoryMB = d.MemoryMB
	}
	if l.DiskMB == 0 {
		l.DiskMB = d.DiskMB
	}
	return l
}

func (l OwnerLimits) within(max OwnerLimits) error {
	if l.MemoryMB < 128 || l.MemoryMB > max.MemoryMB || l.DiskMB < 1 || l.DiskMB > max.DiskMB {
		return fmt.Errorf("a person's limits are out of range (at most %d MB memory, %d MB disk)", max.MemoryMB, max.DiskMB)
	}
	return nil
}

type Duration struct{ time.Duration }

func (d *Duration) UnmarshalText(b []byte) (err error) {
	d.Duration, err = time.ParseDuration(string(b))
	return err
}

func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

func LoadConfig(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := &Config{}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func (l Limits) orDefault(d Limits) Limits {
	if l.MemoryMB == 0 {
		l.MemoryMB = d.MemoryMB
	}
	if l.MilliCPU == 0 {
		l.MilliCPU = d.MilliCPU
	}
	if l.DataMB == 0 {
		l.DataMB = d.DataMB
	}
	return l
}

func (l Limits) within(max Limits) error {
	// gVisor's own share comes out of the memory limit: about 15 MiB for an
	// idle app. 64 MiB leaves something for the app.
	if l.MemoryMB < 64 || l.MemoryMB > max.MemoryMB ||
		l.MilliCPU < 50 || l.MilliCPU > max.MilliCPU ||
		l.DataMB < 1 || l.DataMB > max.DataMB {
		return fmt.Errorf("limits out of range (at most %d MB memory, %d milli-CPU, %d MB data)",
			max.MemoryMB, max.MilliCPU, max.DataMB)
	}
	return nil
}
