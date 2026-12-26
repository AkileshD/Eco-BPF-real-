package sandbox

import "golang.org/x/sys/unix"

// System calls that end the program: it wants to talk to someone.
var network = []uint32{unix.SYS_CONNECT, unix.SYS_SENDTO, unix.SYS_SENDMSG, unix.SYS_SENDMMSG}

// System calls that are refused. An innocent Go program tries a few of them (it binds a
// socket to find out whether the machine has IPv6), so they only return an error.
var refused = []uint32{
	unix.SYS_BIND, unix.SYS_LISTEN, unix.SYS_SOCKETPAIR, // be reached from outside
	unix.SYS_IO_URING_SETUP,                                                                      // does all of the above without a system call for each
	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_PIDFD_GETFD, // other processes
	unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_TKILL, unix.SYS_RT_SIGQUEUEINFO, unix.SYS_RT_TGSIGQUEUEINFO,
	unix.SYS_TRUNCATE, unix.SYS_CHOWN, unix.SYS_LCHOWN, unix.SYS_FCHOWNAT, // files that Landlock does not cover
	unix.SYS_SETXATTR, unix.SYS_LSETXATTR, unix.SYS_REMOVEXATTR, unix.SYS_LREMOVEXATTR,
	unix.SYS_UNSHARE, unix.SYS_SETNS, unix.SYS_MOUNT, unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, // more of the kernel
	unix.SYS_USERFAULTFD, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY, unix.SYS_KEYCTL,
}

// Refused too, unless the program may start others: then it is a compiler, which does this.
var refusedAlone = []uint32{
	unix.SYS_FORK, unix.SYS_VFORK, unix.SYS_CHMOD, unix.SYS_FCHMODAT, unix.SYS_FCHMODAT2,
	unix.SYS_UTIME, unix.SYS_UTIMES, unix.SYS_UTIMENSAT, unix.SYS_FUTIMESAT,
}

// Where the kernel puts what a filter looks at (struct seccomp_data).
const (
	atNumber   = 0
	atArch     = 4
	atArgument = 16 // the first; on x86-64 its low half comes first
)

const x32 = 0x40000000 // system calls of a third kind of program that x86-64 can run

// filter builds the seccomp program. The kernel runs it before every system call, from
// the top, until one line returns.
func filter(children bool, pid uint32) []unix.SockFilter {
	const (
		load    = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		equal   = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		atLeast = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		anyBit  = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		ret     = unix.BPF_RET | unix.BPF_K
	)
	refuse := unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES)}
	kill := unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS}
	allow := unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW}

	f := []unix.SockFilter{
		{Code: load, K: atArch}, // 32-bit calls have other numbers
		{Code: equal, K: unix.AUDIT_ARCH_X86_64, Jt: 1},
		kill,
		{Code: load, K: atNumber},
		{Code: atLeast, K: x32, Jf: 1},
		kill,
	}
	on := func(call uint32, do ...unix.SockFilter) { // the lines in do must end in a return
		f = append(f, unix.SockFilter{Code: equal, K: call, Jf: uint8(len(do))})
		f = append(f, do...)
	}
	for _, call := range network {
		on(call, kill)
	}
	for _, call := range refused {
		on(call, refuse)
	}
	// Go looks for IPv4 and IPv6 with sockets that it never connects. No other kind.
	on(unix.SYS_SOCKET,
		unix.SockFilter{Code: load, K: atArgument},
		unix.SockFilter{Code: equal, K: unix.AF_INET, Jt: 2},
		unix.SockFilter{Code: equal, K: unix.AF_INET6, Jt: 1},
		refuse, allow)
	if !children {
		for _, call := range refusedAlone {
			on(call, refuse)
		}
		// clone3 hides its flags in memory. "No such call" makes programs use clone.
		on(unix.SYS_CLONE3, unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)})
		on(unix.SYS_CLONE, unix.SockFilter{Code: load, K: atArgument},
			unix.SockFilter{Code: anyBit, K: unix.CLONE_THREAD, Jt: 1}, refuse, allow)
		for _, call := range []uint32{unix.SYS_KILL, unix.SYS_TGKILL} { // only itself
			on(call, unix.SockFilter{Code: load, K: atArgument},
				unix.SockFilter{Code: equal, K: pid, Jt: 1}, refuse, allow)
		}
	}
	return append(f, allow)
}
