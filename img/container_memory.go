package img

import (
	"io/fs"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
)

// containerMemoryLimit returns the smallest visible hard limit in bytes, or
// zero when unlimited or unavailable. Re-read it to honor live quota changes.
func containerMemoryLimit() int64 {
	if runtime.GOOS != "linux" {
		return 0
	}
	return cgroupMemoryLimit(os.DirFS("/"))
}

func cgroupMemoryLimit(root fs.FS) int64 {
	// A private cgroup namespace can expose the container at the mount root.
	// Also check the roots when /proc/self/cgroup is unavailable.
	v1, v2 := "/", "/"
	data, _ := fs.ReadFile(root, "proc/self/cgroup")
	for line := range strings.Lines(string(data)) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), ":", 3)
		if len(fields) != 3 || !path.IsAbs(fields[2]) || path.Clean(fields[2]) != fields[2] {
			continue
		}
		switch {
		case fields[0] == "0" && fields[1] == "":
			v2 = fields[2]
		case strings.Contains(","+fields[1]+",", ",memory,"):
			v1 = fields[2]
		}
	}

	var limit int64
	for _, c := range []struct{ mount, group, file string }{
		{"sys/fs/cgroup", v2, "memory.max"},
		{"sys/fs/cgroup/memory", v1, "memory.limit_in_bytes"},
	} {
		for dir := c.group; ; dir = path.Dir(dir) {
			raw, err := fs.ReadFile(root, path.Join(c.mount, dir, c.file))
			if err == nil {
				// v2 uses "max", v1 uses a page-aligned value near MaxInt64.
				n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
				if err == nil && n > 0 && n < 1<<60 && (limit == 0 || n < limit) {
					limit = n
				}
			}
			if dir == "/" {
				break
			}
		}
	}
	return limit
}
