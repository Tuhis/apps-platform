package homeworker

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Tuhis/apps-platform/internal/files"
)

var (
	layoutRE = regexp.MustCompile(`^(\./)?(name|index\.json|oci-layout|blobs/sha256/[0-9a-f]{64})$`)
	refRE    = regexp.MustCompile(`^[a-z0-9]+([._/-][a-z0-9]+)*:[A-Za-z0-9._-]{1,100}$`)
)

// Prepare takes an image for builds to begin with in the place of another: a tar of
// an OCI layout, with the other's name in the file `name`. It is checked here once,
// because a build with an image that is incomplete would fail. Without one, builds only
// take longer.
func (w *Worker) Prepare(in io.Reader) (ref string, err error) {
	tmp, err := os.MkdirTemp(w.path("tmp"), "prepared-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	layout := filepath.Join(tmp, "layout")
	if err := os.MkdirAll(filepath.Join(layout, "blobs", "sha256"), 0o755); err != nil {
		return "", err
	}
	blobs := map[string]bool{}
	for t := tar.NewReader(in); ; {
		h, err := t.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return "", err
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag != tar.TypeReg || !layoutRE.MatchString(name) {
			return "", fmt.Errorf("unexpected %.80q in the image", h.Name)
		}
		f, err := os.OpenFile(filepath.Join(layout, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return "", err
		}
		hash := sha256.New()
		_, err = io.Copy(io.MultiWriter(f, hash), t)
		if err := errors.Join(err, f.Close()); err != nil {
			return "", err
		}
		if strings.HasPrefix(name, "blobs/") {
			if got := fmt.Sprintf("%x", hash.Sum(nil)); got != filepath.Base(name) {
				return "", fmt.Errorf("%s is damaged", name)
			}
			blobs["sha256:"+filepath.Base(name)] = true
		}
	}
	b, err := os.ReadFile(filepath.Join(layout, "name"))
	ref = strings.TrimSpace(string(b))
	if err != nil || !refRE.MatchString(ref) {
		return "", errors.New("it doesn't say which image it stands for")
	}
	digest, err := complete(layout, blobs)
	if err != nil {
		return "", err
	}
	if err := errors.Join(os.Rename(filepath.Join(layout, "name"), filepath.Join(tmp, "name")), files.WriteFile(filepath.Join(tmp, "name"), []byte(ref), 0o644),
		files.WriteFile(filepath.Join(tmp, "digest"), []byte(digest), 0o644), os.Chmod(tmp, 0o755)); err != nil {
		return "", err
	}
	w.builds.Lock() // none reads it now
	defer w.builds.Unlock()
	place := w.path("prepared", fmt.Sprintf("%x", sha256.Sum256([]byte(ref)))[:16])
	if err := errors.Join(os.RemoveAll(place), os.Rename(tmp, place)); err != nil {
		return "", err
	}
	return ref, nil
}

// complete returns the digest of the image's manifest, if all that it names is there.
func complete(layout string, blobs map[string]bool) (string, error) {
	type descriptor struct{ Digest string }
	var index struct{ Manifests []descriptor }
	if err := files.ReadJSON(filepath.Join(layout, "index.json"), &index); err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(layout, "oci-layout")); err != nil || len(index.Manifests) != 1 || !blobs[index.Manifests[0].Digest] {
		return "", errors.New("this isn't an OCI layout with one image")
	}
	// An index can name others, with what is known about how the image was made.
	todo, images := []string{index.Manifests[0].Digest}, 0
	for len(todo) > 0 {
		digest := todo[0]
		todo = todo[1:]
		b, err := os.ReadFile(filepath.Join(layout, "blobs", "sha256", strings.TrimPrefix(digest, "sha256:")))
		if err != nil {
			return "", err
		}
		var one struct {
			Manifests []descriptor
			Config    descriptor
			Layers    []descriptor
		}
		if err := json.Unmarshal(b, &one); err != nil {
			return "", err
		}
		for _, d := range append(append(one.Layers, one.Manifests...), one.Config) {
			if d.Digest != "" && !blobs[d.Digest] {
				return "", fmt.Errorf("the image is incomplete: %.80q is missing", d.Digest)
			}
		}
		if one.Config.Digest != "" {
			images++
		}
		for _, d := range one.Manifests {
			todo = append(todo, d.Digest)
		}
	}
	if images == 0 {
		return "", errors.New("there is no image in it")
	}
	return index.Manifests[0].Digest, nil
}
