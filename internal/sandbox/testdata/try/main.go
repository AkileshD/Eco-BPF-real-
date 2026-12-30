// Command try is what the sandbox's tests run inside it: it tries one thing and prints
// how that went.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func main() { fmt.Print(tries[os.Args[1]](os.Args[2])) }

var tries = map[string]func(arg string) error{
	"connect": func(addr string) error { _, err := net.Dial("tcp", addr); return err },
	"look up": func(name string) error {
		_, err := (&net.Resolver{PreferGo: true}).LookupHost(context.Background(), name)
		return err
	},
	"send":     func(string) error { return syscall.Sendto(0, []byte("x"), 0, &syscall.SockaddrInet4{Port: 53}) },
	"listen":   func(string) error { _, err := net.Listen("tcp", "0.0.0.0:0"); return err },
	"unix":     func(string) error { _, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0); return err },
	"read":     func(file string) error { _, err := os.ReadFile(file); return err },
	"write":    func(file string) error { return os.WriteFile(file, []byte("x"), 0o600) },
	"remove":   os.Remove,
	"truncate": func(file string) error { return os.Truncate(file, 0) },
	"chmod":    func(file string) error { return os.Chmod(file, 0o777) },
	"run":      func(program string) error { return exec.Command(program).Run() },
	"signal":   func(string) error { return syscall.Kill(os.Getppid(), 0) },
	"spin": func(string) error {
		for {
		}
	},
	"eat": func(string) error {
		var all [][]byte
		for len(all) < 32 { // 2 GB, if nothing stops it
			b := make([]byte, 64<<20)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			all = append(all, b)
			fmt.Println(64*len(all), "MB")
		}
		return nil
	},
	"environment": func(string) error { return errors.New(strings.Join(os.Environ(), " ")) },
	"socket": func(string) error { // the one way in
		ln, err := net.FileListener(os.NewFile(3, "socket"))
		if err != nil {
			return err
		}
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		defer c.Close()
		_, err = c.Write([]byte("hello"))
		return err
	},
}
