//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package fbhttp

import (
	"errors"
	"os"
)

func lockTusFile(_ *os.File, _ string) (*os.File, error) {
	return nil, errors.ErrUnsupported
}
