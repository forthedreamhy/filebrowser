package img

import (
	"runtime"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestCgroupMemoryLimit(t *testing.T) {
	const (
		proc = "proc/self/cgroup"
		v2   = "sys/fs/cgroup/memory.max"
		v1   = "sys/fs/cgroup/memory/memory.limit_in_bytes"
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  int64
	}{
		{"private v2", map[string]string{proc: "0::/\n", v2: "536870912\n"}, 512 << 20},
		{"private v1", map[string]string{proc: "5:memory:/\n", v1: "268435456"}, 256 << 20},
		{"v1 combined controllers", map[string]string{
			proc: "7:cpu:/ignored\n2:cpuacct,memory:/docker/fb\n0::/\n",
			"sys/fs/cgroup/memory/docker/fb/memory.limit_in_bytes": "536870912",
			"sys/fs/cgroup/memory/docker/memory.limit_in_bytes":    "268435456",
			v1: "9223372036854771712",
		}, 256 << 20},
		{"missing proc", map[string]string{v2: "268435456"}, 256 << 20},
		{"invalid membership", map[string]string{
			proc:                 "broken\n0::/../../tmp\n4:memory_extra:/docker\n",
			"sys/tmp/memory.max": "1024",
			"sys/fs/cgroup/memory/docker/memory.limit_in_bytes": "2048",
		}, 0},
		{"unlimited", map[string]string{v2: "max\n", v1: "9223372036854771712"}, 0},
		{"malformed", map[string]string{v2: "oops", v1: "-1"}, 0},
		{"missing", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fstest.MapFS{}
			for file, data := range tc.files {
				root[file] = &fstest.MapFile{Data: []byte(data)}
			}
			require.Equal(t, tc.want, cgroupMemoryLimit(root))
		})
	}
	if runtime.GOOS != "linux" {
		require.Zero(t, containerMemoryLimit())
	}
}

func TestCgroupMemoryLimitChanges(t *testing.T) {
	group := &fstest.MapFile{Data: []byte("max")}
	parent := &fstest.MapFile{Data: []byte("536870912")}
	root := fstest.MapFS{
		"proc/self/cgroup":                              {Data: []byte("0::/app.slice/fb:preview\n")},
		"sys/fs/cgroup/app.slice/memory.max":            parent,
		"sys/fs/cgroup/app.slice/fb:preview/memory.max": group,
	}
	require.Equal(t, int64(512<<20), cgroupMemoryLimit(root))
	group.Data = []byte("268435456")
	require.Equal(t, int64(256<<20), cgroupMemoryLimit(root))
	parent.Data = []byte("134217728")
	require.Equal(t, int64(128<<20), cgroupMemoryLimit(root))
	parent.Data, group.Data = []byte("max"), []byte("max")
	require.Zero(t, cgroupMemoryLimit(root))
}
