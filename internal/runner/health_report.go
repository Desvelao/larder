package runner

import (
	"context"
	"syscall"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

func diskUsage(name, path string) runnerapi.Disk {
	d := runnerapi.Disk{Name: name, Path: path}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		d.Error = err.Error()
		return d
	}
	d.Total, d.Free = st.Blocks*uint64(st.Bsize), st.Bavail*uint64(st.Bsize)
	return d
}

// sameFileSystem reports whether two folders share a file system, and so their
// free space. Disks of equal size are still different devices.
func sameFileSystem(a, b string) bool {
	var x, y syscall.Stat_t
	return syscall.Stat(a, &x) == nil && syscall.Stat(b, &y) == nil && x.Dev == y.Dev
}

// Health reports the server's disk space and its containers.
func (e *Engine) Health(ctx context.Context) runnerapi.Health {
	out := runnerapi.Health{Disks: []runnerapi.Disk{diskUsage("Data", e.cfg.DataDir)}, DumpDir: e.cfg.DumpDir,
		Containers: []runnerapi.ContainerState{}, DatabaseServers: []runnerapi.DatabaseServerState{}}
	if servers, err := e.hostServers(); err != nil {
		out.DatabaseServersError = err.Error()
	} else {
		for _, name := range plan.HostServerNames(servers) {
			h := servers[name]
			state := runnerapi.DatabaseServerState{Name: name, Type: h.Type}
			if err := socketPresent(h); err != nil {
				state.Error = err.Error()
			}
			out.DatabaseServers = append(out.DatabaseServers, state)
		}
	}
	// The dumps folder is listed apart only if it is on another file system.
	dumps := diskUsage("Database dumps", e.cfg.DumpDir)
	if dumps.Error == "" && !sameFileSystem(e.cfg.DataDir, e.cfg.DumpDir) {
		out.Disks = append(out.Disks, dumps)
	}
	list, err := e.docker.List(ctx)
	if err != nil {
		out.ContainersError = err.Error()
		return out
	}
	for _, c := range list {
		out.Containers = append(out.Containers, runnerapi.ContainerState{
			Name: c.Name, Image: c.Image, State: c.State, Status: c.Status})
	}
	return out
}
