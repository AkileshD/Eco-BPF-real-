package symbol

import (
	"fmt"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// hostFiles are the files of the running system. What lies at a path inside a container is up to
// the programs in there, and they can put something else there at any moment. So Open first takes
// hold of the file without opening it (O_PATH), and looks at what it has got: a pipe would wait
// for somebody to write, and some devices do something as soon as they are opened.
type hostFiles struct{ fs.StatFS }

func openHost() fs.FS { return hostFiles{os.DirFS("/").(fs.StatFS)} }

func (h hostFiles) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	fd, err := unix.Open("/"+name, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errNotRegular}
	}
	return os.Open(fmt.Sprintf("/proc/self/fd/%d", fd))
}
