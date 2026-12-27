package fbhttp

import (
	"errors"
	"net/http"
	"os"

	"golang.org/x/sys/windows"
)

var reopenTusHandle = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

func lockTusFile(file *os.File, method string) (*os.File, error) {
	locked := file
	if method == http.MethodDelete || method == http.MethodPost {
		// Go's default Windows handle does not share delete access. Reopen the
		// already scope-checked object by handle so it can be unlinked while
		// the lock is held, without resolving its path a second time.
		handle, _, err := reopenTusHandle.Call(file.Fd(), windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, 0)
		if handle == uintptr(windows.InvalidHandle) {
			return nil, err
		}
		locked = os.NewFile(handle, file.Name())
	}
	// Windows byte-range locks are mandatory. Use one byte beyond all
	// normal file contents so ordinary downloads are unaffected.
	where := windows.Overlapped{Offset: 0xfffffffe, OffsetHigh: 0x7fffffff}
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if method != http.MethodHead && method != http.MethodGet {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := windows.LockFileEx(windows.Handle(locked.Fd()), flags, 0, 1, 0, &where)
	if err != nil {
		if locked != file {
			_ = locked.Close()
		}
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, errTusBusy
		}
		return nil, err
	}
	return locked, nil
}
