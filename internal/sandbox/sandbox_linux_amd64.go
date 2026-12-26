package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// inside is the name (argument 0) under which our own program starts again to lock
// itself in. Go can't do that between fork and exec.
const inside = "ecobpf-sandbox"

// Command prepares a program to run inside the sandbox. The caller's main must call
// Enter first. The program, and all it started, ends with ctx.
func Command(ctx context.Context, r Rules, program string, args ...string) (*exec.Cmd, error) {
	if abi, err := landlockABI(); err != nil || abi < 1 {
		return nil, ErrUnsupported
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	rules, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, self)
	cmd.Args = append([]string{inside, string(rules), program}, args...)
	cmd.Env = append([]string{}, r.Env...) // never nil: that would hand over ours
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error {
		return errors.Join(cmd.Process.Kill(), ignoreGone(syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)))
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd, nil
}

func ignoreGone(err error) error {
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

// Why says in plain words what an error from Wait means.
func Why(err error) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	switch {
	case !ok || !status.Signaled():
		return err
	case status.Signal() == syscall.SIGSYS:
		return ErrNetwork
	case status.Signal() == syscall.SIGXCPU:
		return errors.New("it used all the CPU time it was given")
	}
	return err
}

// Enter turns this process into the sandboxed program if Command started it. Otherwise
// it does nothing.
func Enter() {
	if os.Args[0] != inside {
		return
	}
	err := enter(os.Args[1], os.Args[2:])
	fmt.Fprintln(os.Stderr, "sandbox:", err) // enter only returns if it failed
	os.Exit(126)
}

func enter(rules string, argv []string) error {
	var r Rules
	if err := json.Unmarshal([]byte(rules), &r); err != nil {
		return err
	}
	runtime.LockOSThread() // the locks below hold for this thread, and exec keeps only this one
	for _, l := range []struct {
		what  int
		limit uint64
	}{
		{unix.RLIMIT_DATA, r.MemoryMB << 20}, {unix.RLIMIT_FSIZE, r.FileMB << 20},
		{unix.RLIMIT_CPU, r.CPUSeconds}, {unix.RLIMIT_CORE, 0},
	} {
		if err := unix.Setrlimit(l.what, &unix.Rlimit{Cur: l.limit, Max: l.limit}); err != nil {
			return fmt.Errorf("limit %d: %w", l.what, err)
		}
	}
	// Without this, a program such as sudo could get rights back.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	if err := lockFiles(r); err != nil {
		return fmt.Errorf("landlock: %w", err)
	}
	f := filter(r.Children, uint32(os.Getpid()))
	if err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER,
		uintptr(unsafe.Pointer(&unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]})), 0, 0); err != nil {
		return fmt.Errorf("seccomp: %w", err)
	}
	return fmt.Errorf("%s: %w", argv[0], syscall.Exec(argv[0], argv, os.Environ()))
}

func landlockABI() (int, error) {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0, errno
	}
	return int(abi), nil
}

const (
	readRights = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	// The rest of what Landlock's first version knows.
	writeRights = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	fileRights = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_TRUNCATE
)

// lockFiles refuses every file that the rules don't name.
func lockFiles(r Rules) error {
	abi, err := landlockABI()
	if err != nil {
		return err
	}
	write := uint64(writeRights)
	if abi >= 2 {
		write |= unix.LANDLOCK_ACCESS_FS_REFER // moving a file to another folder
	}
	if abi >= 3 {
		write |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	handled := readRights | write
	attr := unix.LandlockRulesetAttr{Access_fs: handled}
	// Only the first field, which every version knows.
	set, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr.Access_fs), 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(set))
	allow := func(path string, rights uint64) error {
		fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		defer unix.Close(fd)
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			rights &= fileRights
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: rights, Parent_fd: int32(fd)}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, set, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return fmt.Errorf("%s: %w", path, errno)
		}
		return nil
	}
	for _, p := range r.Read {
		if err := allow(p, readRights); err != nil {
			return err
		}
	}
	for _, p := range r.Write {
		if err := allow(p, handled); err != nil {
			return err
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, set, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
