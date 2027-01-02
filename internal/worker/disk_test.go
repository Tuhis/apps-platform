package worker

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
)

func TestOutdatedVersions(t *testing.T) {
	const gb = 1 << 30
	versions := func(sizes map[int]int64) map[int]*Version {
		v := map[int]*Version{}
		for n, size := range sizes {
			v[n] = &Version{Size: size}
		}
		return v
	}
	for name, test := range map[string]struct {
		current int
		sizes   map[int]int64
		want    []int
	}{
		"three small ones":              {3, map[int]int64{1: 1, 2: 1, 3: 1}, nil},
		"a fourth":                      {4, map[int]int64{1: 1, 2: 1, 3: 1, 4: 1}, []int{1}},
		"three large ones":              {3, map[int]int64{1: 2 * gb, 2: gb, 3: gb}, []int{1}},
		"the running one is the oldest": {1, map[int]int64{1: 2 * gb, 2: gb, 3: gb}, []int{2}},
		"two that are too large":        {1, map[int]int64{1: 2 * gb, 2: 2 * gb}, nil},
	} {
		a := App{Current: test.current, Versions: versions(test.sizes)}
		if got := a.outdated(3, 3*gb); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: %v, not %v", name, got, test.want)
		}
	}
}

func TestOldCopiesGoFirstAndTheNewestStays(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	for _, v := range []int{3, 2, 1} { // the clock was set back: 2 is the newest
		os.MkdirAll(w.snapshotDir("poll", v), 0o700)
		time.Sleep(5 * time.Millisecond)
	}
	// 1200 MB in copies while there are two or more, and the limit is 500.
	script := "#!/bin/sh\necho '#1001001 1228800 0 0 00 [--------]'\n"
	os.WriteFile(filepath.Join(w.cfg.AppData, "bin/xfs_quota"), []byte(script), 0o755)
	a := w.appStates()[0]
	if err := w.trimCopies(t.Context(), &a, Limits{DataMB: 700}, 2); err != nil {
		t.Fatal(err)
	}
	if left, _ := w.copies("poll"); len(left) != 3 {
		t.Errorf("under the limit, %v are left", left)
	}
	if err := w.trimCopies(t.Context(), &a, Limits{DataMB: 500}, 2); err != nil {
		t.Fatal(err)
	}
	if left, _ := w.copies("poll"); !slices.Equal(left, []string{w.snapshotDir("poll", 2)}) {
		t.Errorf("%v are left", left)
	}
}

func TestAPersonsDiskSpace(t *testing.T) {
	const kib = "1048576" // 1 GB
	w, _, _ := testWorker(t, func(a *App) {
		a.Owner = 7
		a.Versions[1].Size = 1 << 30
		delete(a.Versions, 2)
	})
	w.cfg.AppImages = 3 << 30
	w.apps["other"] = &entry{app: App{Name: "other", Project: 1002, Owner: 7, Versions: map[int]*Version{}}}
	w.apps["stranger"] = &entry{app: App{Name: "stranger", Project: 1003, Owner: 8, Versions: map[int]*Version{}}}
	bin := filepath.Join(w.cfg.AppData, "trash/gone-1")
	os.Mkdir(bin, 0o700)
	files.WriteJSON(filepath.Join(bin, "app.json"), App{Name: "gone", Project: 1004, Owner: 7})
	quotaReport(t, w, "#0 99999999 0 0 0\n#1001 "+kib+" 0 0 0\n#1001001 "+kib+" 0 0 0\n#1002 "+kib+" 0 0 0\n#1003 99999999 0 0 0\n#1004 "+kib+" 0 0 0")
	// In all 5 GB: poll's data, copies and image, other's data, and the deleted.
	try := func(app string, owner int, gb, image int64) error {
		return w.roomForPerson(t.Context(), app, Asked{Owner: owner, OwnerLimits: OwnerLimits{DiskMB: gb << 10}}, image)
	}
	if err := try("poll", 7, 5, 0); err != nil {
		t.Error(err)
	}
	err := try("poll", 7, 4, 0)
	if !isUserError(err) || !strings.Contains(err.Error(), "5.0 GB of the 4.0 GB") || !strings.Contains(err.Error(), "poll 3.0 GB") ||
		!strings.Contains(err.Error(), "deleted apps") || strings.Contains(err.Error(), "stranger") {
		t.Errorf("got %v", err)
	}
	// The new image and one more copy, of which twice 500 MB stay at most, or
	// one: what there is, is 1 GB already.
	if err := try("poll", 7, 6, 1<<30); err != nil {
		t.Error(err)
	}
	if err := try("poll", 7, 5, 1<<30); !isUserError(err) {
		t.Errorf("got %v", err)
	}
	if err := try("new", 9, 1, 0); err != nil {
		t.Errorf("someone else's first app: %v", err)
	}
	var r report
	if err := w.look(t.Context()); err != nil {
		t.Fatal(err)
	}
	ask(t, w, "/v1/usage", 200, &r)
	if r.Owners[0].Disk != 5<<30 {
		t.Errorf("the person's disk space is %d", r.Owners[0].Disk)
	}
}
