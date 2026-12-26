package fingerprint

import (
	"slices"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

var day = time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)

// ran is a program that used some watts for some minutes, from an hour of the day on.
func ran(comm, file string, hour, minutes int, watts float64) api.Program {
	first := day.Add(time.Duration(hour) * time.Hour)
	secs := float64(60 * minutes)
	return api.Program{Comm: comm, File: file, Services: []string{comm + ".service"}, Seconds: secs, EnergyJ: watts * secs,
		First: first, Last: first.Add(time.Duration(minutes) * time.Minute)}
}

// during is what /programs answers for some days at 10 W.
func during(days int, programs ...api.Program) api.ProgramsResponse {
	secs := float64(days * 86400)
	return api.ProgramsResponse{Seconds: secs, PackageJ: 10 * secs, Programs: programs}
}

func TestFind(t *testing.T) {
	const minutesADay = 1440
	kernel := ran("[kernel]", "", 0, minutesADay, 0.1)
	web := ran("oncampus", "/srv/oncampus", 0, minutesADay, 1)
	backup := ran("backup", "/usr/bin/backup", 3, 12, 4)
	for _, c := range []struct {
		name        string
		before, now []api.Program
		want        []string // files
	}{
		{"the same day again", []api.Program{kernel, web, backup}, []api.Program{kernel, web, backup}, nil},
		{"a hidden miner", []api.Program{kernel, web}, []api.Program{kernel, web, ran("miner", "/tmp/miner", 3, 600, 5)}, []string{"/tmp/miner"}},
		{"one that takes a known name", []api.Program{kernel, web}, []api.Program{web, ran("oncampus", "/tmp/.x/oncampus", 3, 600, 5)}, []string{"/tmp/.x/oncampus"}},
		{"one that calls itself a kernel thread", []api.Program{kernel, web}, []api.Program{kernel, ran("kworker/0:1", "/tmp/k", 3, 600, 5)}, []string{"/tmp/k"}},
		{"one that deleted its file", []api.Program{web}, []api.Program{ran("miner", "/tmp/miner (deleted)", 3, 600, 5)}, []string{"/tmp/miner (deleted)"}},
		{"one that was tried out for a minute", []api.Program{web, ran("miner", "/tmp/miner", 9, 1, 5)}, []api.Program{web, ran("miner", "/tmp/miner", 3, 600, 5)}, []string{"/tmp/miner"}},
		{"many processes that end at once", []api.Program{web}, []api.Program{web, ran("?", "", 3, 600, 5)}, []string{""}},
		{"two, the bigger one first", []api.Program{web}, []api.Program{ran("a", "/a", 1, 60, 1), ran("b", "/b", 1, 60, 2)}, []string{"/b", "/a"}},

		{"30 times the visitors", []api.Program{kernel, web}, []api.Program{kernel, ran("oncampus", "/srv/oncampus", 0, minutesADay, 30)}, nil},
		{"visitors after a quiet time", []api.Program{ran("oncampus", "/srv/oncampus", 0, 200, 0.01)}, []api.Program{web}, nil},
		{"a new version in another folder", []api.Program{ran("app", "/srv/releases/41/app", 0, 700, 2)}, []api.Program{ran("app", "/srv/releases/42/app", 0, 700, 2)}, nil},
		{"or under a hash", []api.Program{ran("app", "/srv/3f2a9c1/app", 0, 700, 2)}, []api.Program{ran("app", "/srv/b77e01dd/app", 0, 700, 2)}, nil},
		{"a file that an update replaced", []api.Program{web}, []api.Program{ran("oncampus", "/srv/oncampus (deleted)", 0, 700, 2)}, nil},
		{"new, but over soon", []api.Program{web}, []api.Program{ran("apt", "/usr/bin/apt", 3, 9, 8)}, nil},
		{"new, but hardly anything", []api.Program{web}, []api.Program{ran("agentd", "/usr/bin/agentd", 3, 600, 0.4)}, nil},
		{"nothing ran", []api.Program{web}, nil, nil},
	} {
		r := Find(during(1, c.before...), during(1, c.now...), DefaultRules)
		var got []string
		for _, o := range r.Odd {
			got = append(got, o.File)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q is odd, want %q", c.name, got, c.want)
		}
		if r.UsualWatts != 10 || r.LeastWatts != 0.5 || r.Normal != len(c.before) || r.Learned != 86400 || r.Checked != 86400 {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
}

// Two versions of a program count together, and what is shown is the one that used the most.
func TestFindMerges(t *testing.T) {
	r := Find(during(1), during(1, ran("app", "/srv/1/app", 5, 7, 2), ran("app", "/srv/2/app", 3, 6, 9)), DefaultRules)
	if len(r.Odd) != 1 {
		t.Fatalf("%+v", r.Odd)
	}
	o := r.Odd[0]
	if o.File != "/srv/2/app" || o.Seconds != 13*60 || o.EnergyJ != 60*(7*2+6*9) || !o.First.Equal(day.Add(3*time.Hour)) || !o.Last.Equal(day.Add(5*time.Hour+7*time.Minute)) || len(o.Services) != 1 {
		t.Errorf("%+v", o)
	}
	if o.Watts != o.EnergyJ/o.Seconds || o.Before != 0 {
		t.Errorf("%+v", o)
	}
}

// Without a time to learn from everything is new, and nothing breaks.
func TestFindWithoutBefore(t *testing.T) {
	r := Find(api.ProgramsResponse{}, during(1, ran("app", "/app", 1, 60, 1), api.Program{Comm: "empty"}), DefaultRules)
	if len(r.Odd) != 1 || r.UsualWatts != 0 {
		t.Errorf("%+v", r)
	}
}
