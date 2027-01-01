package run

import (
	"slices"
	"testing"
)

func TestMemoryLimits(t *testing.T) {
	files := map[string]string{
		"/sys/fs/cgroup/memory.max":                                   "max\n",
		"/sys/fs/cgroup/a/memory.max":                                 "2147483648\n",
		"/sys/fs/cgroup/a/b/memory.max":                               "max\n",
		"/sys/fs/cgroup/memory/docker/x/memory.limit_in_bytes":        "536870912\n",
		"/sys/fs/cgroup/memory/memory.limit_in_bytes":                 "9223372036854771712\n",
		"/sys/fs/cgroup/memory/elsewhere/of/it/memory.limit_in_bytes": "1\n",
	}
	read := func(name string) string { return files[name] }
	for groups, want := range map[string][]uint64{
		"0::/a/b\n":                        {2147483648},
		"0::/\n":                           nil,
		"0::/../../b\n":                    nil, // a process outside of the container's own part
		"5:cpu:/\n4:memory:/docker/x\n":    {536870912, 9223372036854771712},
		"":                                 nil,
		"nonsense\n0::/a\n1:name=systemd:": {2147483648},
	} {
		if got := limits(groups, read); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", groups, got, want)
		}
	}
	if memory() == 0 {
		t.Error("this computer has no memory")
	}
}
