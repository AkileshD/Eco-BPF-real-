package service

import (
	"io/fs"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
)

const (
	id1 = "4f1c9a0b7e2d4f1c9a0b7e2d4f1c9a0b7e2d4f1c9a0b7e2d4f1c9a0b7e2d1234"
	id2 = "aa1c9a0b7e2d4f1c9a0b7e2d4f1c9a0b7e2d4f1c9a0b7e2d4f1c9a0b7e2d5678"
	uid = "0b1c2d3e-4f50-6172-8394-a5b6c7d8e9f0"
)

func TestSplit(t *testing.T) {
	under := strings.ReplaceAll(uid, "-", "_")
	for _, tc := range []struct{ path, name, kind, cgroup, id string }{
		{"/system.slice/caddy.service", "caddy.service", Systemd, "", ""},
		{"/system.slice/caddy.service/workers", "caddy.service", Systemd, "/system.slice/caddy.service", ""},
		{"/system.slice/system-postgresql.slice/postgresql@16-main.service", "postgresql@16-main.service", Systemd, "", ""},
		{"/user.slice/user-1000.slice/session-3.scope", "session-3.scope", Systemd, "", ""},
		{"/user.slice/user-1000.slice/user@1000.service/app.slice/app-firefox.scope", "app-firefox.scope", Systemd, "", ""},
		{"/system.slice/docker-" + id1 + ".scope", "", Container, "", id1},
		{"/system.slice/docker-" + id1 + ".scope/system.slice/cron.service", "", Container, "/system.slice/docker-" + id1 + ".scope", id1},
		{"/docker/" + id1, "", Container, "", id1},
		{"/machine.slice/libpod-" + id1 + ".scope/container", "", Container, "/machine.slice/libpod-" + id1 + ".scope", id1},
		{"/lxc.payload.web/init.scope", "web", Container, "/lxc.payload.web", ""},
		{"/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod" + under + ".slice/cri-containerd-" + id2 + ".scope", "", Pod,
			"/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod" + under + ".slice", uid},
		{"/kubepods/besteffort/pod" + uid + "/" + id2, "", Pod, "/kubepods/besteffort/pod" + uid, uid},
		// A static pod's number is a hash. And a whole cluster can run in one container (kind).
		{"/system.slice/docker-" + id1 + ".scope/kubelet.slice/kubelet-kubepods-pod" + id2[:32] + ".slice/crio-" + id2 + ".scope", "", Pod,
			"/system.slice/docker-" + id1 + ".scope/kubelet.slice/kubelet-kubepods-pod" + id2[:32] + ".slice", id2[:32]},
		{"/", "/", Cgroup, "", ""},
		{"/init", "/init", Cgroup, "", ""},
		{"/system.slice", "/system.slice", Cgroup, "", ""},
	} {
		if tc.cgroup == "" {
			tc.cgroup = tc.path
		}
		if got, id := split(tc.path); got != (Service{tc.name, tc.kind, tc.cgroup}) || id != tc.id {
			t.Errorf("%s:\n got %+v, id %q\nwant %+v", tc.path, got, id, tc)
		}
	}
}

// machine is a made-up / with these cgroups (path to number) and files.
func machine(cgroups map[string]uint64, files map[string]string) fstest.MapFS {
	m := fstest.MapFS{"sys/fs/cgroup/cgroup.controllers": {}}
	for path, ino := range cgroups {
		m[strings.TrimSuffix("sys/fs/cgroup"+path, "/")] = &fstest.MapFile{Mode: fs.ModeDir | 0o755, Sys: &syscall.Stat_t{Ino: ino}}
	}
	for path, data := range files {
		m[path] = &fstest.MapFile{Data: []byte(data)}
	}
	return m
}

func TestCgroups(t *testing.T) {
	pod := "/kubepods.slice/kubepods-pod" + strings.ReplaceAll(uid, "-", "_") + ".slice"
	m := machine(map[string]uint64{
		"/": 1, "/system.slice": 2, "/system.slice/caddy.service": 3, "/system.slice/docker-" + id1 + ".scope": 4,
		"/system.slice/docker-" + id2 + ".scope": 5, "/machine.slice/libpod-" + id2 + ".scope": 6,
		pod: 7, pod + "/cri-containerd-" + id1 + ".scope": 8, "/kubepods/pod" + id1[:32]: 9, "/user.slice/\x1b[2J.service": 10,
	}, map[string]string{
		"var/lib/docker/containers/" + id1 + "/config.v2.json":                   `{"ID":"` + id1 + `","Name":"/web","Config":{"Image":"caddy:2"}}`,
		"var/lib/containers/storage/overlay-containers/containers.json":          `[{"id":"` + id1 + `","names":["other"]},{"id":"` + id2 + `","names":["db","db-1"]}]`,
		"var/lib/containers/storage/overlay-containers/volatile-containers.json": `not json`,
		"var/log/pods/shop_cart-7d9f_" + uid + "/nginx/0.log":                    "",
		"var/log/pods/strange": "",
	})
	now := time.Now()
	c := New(m)
	c.now = func() time.Time { return now }
	for id, want := range map[uint64]Service{
		1:  {"/", Cgroup, "/"},
		3:  {"caddy.service", Systemd, "/system.slice/caddy.service"},
		4:  {"web", Container, "/system.slice/docker-" + id1 + ".scope"},
		5:  {"db", Container, "/system.slice/docker-" + id2 + ".scope"}, // Docker does not know it, Podman does
		6:  {"db", Container, "/machine.slice/libpod-" + id2 + ".scope"},
		7:  {"shop/cart-7d9f", Pod, pod},
		8:  {"shop/cart-7d9f", Pod, pod},
		9:  {"pod " + id1[:32], Pod, "/kubepods/pod" + id1[:32]},
		10: {"?[2J.service", Systemd, "/user.slice/?[2J.service"}, // it would clear the terminal
	} {
		if got := c.Service(id); got != want {
			t.Errorf("cgroup %d: %+v, want %+v", id, got, want)
		}
	}

	// A new one is found with the next look, which comes at most once a second.
	m["sys/fs/cgroup/system.slice/new.service"] = &fstest.MapFile{Mode: fs.ModeDir, Sys: &syscall.Stat_t{Ino: 20}}
	if got := c.Service(20); got != Unknown {
		t.Errorf("right after a look: %+v", got)
	}
	now = now.Add(scanEvery)
	if got := c.Service(20); got.Name != "new.service" {
		t.Errorf("a second later: %+v", got)
	}
	// One that is gone keeps its name, and one that never was is asked for only once.
	delete(m, "sys/fs/cgroup/system.slice/caddy.service")
	now = now.Add(scanEvery)
	if got := c.Service(99); got != Unknown {
		t.Errorf("no such cgroup: %+v", got)
	}
	if got := c.Service(3); got.Name != "caddy.service" {
		t.Errorf("gone: %+v", got)
	}
	now = now.Add(retryAfter)
	if c.Service(99); c.scanned == now {
		t.Error("looked again for a number that does not exist")
	}
	// A pod can run a moment before its log folder is there.
	m["var/log/pods/shop_late_"+id1[:32]+"/x"] = &fstest.MapFile{}
	if got := c.Service(9); got.Name != "shop/late" {
		t.Errorf("a name that came later: %+v", got)
	}
}

func TestRenamedContainer(t *testing.T) {
	config := "var/lib/docker/containers/" + id1 + "/config.v2.json"
	m := machine(map[string]uint64{"/system.slice/docker-" + id1 + ".scope": 4}, map[string]string{config: `{"Name":"/web"}`})
	now := time.Now()
	c := New(m)
	c.now = func() time.Time { return now }
	name := func(after time.Duration) string {
		now = now.Add(after)
		return c.Service(4).Name
	}
	if got := name(0); got != "web" {
		t.Fatalf("at first: %q", got)
	}
	m[config] = &fstest.MapFile{Data: []byte(`{"Name":"/web-old"}`)} // docker rename web web-old
	if got := name(time.Second); got != "web" {
		t.Errorf("a second later: %q. It read the file again already", got)
	}
	if got := name(retryAfter); got != "web-old" {
		t.Errorf("a minute later: %q, want web-old", got)
	}
	delete(m, config) // docker rm
	if got := name(retryAfter); got != "web-old" {
		t.Errorf("removed: %q, want its last name", got)
	}
}

// RHEL 8 has only version 1 of cgroups. There the sampler gives every sample the same number.
func TestOnlyVersion1(t *testing.T) {
	folder := func(ino uint64) *fstest.MapFile {
		return &fstest.MapFile{Mode: fs.ModeDir | 0o755, Sys: &syscall.Stat_t{Ino: ino}}
	}
	proc := func(path string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("11:memory:/x:name=systemd:/system.slice/ssh.service\n1:name=systemd:" + path + "\n0::/\n")}
	}
	m := fstest.MapFS{
		"sys/fs/cgroup/systemd": folder(1), "sys/fs/cgroup/systemd/system.slice/ssh.service": folder(7), "sys/fs/cgroup/systemd/docker/" + id1: folder(8),
		"sys/fs/cgroup/memory/system.slice/ssh.service": folder(9),
		"proc/2/cgroup": proc("/"), "proc/70/cgroup": proc("/system.slice/ssh.service"), "proc/80/cgroup": proc("/docker/" + id1), "proc/90/cgroup": proc("/../outside"),
		"var/lib/docker/containers/" + id1 + "/config.v2.json": {Data: []byte(`{"Name":"/web"}`)},
	}
	c := New(m)
	names := func() (all []string) {
		samples := []attrib.Sample{{TGID: 2, CgroupID: 1}, {TGID: 70, CgroupID: 1}, {TGID: 70, CgroupID: 1}, {TGID: 80, CgroupID: 1}, {TGID: 90, CgroupID: 1}, {TGID: 91, CgroupID: 1}}
		c.Fill(samples)
		for _, s := range samples {
			all = append(all, c.Service(s.CgroupID).Name)
		}
		return all
	}
	want := []string{"/", "ssh.service", "ssh.service", "web", "[unknown]", "[unknown]"}
	if got := names(); !slices.Equal(got, want) {
		t.Errorf("services %q, want %q", got, want)
	}
	delete(m, "proc/70/cgroup") // it has ended, and its last samples come now
	if got := names(); !slices.Equal(got, want) {
		t.Errorf("after one has ended: %q, want %q", got, want)
	}
	if got := names(); got[1] != "ssh.service" || len(c.homes) != 5 {
		t.Errorf("%q, %d processes remembered", got, len(c.homes))
	}

	samples := []attrib.Sample{{TGID: 70, CgroupID: 3}}
	if New(machine(nil, nil)).Fill(samples); samples[0].CgroupID != 3 {
		t.Error("changed the number that the kernel gave")
	}
}

func TestOlderSystemsAndNone(t *testing.T) {
	m := fstest.MapFS{"sys/fs/cgroup/unified/cgroup.controllers": {}, "sys/fs/cgroup/systemd/x": {},
		"sys/fs/cgroup/unified/system.slice/ssh.service": {Mode: fs.ModeDir, Sys: &syscall.Stat_t{Ino: 7}}}
	for _, id := range []uint64{7, 1<<32 | 7} { // Ubuntu 20.04's Linux 5.4 says the second
		if got := New(m).Service(id); got != (Service{"ssh.service", Systemd, "/system.slice/ssh.service"}) {
			t.Errorf("version 1 and 2 together, number %#x: %+v", id, got)
		}
	}
	if got := New(fstest.MapFS{}).Service(7); got != Unknown {
		t.Errorf("no cgroups: %+v", got)
	}
	if got := Namer(nil).Of(7); got != (Service{}) {
		t.Errorf("no namer: %+v", got)
	}
}
