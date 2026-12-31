package rapl

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// PowercapDir is the powercap class directory, relative to the filesystem root.
const PowercapDir = "sys/class/powercap"

// ErrNoPackage means no RAPL package zone was found under PowercapDir.
var ErrNoPackage = errors.New("rapl: no package zone under /" + PowercapDir)

// packageName matches the zone name of a CPU package domain: package-0, package-1, ... If a
// package has several dies, each has a counter of its own: package-0-die-0, package-0-die-1, ...
var packageName = regexp.MustCompile(`^package-\d+(-die-\d+)?$`)

// zone is one package domain and the last raw counter value read from it.
type zone struct {
	dir      string // e.g. sys/class/powercap/intel-rapl:0
	name     string // e.g. package-0
	maxRange uint64
	last     uint64
}

// Sysfs is an EnergySource over the RAPL package zones in /sys/class/powercap.
//
// Zones are found at runtime by their "name" file, not by a fixed path. With more than
// one package (multi-socket) the energy of all packages is summed. Each zone has its own
// counter and wrap point, so Sysfs keeps a virtual counter: every ReadUJ adds each zone's
// wrap-fixed delta to a running total, and returns the total modulo MaxRangeUJ, the sum of
// the zones' ranges. Callers use Delta on it exactly as on a single counter.
//
// The intel-rapl-mmio zones repeat the MSR package counters, so they are skipped to avoid
// counting a package twice.
type Sysfs struct {
	fsys fs.FS

	mu       sync.Mutex
	zones    []zone
	maxRange uint64
	total    uint64 // virtual counter, always < maxRange
}

// NewSysfs discovers the package zones in fsys (rooted at "/") and takes a first reading
// of each, so the virtual counter starts at 0.
func NewSysfs(fsys fs.FS) (*Sysfs, error) {
	entries, err := fs.ReadDir(fsys, PowercapDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoPackage
	}
	if err != nil {
		return nil, fmt.Errorf("rapl: %w", err)
	}
	seen := map[string]bool{}
	s := &Sysfs{fsys: fsys}
	for _, e := range entries {
		if strings.Contains(e.Name(), "mmio") {
			continue
		}
		dir := path.Join(PowercapDir, e.Name())
		name, err := readString(fsys, dir+"/name")
		if err != nil || !packageName.MatchString(name) || seen[name] {
			continue
		}
		maxRange, err := readUint(fsys, dir+"/max_energy_range_uj")
		if err != nil {
			return nil, err
		}
		if maxRange == 0 {
			return nil, fmt.Errorf("%w (%s)", ErrZeroRange, dir)
		}
		last, err := readUint(fsys, dir+"/energy_uj")
		if err != nil {
			return nil, err
		}
		seen[name] = true
		s.zones = append(s.zones, zone{dir: dir, name: name, maxRange: maxRange, last: last})
		s.maxRange += maxRange
	}
	if len(s.zones) == 0 {
		return nil, ErrNoPackage
	}
	sort.Slice(s.zones, func(i, j int) bool { return s.zones[i].name < s.zones[j].name })
	return s, nil
}

// ReadUJ reads every package zone and returns the virtual summed counter in microjoules.
func (s *Sysfs) ReadUJ() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Read all zones first so a failed read leaves the state unchanged.
	cur := make([]uint64, len(s.zones))
	var sum uint64
	for i, z := range s.zones {
		v, err := readUint(s.fsys, z.dir+"/energy_uj")
		if err != nil {
			return 0, err
		}
		d, err := Delta(z.last, v, z.maxRange)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", z.dir, err)
		}
		cur[i] = v
		sum += d // each d <= its zone range, so sum <= s.maxRange: no overflow
	}
	for i := range s.zones {
		s.zones[i].last = cur[i]
	}
	s.total = (s.total + sum) % s.maxRange
	return s.total, nil
}

// MaxRangeUJ is the wrap point of the virtual counter: the sum of the zones' ranges.
func (s *Sysfs) MaxRangeUJ() uint64 { return s.maxRange }

// Dirs lists the zone directories, relative to the filesystem root, in Name order.
func (s *Sysfs) Dirs() []string {
	dirs := make([]string, len(s.zones))
	for i, z := range s.zones {
		dirs[i] = z.dir
	}
	return dirs
}

// Name lists the summed zones, e.g. "package-0" or "package-0+package-1".
func (s *Sysfs) Name() string {
	names := make([]string, len(s.zones))
	for i, z := range s.zones {
		names[i] = z.name
	}
	return strings.Join(names, "+")
}

func readString(fsys fs.FS, name string) (string, error) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return "", fmt.Errorf("rapl: /%s is not readable (run as root): %w", name, err)
		}
		return "", fmt.Errorf("rapl: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

func readUint(fsys fs.FS, name string) (uint64, error) {
	s, err := readString(fsys, name)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: /%s: %q is not a number", ErrImplausible, name, s)
	}
	return v, nil
}
