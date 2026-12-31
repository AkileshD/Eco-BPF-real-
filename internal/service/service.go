// Package service says what a cgroup is called: a container, a pod or a systemd service
// (S30). The kernel puts every process into a cgroup and the sampler notes its number.
// That number is the inode of the cgroup's folder in /sys/fs/cgroup, and the folder's
// path says who made it. Docker, Podman and Kubernetes keep the names in files of their
// own, which are only read: no daemon is asked.
package service

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// Service is what a cgroup belongs to.
type Service struct {
	Name   string `json:"name"`   // as people know it: caddy.service, a container's name, namespace/pod
	Kind   string `json:"kind"`   // one of the kinds below; "" if unknown
	Cgroup string `json:"cgroup"` // the path of its cgroup, such as /system.slice/caddy.service
}

// Kinds of services.
const (
	Systemd   = "systemd"   // a unit; `systemctl status NAME` knows it
	Container = "container" // Docker or Podman
	Pod       = "pod"       // Kubernetes; its containers count together
	Cgroup    = "cgroup"    // nothing better than its path. In "/" are the kernel's own threads, and without systemd all programs
)

// Unknown is the service of a cgroup that is gone or can't be seen from here.
var Unknown = Service{Name: "[unknown]"}

// Namer turns the number of a cgroup into its service.
type Namer func(cgroupID uint64) Service

// Of names a cgroup. A nil Namer knows nothing about any.
func (n Namer) Of(cgroupID uint64) Service {
	if n == nil {
		return Service{}
	}
	return n(cgroupID)
}

// Cgroups knows the services of a Linux machine. It is not safe for concurrent use.
type Cgroups struct {
	root    fs.FS // the machine's /
	known   map[uint64]entry
	scanned time.Time
	now     func() time.Time
}

type entry struct {
	Service
	unnamed bool // its name is only a number: the file with the real one may still come
}

// final reports whether the name stays as it is. A container can be renamed while it runs.
func (e entry) final() bool { return !e.unnamed && e.Kind != Container }

// New returns the services of the machine whose files are in root.
func New(root fs.FS) *Cgroups {
	return &Cgroups{root: root, known: map[uint64]entry{}, now: time.Now}
}

const (
	scanEvery  = time.Second // the shortest time between two looks at all cgroups
	retryAfter = time.Minute // when to look again for a name that is missing or can change
)

// Service is a Namer. It looks at the machine only when it meets a new number, or one
// whose name is not final.
func (c *Cgroups) Service(id uint64) Service {
	e, ok := c.known[id]
	since := c.now().Sub(c.scanned)
	if ok && (e.final() || since < retryAfter) {
		return e.Service
	}
	if since < scanEvery {
		return Unknown // looked a moment ago: it is gone already, or found next time
	}
	c.scan()
	if _, ok := c.known[id]; !ok {
		c.known[id] = entry{Service: Unknown}
	}
	return c.known[id].Service
}

// scan names every cgroup there is. Names of cgroups that are gone stay: their last
// samples may still come.
func (c *Cgroups) scan() {
	c.scanned = c.now()
	if len(c.known) > 20_000 { // years of short-lived containers
		c.known = map[uint64]entry{}
	}
	base := "sys/fs/cgroup"
	if _, err := fs.Stat(c.root, base+"/cgroup.controllers"); err != nil {
		base += "/unified" // an older system that has version 1 too
	}
	names := names{root: c.root}
	_ = fs.WalkDir(c.root, base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil // a cgroup can go away meanwhile
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		old, known := c.known[st.Ino]
		if known && old.final() {
			return nil
		}
		e := names.of("/" + strings.TrimPrefix(strings.TrimPrefix(path, base), "/"))
		// Users can have cgroups with any name.
		e.Name, e.Cgroup = symbol.Printable(e.Name), symbol.Printable(e.Cgroup)
		if !known || !e.unnamed { // the file of a container can go before its last sample comes
			c.known[st.Ino] = e
		}
		return nil
	})
}

var (
	podUID      = regexp.MustCompile(`pod([0-9a-f]{8}([-_][0-9a-f]{4}){3}[-_][0-9a-f]{12}|[0-9a-f]{32})`)
	containerID = regexp.MustCompile(`^([a-z-]+-)?([0-9a-f]{64})(\.scope)?$`)
	unit        = regexp.MustCompile(`\.(service|scope)$`)
)

// split finds the service in a cgroup's path. Cgroups below the service's belong to it.
// id is what its name can be looked up with: a pod's or a container's number.
func split(path string) (s Service, id string) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	upTo := func(i int) string { return "/" + strings.Join(parts[:i+1], "/") }
	for i, p := range slices.Backward(parts) { // the innermost: a cluster can run inside a container
		if m := podUID.FindStringSubmatch(p); m != nil {
			return Service{Kind: Pod, Cgroup: upTo(i)}, strings.ReplaceAll(m[1], "_", "-")
		}
	}
	for i, p := range parts { // the outermost: a container can have services inside
		if m := containerID.FindStringSubmatch(p); m != nil {
			return Service{Kind: Container, Cgroup: upTo(i)}, m[2]
		}
		if name, ok := strings.CutPrefix(p, "lxc.payload."); ok {
			return Service{Name: name, Kind: Container, Cgroup: upTo(i)}, ""
		}
	}
	for i, p := range slices.Backward(parts) { // the innermost: a user's apps are below user@1000.service
		if unit.MatchString(p) {
			return Service{Name: p, Kind: Systemd, Cgroup: upTo(i)}, ""
		}
	}
	return Service{Name: path, Kind: Cgroup, Cgroup: path}, ""
}

// names looks up the names of containers and pods. It reads every file at most once.
type names struct {
	root         fs.FS
	pods, podman map[string]string // by number; nil until they are needed
}

// of names the service that a cgroup's path belongs to.
func (n *names) of(path string) entry {
	s, id := split(path)
	if s.Name != "" {
		return entry{Service: s}
	}
	number := id
	if s.Kind == Pod {
		s.Name = n.pod(id)
	} else {
		s.Name = n.container(id)
		number = id[:12] // as `docker ps` shows it
	}
	if s.Name == "" {
		s.Name = s.Kind + " " + number
		return entry{s, true}
	}
	return entry{Service: s}
}

// pod finds a pod's name in its log folder, which the kubelet calls NAMESPACE_POD_UID.
func (n *names) pod(uid string) string {
	if n.pods == nil {
		n.pods = map[string]string{}
		logs, _ := fs.ReadDir(n.root, "var/log/pods")
		for _, d := range logs {
			if p := strings.Split(d.Name(), "_"); len(p) == 3 {
				n.pods[p[2]] = p[0] + "/" + p[1]
			}
		}
	}
	return n.pods[uid]
}

func (n *names) container(id string) string {
	var docker struct{ Name string }
	if n.read(fmt.Sprintf("var/lib/docker/containers/%s/config.v2.json", id), &docker) {
		return strings.TrimPrefix(docker.Name, "/")
	}
	if n.podman == nil {
		n.podman = map[string]string{}
		for _, file := range []string{"containers.json", "volatile-containers.json"} { // the second has those of `run --rm`
			var all []struct {
				ID    string   `json:"id"`
				Names []string `json:"names"`
			}
			n.read("var/lib/containers/storage/overlay-containers/"+file, &all)
			for _, c := range all {
				if len(c.Names) > 0 {
					n.podman[c.ID] = c.Names[0]
				}
			}
		}
	}
	return n.podman[id]
}

func (n *names) read(file string, into any) bool {
	data, err := fs.ReadFile(n.root, file)
	return err == nil && json.Unmarshal(data, into) == nil
}
