//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package fbhttp

import (
	"errors"
	"net/http"
	"os"

	"golang.org/x/sys/unix"
)

func lockTusFile(file *os.File, method string) (*os.File, error) {
	// Use distinct open-file descriptions so locks also work across handlers
	// in the same process. Exclusive locks use writable handles for NFS.
	mode := unix.LOCK_EX
	if method == http.MethodHead || method == http.MethodGet {
		mode = unix.LOCK_SH
	}
	err := unix.Flock(int(file.Fd()), mode|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil, errTusBusy
	}
	return file, err
}
