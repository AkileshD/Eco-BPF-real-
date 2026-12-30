// Package symbol turns stack addresses into function names.
//
// User addresses: /proc/<pid>/maps gives the mapped file and the file offset of the
// address; the ELF program headers turn that offset into the ELF virtual address (this
// removes the PIE / shared-library load bias); then the name comes from the Go pclntab
// (Go binaries, stripped or not) or the ELF .symtab/.dynsym (C, Rust). Kernel addresses
// come from /proc/kallsyms. Everything is read through an fs.FS, so it is tested with
// fake /proc trees and runs (finding nothing) on non-Linux systems.
//
// The files belong to other people's programs, and the agent is root. file.go, gotable.go and
// host_linux.go say what follows from that.
package symbol
