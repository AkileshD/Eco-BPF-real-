//go:build !linux

package symbol

import (
	"io/fs"
	"os"
)

func openHost() fs.FS { return os.DirFS("/") }
