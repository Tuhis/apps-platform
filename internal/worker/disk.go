package worker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Tuhis/apps-platform/internal/files"
)

// Disk space is counted with everything an app causes: its data, the copies from
// before deploys, and its images (docs/07-resource-limits.md, D6, D7 and D17).

// DiskSpeed is what a group may do on each of the two disks, in a second.
type DiskSpeed struct {
	ReadBytes, WriteBytes, ReadOps, WriteOps int64
}

func (w *Worker) speed(s DiskSpeed) (properties []string) {
	for _, disk := range []string{w.cfg.AppData, w.cfg.Scratch} {
		for name, n := range map[string]int64{
			"IOReadBandwidthMax": s.ReadBytes, "IOWriteBandwidthMax": s.WriteBytes, "IOReadIOPSMax": s.ReadOps, "IOWriteIOPSMax": s.WriteOps,
		} {
			if n > 0 {
				properties = append(properties, fmt.Sprintf("%s=%s %d", name, disk, n))
			}
		}
	}
	slices.Sort(properties)
	return properties
}

func (w *Worker) assign(ctx context.Context, dir string, project int) error {
	return w.quota(ctx, fmt.Sprintf("project -s -p %s %d", dir, project))
}

// copies of an app's data, the oldest first.
func (w *Worker) copies(app string) ([]string, error) {
	dir := filepath.Join(w.appDir(app), "snapshots")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	made := map[string]syscall.Timespec{}
	var all []string
	for _, e := range entries {
		var s syscall.Stat_t
		path := filepath.Join(dir, e.Name())
		if err := syscall.Lstat(path, &s); err != nil {
			return nil, err
		}
		made[path] = s.Ctim // not the time of its contents, which is as old as the data
		all = append(all, path)
	}
	slices.SortFunc(all, func(a, b string) int {
		return cmp.Or(cmp.Compare(made[a].Sec, made[b].Sec), cmp.Compare(made[a].Nsec, made[b].Nsec))
	})
	return all, nil
}

// countCopies puts copies from before they were counted into their project.
func (w *Worker) countCopies(ctx context.Context, a *App) error {
	copies, err := w.copies(a.Name)
	if err != nil || len(copies) == 0 {
		return err
	}
	used, err := quotaUse(ctx, w.cfg.AppData)
	if err != nil || used[copiesTop+a.Project] > 0 {
		return err
	}
	for _, c := range copies {
		if err := w.assign(ctx, c, copiesTop+a.Project); err != nil {
			return err
		}
	}
	return nil
}

// trimCopies drops the oldest copies while they are more than twice the app's
// data limit, and never the newest, which is of version keep. It is named and not
// told by its time, because the clock can be wrong and an undo needs it.
func (w *Worker) trimCopies(ctx context.Context, a *App, limit Limits, keep int) error {
	copies, err := w.copies(a.Name)
	if err != nil {
		return err
	}
	copies = slices.DeleteFunc(copies, func(c string) bool { return c == w.snapshotDir(a.Name, keep) })
	for len(copies) > 0 {
		used, err := quotaUse(ctx, w.cfg.AppData)
		if err != nil {
			return err
		}
		if used[copiesTop+a.Project] <= 2*limit.DataMB<<20 {
			return nil
		}
		w.log.Info("dropping an old copy", "app", a.Name, "copy", filepath.Base(copies[0]))
		if err := os.RemoveAll(copies[0]); err != nil {
			return err
		}
		copies = copies[1:]
	}
	return nil
}

// outdated are the versions to drop: all but the newest few, and of those the
// oldest while their images are too large together. The running one stays, and
// the newest.
func (a *App) outdated(keep int, room int64) (drop []int) {
	versions := make([]int, 0, len(a.Versions))
	total := int64(0)
	for n, v := range a.Versions {
		versions = append(versions, n)
		total += v.Size
	}
	slices.Sort(versions)
	for i, n := range versions {
		newer := len(versions) - 1 - i
		if n == a.Current || newer == 0 {
			continue
		}
		if newer >= keep || (room > 0 && total > room) {
			drop = append(drop, n)
			total -= a.Versions[n].Size
		}
	}
	return drop
}

// binned returns what is in the trash, as apps.
func (w *Worker) binned() (apps []App) {
	all, _ := filepath.Glob(filepath.Join(w.cfg.AppData, "trash", "*", "app.json"))
	for _, f := range all {
		var a App
		if err := files.ReadJSON(f, &a); err == nil {
			apps = append(apps, a)
		}
	}
	return apps
}

func (w *Worker) trashUse(used map[int]int64) map[string]int64 {
	sizes := map[string]int64{}
	for _, a := range w.binned() {
		sizes[a.group()] += used[a.Project] + used[copiesTop+a.Project]
	}
	return sizes
}

// roomForPerson refuses a deploy if the person's apps, with it, take more disk
// space than they may. image is the new version's size, 0 before it is built.
func (w *Worker) roomForPerson(ctx context.Context, name string, asked Asked, image int64) error {
	used, err := quotaUse(ctx, w.cfg.AppData)
	if err != nil {
		return err
	}
	delete(used, 0) // what is in no project
	w.mu.Lock()
	defer w.mu.Unlock()
	me := App{Name: name, Owner: asked.Owner}
	if e := w.apps[name]; e != nil {
		me = copyApp(e.app)
		me.Owner = cmp.Or(asked.Owner, me.Owner)
	}
	limit := w.cfg.DefaultOwner
	if me.Owner != 0 {
		limit = w.owners[me.Owner].orDefault(w.cfg.DefaultOwner)
		if asked.Owner != 0 {
			limit = asked.OwnerLimits.orDefault(w.cfg.DefaultOwner)
		}
	}
	type size struct {
		name  string
		bytes int64
	}
	var sizes []size
	total := int64(0)
	add := func(name string, n int64) {
		if n > 0 {
			sizes = append(sizes, size{name, n})
			total += n
		}
	}
	for n, e := range w.apps {
		if n != name && e.app.group() == me.group() {
			add(n, e.app.disk(used))
		}
	}
	if deleted := w.trashUse(used)[me.group()]; me.Project != 0 || me.Owner != 0 {
		add("deleted apps, kept for a while", deleted)
	}
	if image > 0 {
		// What it will be once the version is in place and the oldest is gone.
		next := copyApp(me)
		next.Versions[next.Last+1] = &Version{Size: image}
		for _, n := range next.outdated(w.cfg.KeepVersions, w.cfg.AppImages) {
			delete(next.Versions, n)
		}
		data, copies := used[me.Project], used[copiesTop+me.Project]
		most := max(data, 2*me.limits(w.cfg.DefaultLimits).DataMB<<20)
		used[copiesTop+me.Project] = min(copies+data, most)
		me = next
	}
	add(name, me.disk(used))
	if total <= limit.DiskMB<<20 {
		return nil
	}
	slices.SortFunc(sizes, func(a, b size) int { return cmp.Or(cmp.Compare(b.bytes, a.bytes), strings.Compare(a.name, b.name)) })
	var largest []string
	for _, s := range sizes[:min(5, len(sizes))] {
		largest = append(largest, fmt.Sprintf("%s %s", s.name, gigabytes(s.bytes)))
	}
	return refuse(http.StatusInsufficientStorage, "your apps would use %s of the %s of disk space that a person's apps may: %s",
		gigabytes(total), gigabytes(limit.DiskMB<<20), strings.Join(largest, ", "))
}

func gigabytes(n int64) string {
	return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB"
}
