package worker

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
)

// Each app has a systemd slice of its own, and so has each person, around the
// slices of their apps:
//
//	apps.slice / apps-u7.slice / apps-u7-a1001.slice / the container
//
// Limits are set on the slice before the container starts in it. It stays when
// the container goes, with its counters. Every "-" in a slice's name is a level,
// so the names are made of numbers: the person's and the app's quota project.

const (
	allApps   = "apps.slice"
	maxPIDs   = 256
	copiesTop = 1_000_000 // an app's copies are project copiesTop + its own
)

func (a *App) group() string {
	if a.Owner == 0 { // the publisher hasn't said whose it is
		return fmt.Sprintf("apps-x%d", a.Project)
	}
	return fmt.Sprintf("apps-u%d", a.Owner)
}

func (a *App) slice() string { return fmt.Sprintf("%s-a%d.slice", a.group(), a.Project) }

func (w *Worker) allDir() string         { return filepath.Join(w.cfg.Cgroups, allApps) }
func (w *Worker) groupDir(a *App) string { return filepath.Join(w.allDir(), a.group()+".slice") }
func (w *Worker) sliceDir(a *App) string { return filepath.Join(w.groupDir(a), a.slice()) }

// memoryCeiling is where the kernel ends an app by itself. Its limit is somewhat
// lower, and there the worker ends it. Between the two the kernel slows it down:
// memory with what it has written to files, and the disk hasn't taken yet, comes
// back if the app waits. Without that room, an app that writes faster than its
// disk speed would be ended for memory.
func (l Limits) memoryCeiling() int64 { return l.MemoryMB<<20 + max(l.MemoryMB<<17, 32<<20) }

// confine makes the app's slice and sets its limits. They hold at once, also for
// a container that runs in it. They are lost with a reboot, like the slice.
func (w *Worker) confine(ctx context.Context, a *App, l Limits) error {
	low, high, ceiling := w.groupLimits(a)
	group := []string{"CPUWeight=100", fmt.Sprintf("MemoryLow=%d", low)}
	if ceiling > 0 {
		group = append(group, fmt.Sprintf("MemoryHigh=%d", high), fmt.Sprintf("MemoryMax=%d", ceiling))
	}
	if err := w.slice(ctx, a.group()+".slice", group...); err != nil {
		return err
	}
	err := w.slice(ctx, a.slice(), append(w.speed(w.cfg.AppSpeed), "CPUWeight=100", fmt.Sprintf("MemoryLow=%d", w.cfg.Promise),
		fmt.Sprintf("MemoryHigh=%dM", l.MemoryMB), fmt.Sprintf("MemoryMax=%d", l.memoryCeiling()), "MemorySwapMax=0",
		fmt.Sprintf("CPUQuota=%.1f%%", float64(l.MilliCPU)/10),
		fmt.Sprintf("TasksMax=%d", maxPIDs), "IOAccounting=yes")...)
	if err == nil {
		w.mu.Lock()
		w.applied[a.slice()] = true
		w.mu.Unlock()
	}
	return err
}

func (w *Worker) slice(ctx context.Context, name string, properties ...string) error {
	if err := run(ctx, "systemctl", append([]string{"set-property", "--runtime", name}, properties...)...); err != nil {
		return err
	}
	return run(ctx, "systemctl", "start", name)
}

// enforce makes the limits of a running app what they should be, without a
// restart.
func (w *Worker) enforce(ctx context.Context, a *App, c *docker.Container) error {
	l := a.limits(w.cfg.DefaultLimits)
	if c.HostConfig.CgroupParent == a.slice() && !w.confined(a, l) {
		if err := w.confine(ctx, a, l); err != nil {
			return err
		}
	}
	memory, cpu := l.memoryCeiling(), l.MilliCPU*1e6
	if c.HostConfig.Memory == memory && c.HostConfig.NanoCpus == cpu {
		return nil
	}
	return w.docker.Call(ctx, "POST", "/containers/"+containerName(a.Name)+"/update",
		m{"Memory": memory, "MemorySwap": memory, "NanoCpus": cpu}, nil)
}

// SetLimits changes an app's limits and its owner's at once. Only a new owner
// restarts it.
func (w *Worker) SetLimits(ctx context.Context, name string, asked Asked) error {
	if err := w.check(asked); err != nil {
		return err
	}
	return w.locked(ctx, name, func(e *entry, a App) error {
		old, next := a.limits(w.cfg.DefaultLimits), asked.Limits.orDefault(w.cfg.DefaultLimits)
		if used := memoryOf(w.sliceDir(&a)); next.MemoryMB < old.MemoryMB && next.MemoryMB<<20 < used {
			return refuse(http.StatusConflict, "the app uses %d MB of memory now, so a limit of %d MB would end it", used>>20, next.MemoryMB)
		}
		if asked.Owner != 0 {
			to := App{Owner: asked.Owner}
			_, now, _ := w.groupLimits(&to)
			most := asked.OwnerLimits.orDefault(w.cfg.DefaultOwner).MemoryMB
			if used := memoryOf(w.groupDir(&to)); most<<20 < now && most<<20 < used {
				return refuse(http.StatusConflict, "the person's apps use %d MB of memory now, so a limit of %d MB would end one", used>>20, most)
			}
		}
		w.mu.Lock()
		err := w.setOwner(asked)
		if e.deploy != nil && !e.deploy.done() {
			e.deploy.asked = asked // or it would bring back what was true when it began
		}
		w.mu.Unlock()
		if err != nil {
			return err
		}
		if err := w.update(e, func(a *App) {
			a.Set = &asked.Limits
			if asked.Owner != 0 {
				a.Owner = asked.Owner
			}
		}); err != nil {
			return err
		}
		now := w.get(e)
		if err := w.applyQuota(ctx, &now, next); err != nil {
			return err
		}
		if err := w.settle(ctx, e); err != nil {
			return err
		}
		if a.Owner == now.Owner {
			return nil
		}
		w.dropSlice(ctx, &a)
		if now.Current == 0 || now.Stopped {
			return nil
		}
		return w.waitReady(ctx, now)
	})
}

func (w *Worker) ownersFile() string { return filepath.Join(w.cfg.AppData, "owners.json") }

// setOwner keeps a person's limits. Call it with w.mu held.
func (w *Worker) setOwner(asked Asked) error {
	if asked.Owner == 0 || w.owners[asked.Owner] == asked.OwnerLimits {
		return nil
	}
	next := maps.Clone(w.owners)
	next[asked.Owner] = asked.OwnerLimits
	if err := files.WriteJSON(w.ownersFile(), next); err != nil {
		return err
	}
	w.owners = next
	return nil
}

// dropSlice removes the slice of an app that is gone or has moved. The person's
// stays: another app may be on its way into it.
func (w *Worker) dropSlice(ctx context.Context, a *App) {
	if err := run(ctx, "systemctl", "stop", a.slice()); err != nil {
		w.log.Warn("removing a slice", "slice", a.slice(), "err", err)
	}
}

// confined says whether the slices of the app and its owner have their limits. A
// reboot loses them, and the owner's change with their apps.
func (w *Worker) confined(a *App, l Limits) bool {
	w.mu.Lock()
	applied := w.applied[a.slice()] // by this worker, whose config may be new
	w.mu.Unlock()
	if !applied {
		return false
	}
	low, high, _ := w.groupLimits(a)
	if number64(filepath.Join(w.groupDir(a), "memory.low")) != low || number64(filepath.Join(w.groupDir(a), "memory.high")) != high {
		return false
	}
	cpu, _ := os.ReadFile(filepath.Join(w.sliceDir(a), "cpu.max"))
	return number64(filepath.Join(w.sliceDir(a), "memory.max")) == l.memoryCeiling() &&
		number64(filepath.Join(w.sliceDir(a), "memory.high")) == l.MemoryMB<<20 &&
		string(cpu) == fmt.Sprintf("%d 100000\n", l.MilliCPU*100)
}
