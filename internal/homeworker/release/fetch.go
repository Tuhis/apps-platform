package release

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/homeworker"
)

const (
	listName      = "release.json"
	signatureName = "release.sigstore.json"
	maxFile       = 1 << 30
	spare         = 1 << 30 // bytes that stay free on the disk
	stalled       = time.Minute
)

// A list is what GitHub signs: the version, and what belongs to it.
type list struct {
	Version string          `json:"version"`
	Files   map[string]file `json:"files"`
}

type file struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// What the archive of each kind of processor has in it, and nothing else. cmd/home-worker/
// release.sh makes it.
var contents = []string{"apps-home", "apps-home-verify", "apps-home.service", "apps-home-update.service", "apps-home-update.timer"}

var versionRE = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)

// higher says whether a is a later version than b. What isn't a version is before all.
func higher(a, b string) bool {
	x, y := versionRE.FindStringSubmatch(a), versionRE.FindStringSubmatch(b)
	if x == nil || y == nil {
		return x != nil
	}
	return slices.CompareFunc(x[1:], y[1:], func(a, b string) int {
		n, _ := strconv.Atoi(a)
		m, _ := strconv.Atoi(b)
		return n - m
	}) > 0
}

// get begins a download, which ends if nothing comes for a while.
func (u *Updater) get(ctx context.Context, url string) (io.ReadCloser, error) {
	ctx, stop := context.WithCancelCause(ctx)
	late := time.AfterFunc(stalled, func() { stop(errors.New("nothing came for a minute")) })
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		stop(nil)
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err == nil && res.StatusCode != http.StatusOK {
		res.Body.Close()
		err = errors.New(res.Status)
	}
	if err != nil {
		stop(nil)
		return nil, fmt.Errorf("downloading %s: %w", url, err)
	}
	return &download{res.Body, ctx, late, stop}, nil
}

type download struct {
	io.ReadCloser
	ctx  context.Context
	late *time.Timer
	stop context.CancelCauseFunc
}

func (d *download) Read(p []byte) (int, error) {
	n, err := d.ReadCloser.Read(p)
	if n > 0 {
		d.late.Reset(stalled)
	}
	if err != nil && err != io.EOF {
		err = context.Cause(d.ctx)
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
	}
	return n, err
}

func (d *download) Close() error {
	d.late.Stop()
	d.stop(nil)
	return d.ReadCloser.Close()
}

func (u *Updater) small(ctx context.Context, url string) ([]byte, error) {
	in, err := u.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	b, err := io.ReadAll(io.LimitReader(in, 4<<20+1))
	if err == nil && len(b) > 4<<20 {
		err = errors.New("it is too large")
	}
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", url, err)
	}
	return b, nil
}

// newest asks GitHub which versions there are. The answer isn't signed: who changes it on
// the way can hide a version, and install none.
func (u *Updater) newest(ctx context.Context) (string, error) {
	b, err := u.small(ctx, u.Tags)
	if err != nil {
		return "", err
	}
	var all []struct{ Ref string }
	if err := json.Unmarshal(b, &all); err != nil {
		return "", fmt.Errorf("GitHub's list of versions: %w", err)
	}
	newest := ""
	for _, r := range all {
		if v := r.Ref[strings.LastIndex(r.Ref, "/v")+1:]; len(v) > 1 && higher(v[1:], newest) {
			newest = v[1:]
		}
	}
	if newest == "" {
		return "", errors.New("GitHub knows of no version")
	}
	return newest, nil
}

// fetch downloads a version into a directory of its own, after which all of it has been
// checked. verifier is the program that checks the signature, of the version before.
func (u *Updater) fetch(ctx context.Context, version, verifier string) (err error) {
	tmp := filepath.Join(u.Lib, ".new")
	if err := errors.Join(os.RemoveAll(tmp), os.MkdirAll(tmp, 0o755)); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	from := u.Files + version + "/"
	for _, name := range []string{listName, signatureName} {
		b, err := u.small(ctx, from+name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tmp, name), b, 0o644); err != nil {
			return err
		}
	}
	// Nothing in the list is looked at before.
	cmd := exec.CommandContext(ctx, verifier, filepath.Join(tmp, listName), filepath.Join(tmp, signatureName))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("version %s isn't rightly signed: %w: %.1000s", version, err, out)
	}
	l := &list{}
	if err := files.ReadJSON(filepath.Join(tmp, listName), l); err != nil {
		return err
	}
	// An old release is rightly signed too, and could be offered as a new one.
	if l.Version != version {
		return fmt.Errorf("version %s was asked for, and what came is %q", version, l.Version)
	}
	programs, image := "apps-home-"+u.Arch+".tar.gz", "go-"+u.Arch+".tar"
	p, ok := l.Files[programs]
	g, ok2 := l.Files[image]
	if !ok || !ok2 {
		return fmt.Errorf("version %s has nothing for this kind of processor, %s", version, u.Arch)
	}
	if err := u.room(4 * (p.Size + g.Size)); err != nil { // packed and unpacked
		return err
	}
	archive := filepath.Join(tmp, programs)
	if err := u.download(ctx, from+programs, archive, p); err != nil {
		return err
	}
	if err := errors.Join(extract(archive, tmp), os.Remove(archive)); err != nil {
		return err
	}
	if err := u.image(ctx, from+image, image, g, tmp); err != nil {
		return err
	}
	syscall.Sync() // a version that lost a part in a power cut would look whole
	place := filepath.Join(u.Lib, version)
	return errors.Join(os.RemoveAll(place), os.Rename(tmp, place), files.SyncDir(u.Lib))
}

// image puts Go's image into place. Most versions have the same as the one before.
func (u *Updater) image(ctx context.Context, url, name string, want file, to string) error {
	old, before := &list{}, filepath.Join(u.Lib, u.proven())
	if files.ReadJSON(filepath.Join(before, listName), old) == nil && old.Files[name] == want {
		if exec.CommandContext(ctx, "cp", "-al", filepath.Join(before, "prepared"), filepath.Join(to, "prepared")).Run() == nil {
			return nil
		}
		if err := os.RemoveAll(filepath.Join(to, "prepared")); err != nil {
			return err
		}
	}
	tar := filepath.Join(to, name)
	if err := u.download(ctx, url, tar, want); err != nil {
		return err
	}
	f, err := os.Open(tar)
	if err != nil {
		return err
	}
	defer f.Close()
	return errors.Join(homeworker.Unpack(f, filepath.Join(to, "prepared")), os.Remove(tar))
}

func (u *Updater) room(need int64) error {
	var s syscall.Statfs_t
	if err := syscall.Statfs(u.Lib, &s); err != nil {
		return err
	}
	if free := int64(s.Bavail) * int64(s.Bsize); need < 0 || free < need+spare {
		return fmt.Errorf("there is too little room on the disk: %d MB are free, and it takes %d MB", free>>20, (need+spare)>>20)
	}
	return nil
}

func (u *Updater) download(ctx context.Context, url, to string, want file) error {
	if want.Size <= 0 || want.Size > maxFile {
		return fmt.Errorf("%s can't have %d bytes", filepath.Base(to), want.Size)
	}
	in, err := u.get(ctx, url)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.Create(to)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), io.LimitReader(in, want.Size+1))
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	if got := fmt.Sprintf("%x", sum.Sum(nil)); n != want.Size || got != want.SHA256 {
		return fmt.Errorf("%s isn't the file that was signed", url)
	}
	return nil
}

func extract(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	missing := slices.Clone(contents)
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		i := slices.Index(missing, h.Name)
		if i < 0 || h.Typeflag != tar.TypeReg {
			return fmt.Errorf("unexpected %.80q in the release", h.Name)
		}
		missing = slices.Delete(missing, i, i+1)
		mode := os.FileMode(0o644)
		if !strings.Contains(h.Name, ".") {
			mode = 0o755
		}
		out, err := os.OpenFile(filepath.Join(dir, h.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(t, maxFile))
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the release lacks %s", strings.Join(missing, " and "))
	}
	return nil
}
