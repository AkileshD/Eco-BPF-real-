package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
	"github.com/AkileshD/Eco-BPF-real-/internal/config"
	"github.com/AkileshD/Eco-BPF-real-/internal/install"
)

// Replaced by tests.
var (
	// startTimeout is how long install waits for the service's first interval.
	startTimeout = 20 * time.Second

	installHost = install.Host{Systemctl: systemctl}
	// installable says why this machine can't run the service, or nil.
	installable = func() error {
		if runtime.GOOS != "linux" {
			return errors.New("the service needs Linux with systemd; here, run 'ecobpf serve -mock-watts 15'")
		}
		if _, err := os.Stat("/run/systemd/system"); err != nil {
			return errors.New("this machine was not started by systemd; run 'ecobpf serve' instead")
		}
		if os.Geteuid() != 0 {
			return fmt.Errorf("writing to /etc and /usr/local/bin: %w", os.ErrPermission)
		}
		return nil
	}
)

func systemctl(args ...string) error {
	out, err := exec.Command("systemctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// runInstall is `ecobpf install`: it takes serve's flags, saves them in
// /etc/ecobpf/config.json and starts the agent as a service. Everything the service
// needs is tried first, so a machine that can't run it is left as it was.
func runInstall(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("install", flag.ContinueOnError)
	var o serveOptions
	o.register(fl)
	if !parseFlags(fl, args, stderr, o.validate) {
		return 2
	}
	if err := installService(fl, &o, stdout, stderr); err != nil {
		return fail(stderr, "install", err)
	}
	return 0
}

func installService(fl *flag.FlagSet, o *serveOptions, stdout, stderr io.Writer) error {
	if err := installable(); err != nil {
		return err
	}
	// Flags given now are saved. The rest comes from the config of an earlier install.
	given := map[string]string{}
	fl.Visit(func(f *flag.Flag) { given[f.Name] = f.Value.String() })
	if given[config.FlagName] != "" {
		return fmt.Errorf("-config: the service reads %s; give its settings as flags", install.Config)
	}
	oldCalibration := given["calibration"]
	fl.Init("serve", flag.ContinueOnError)
	if err := applyConfig(fl, installHost.Path(install.Config)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if oldCalibration != "" && given["idle-watts"] == "" && o.idleWatts >= 0 {
		o.idleWatts, given["idle-watts"] = -1, "-1" // the file counts now, not the watts from an earlier install
	}
	if err := o.validate(); err != nil {
		return err
	}
	chosen := false
	fl.Visit(func(f *flag.Flag) { chosen = chosen || f.Name == "history" })
	switch {
	case !chosen:
		given["history"] = install.History
	case o.history != "" && o.history != install.History:
		return fmt.Errorf("-history: the service can only write to %s; use that, or \"\" to save nothing", install.History)
	}

	s, _, _, err := openEnergySampler(o.pipelineFlags, stderr)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "sampler:  works, event %s on %s\n", s.Event(), counted(len(s.CPUs()), "CPU"))
	s.Close()
	m, source, err := openEnergyMeter(&o.sf)
	if err != nil {
		return err
	}
	if o.sf.mockWatts > 0 {
		source = fmt.Sprintf("MOCK, %v W made up; every joule it shows is mock", o.sf.mockWatts)
	}
	fmt.Fprintf(stdout, "energy:   %s\n", source)
	if !installHost.Installed() { // else our own service holds the port
		ln, err := net.Listen("tcp", o.addr)
		if err != nil {
			return err
		}
		ln.Close()
	}

	// The idle baseline: a file given with -calibration, -idle-watts, the one from an
	// earlier install, or 30 s of measuring now. (A mock source has no idle power.)
	file := installHost.Path(install.Calibration)
	_, statErr := os.Stat(file)
	var c calibrate.Calibration
	switch {
	case oldCalibration != "":
		c, err = calibrate.Load(oldCalibration)
		if err == nil && o.sf.mockWatts == 0 && c.Source != source {
			err = fmt.Errorf("the idle baseline in %s was taken from %s, and the energy comes from %s: run ecobpf calibrate again", oldCalibration, c.Source, source)
		}
	case o.idleWatts < 0 && o.sf.mockWatts == 0 && statErr != nil:
		c, err = measureIdle(m, source, idleTime, o.sf.interval, stderr)
	}
	if err == nil && c.Version != 0 {
		err = calibrate.Save(file, c)
	}
	if err != nil {
		return err
	}

	given["addr"], given["calibration"] = o.addr, install.Calibration
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := installHost.Install(self, given); err != nil {
		return err
	}
	h, err := waitForService(o.addr)
	if err != nil {
		log, _ := exec.Command("journalctl", "-u", install.Service, "-n", "15", "--no-pager", "-o", "cat").Output()
		return fmt.Errorf("installed, but the service does not answer: %w\nits last messages:\n%s('sudo %s uninstall' removes it)", err, log, typed())
	}
	fmt.Fprintf(stdout, "idle:     %.2f W (%s)\n", h.IdleWatts, h.IdleSource)
	fmt.Fprintf(stdout, "service:  running, and it starts again at every boot\n")
	if h.History != nil {
		fmt.Fprintf(stdout, "history:  every interval, in %s, at most %d MB\n", install.History, h.History.LimitBytes>>20)
	}
	fmt.Fprintf(stdout, "\ndashboard    http://%s/\n", localAddr(o.addr))
	fmt.Fprintf(stdout, "settings     %s, then: sudo systemctl restart ecobpf\n", install.Config)
	switch {
	case o.sf.mockWatts > 0:
	case o.idleWatts >= 0: // the settings say so, and they win over the file
		fmt.Fprintf(stdout, "recalibrate  sudo %s calibrate -out %s, then: sudo %[1]s install -calibration %[2]s\n", typed(), install.Calibration)
	default:
		fmt.Fprintf(stdout, "recalibrate  sudo %s calibrate -out %s, then restart\n", typed(), install.Calibration)
	}
	if o.sf.mockWatts == 0 {
		fmt.Fprintf(stdout, "             never quiet here? After a day, the same with -recorded 24h takes the quietest minute\n")
	}
	fmt.Fprintf(stdout, "remove       sudo %s uninstall\n", typed())
	return nil
}

// typed is what to type for the installed program after sudo. On Red Hat and its relatives, sudo
// doesn't look into /usr/local/bin, so it needs the whole path there.
func typed() string {
	if slices.Contains(filepath.SplitList(getenv("PATH")), filepath.Dir(install.Program)) {
		return "ecobpf"
	}
	return install.Program
}

// waitForService waits until the service has worked through its first interval.
func waitForService(addr string) (h api.HealthResponse, err error) {
	c := api.NewClient("http://" + localAddr(addr))
	for end := time.Now().Add(startTimeout); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		h, err = c.Health(context.Background())
		if err == nil && h.Status == "ok" {
			return h, nil
		}
	}
	if err == nil {
		err = fmt.Errorf("no interval within %v", startTimeout)
	}
	return h, err
}

// localAddr is where this machine itself reaches a listen address: ":7070" and
// "0.0.0.0:7070" listen everywhere, so also on 127.0.0.1.
func localAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err == nil && (host == "" || ip != nil && ip.IsUnspecified()) {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

// runUninstall is `ecobpf uninstall`.
func runUninstall(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "usage: ecobpf uninstall\n%s\n", summaries["uninstall"])
		return 2
	}
	if err := installable(); err != nil {
		return fail(stderr, "uninstall", err)
	}
	if !installHost.Installed() {
		fmt.Fprintf(stdout, "nothing to remove: there is no %s\n", install.Unit)
		return 0
	}
	removed, err := installHost.Uninstall()
	for _, f := range removed {
		fmt.Fprintf(stdout, "removed %s\n", f)
	}
	if err != nil {
		return fail(stderr, "uninstall", err)
	}
	return 0
}
