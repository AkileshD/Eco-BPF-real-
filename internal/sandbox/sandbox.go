// Package sandbox runs a program that nobody has checked, such as a patched copy of
// On Campus (S39). It needs no root and no container, only Linux:
//
//   - Landlock (Linux 5.13) lets it open only the files and folders it was given.
//   - A seccomp filter takes away the network. Trying to connect ends the program. The
//     only way in is a listening socket that the caller opened for it.
//   - Resource limits cap its memory, CPU time and file size.
//
// It stops mistakes and careless code. It is not made to hold an attacker who knows a
// hole in the kernel: use a virtual machine for that.
package sandbox

import "errors"

// Rules is what the program may do. Everything else is refused.
type Rules struct {
	Read       []string // files and folders it may read and run
	Write      []string // files and folders it may change
	Env        []string // its whole environment; ours stays out, because it can hold secrets
	MemoryMB   uint64
	FileMB     uint64 // the largest file it may write
	CPUSeconds uint64
	Children   bool // it may start other programs, as a compiler does
}

var (
	// ErrUnsupported means that this machine has no sandbox. Nothing runs without one.
	ErrUnsupported = errors.New("the sandbox needs Linux 5.13 or newer on x86-64, with Landlock")
	// ErrNetwork means that the program was stopped because it tried to use the network.
	ErrNetwork = errors.New("it tried to open a network connection")
)
