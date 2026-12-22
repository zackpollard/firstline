package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
	"golang.org/x/sys/unix"
)

func (h host) poolStates() (string, error) {
	dir := filepath.Join(h.root, "proc/spl/kstat/zfs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		state, err := os.ReadFile(filepath.Join(dir, entry.Name(), "state"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return out.String(), err
		}
		fmt.Fprintf(&out, "%s: %s\n", entry.Name(), strings.TrimSpace(string(state)))
	}
	if out.Len() == 0 {
		out.WriteString("No pool states found. ")
	}
	return out.String() + "Disks and errors need zpool.", nil
}

var mountEscape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

type mount struct{ point, kind, device, source string }

func (h host) diskUsage(ctx context.Context) (string, error) {
	data, err := os.ReadFile(filepath.Join(h.root, "proc/1/mountinfo"))
	if os.IsNotExist(err) {
		return "/ (unknown): " + h.filesystemUsage(ctx, mount{point: "/"}), nil
	}
	if err != nil {
		return "", err
	}
	var out strings.Builder
	var order []string
	mounts := map[string][]mount{} // by filesystem, and by pool for ZFS
	for line := range strings.Lines(string(data)) {
		left, right, ok := strings.Cut(line, " - ")
		m, f := strings.Fields(left), strings.Fields(right)
		if !ok || len(m) < 5 || len(f) < 2 {
			continue
		}
		v := mount{point: mountEscape.Replace(m[4]), kind: f[0], device: m[2], source: mountEscape.Replace(f[1])}
		key := v.device
		switch v.kind {
		case "proc", "sysfs", "tmpfs", "devtmpfs", "devpts", "cgroup", "cgroup2", "overlay", "fuse.overlayfs", "fuse.fuse-overlayfs", "fuse.portal", "fuse.gvfsd-fuse",
			"nsfs", "securityfs", "configfs", "pstore", "debugfs", "tracefs", "bpf", "mqueue", "hugetlbfs", "autofs", "binfmt_misc", "fusectl", "ramfs", "efivarfs", "rpc_pipefs", "squashfs", "selinuxfs", "resctrl":
			continue
		case "nfs", "nfs4", "smb", "fuse.ceph", "fuse.smbnetfs", "fuse.curlftpfs", "lustre",
			"cifs", "smb3", "smbfs", "ceph", "glusterfs", "fuse.glusterfs", "fuse.sshfs", "sshfs", "9p", "afs", "davfs", "fuse.rclone", "fuse.s3fs", "fuse.davfs":
			fmt.Fprintf(&out, "%s (%s): network filesystem skipped\n", v.point, v.kind)
			continue
		case "zfs":
			key = "zfs " + v.pool()
		}
		if mounts[key] == nil {
			order = append(order, key)
		}
		if v.kind == "zfs" && v.source == v.pool() {
			mounts[key] = slices.Insert(mounts[key], 0, v) // no other dataset's quota applies to the pool's own
		} else {
			mounts[key] = append(mounts[key], v)
		}
	}
	for _, key := range order {
		shown, usage := mounts[key][0], notVisible
		for _, v := range mounts[key] {
			if found := h.filesystemUsage(ctx, v); found != notVisible {
				shown, usage = v, found
				break
			}
		}
		if usage == "" {
			continue
		}
		kind := shown.kind
		if kind == "zfs" {
			kind = key
		}
		fmt.Fprintf(&out, "%s (%s): %s\n", shown.point, kind, usage)
		if ctx.Err() != nil {
			return out.String(), ctx.Err()
		}
	}
	return out.String(), nil
}

func (m mount) pool() string {
	pool, _, _ := strings.Cut(m.source, "/")
	return pool
}

const notVisible = "not visible"

// A stalled filesystem can keep a thread in the kernel even after cancellation. Later calls
// wait for the same probe, so each mount keeps one thread at most and holds up no other.
var probes singleflight.Group

func (h host) filesystemUsage(ctx context.Context, m mount) string {
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	path := filepath.Join(h.root, m.point)
	probe := probes.DoChan(m.device+" "+path, func() (any, error) { return m.usage(path), nil })
	select {
	case done := <-probe:
		return done.Val.(string)
	case <-ctx.Done():
		return "timed out"
	}
}

var fstatfs = unix.Fstatfs // tests replace it

// usage opens the path once, so that the filesystem it checks is the one it measures.
func (m mount) usage(path string) string {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return notVisible
	}
	defer unix.Close(fd) //nolint:errcheck // nothing was written
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || m.device != "" && m.device != fmt.Sprintf("%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev)) {
		return notVisible
	}
	var fs unix.Statfs_t
	if fstatfs(fd, &fs) != nil {
		return notVisible
	}
	if fs.Blocks == 0 {
		return "" // it stores nothing, such as nfsd's control files
	}
	free := fs.Bavail * uint64(fs.Bsize)
	if m.kind == "zfs" {
		// ZFS counts only what this dataset refers to as used, so a full pool can look empty.
		if m.source == m.pool() {
			return fmt.Sprintf("%d bytes free in the pool, apart from what's reserved", free)
		}
		return fmt.Sprintf("%d bytes free in %s. A quota or reservation can make the pool's free space different", free, m.source)
	}
	used := float64(fs.Blocks - fs.Bfree)
	line := fmt.Sprintf("%d bytes total, %d free, %.1f%% used", fs.Blocks*uint64(fs.Bsize), free, 100*used/max(1, used+float64(fs.Bavail)))
	if fs.Files > 0 && float64(fs.Ffree) <= 0.1*float64(fs.Files) {
		line += fmt.Sprintf(", %d of %d inodes free", fs.Ffree, fs.Files)
	}
	return line
}
