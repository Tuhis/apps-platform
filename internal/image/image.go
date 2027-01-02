// Package image checks what a build made before Docker gets it.
package image

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// The image comes out of a sandbox that ran a friend's build, so it may not be
// what BuildKit would have written. Docker would accept an archive with several
// images and any names in it, and a name can replace another app's image or the
// builder's. It would also unpack a small layer to any size. Filter passes
// the archive on to Docker while reading it, and fails before the end if it is
// anything but one nameless image that is complete in itself and at most Max
// bytes large when unpacked. Docker discards an archive that breaks off.
type Filter struct {
	Max      int64 // bytes in total
	MaxFiles int
	ID       string // valid once Copy has returned without an error
	Config   string // the same. Docker without containerd's store goes by this one

	out   *tar.Writer
	blobs map[string]blob // by digest
}

type blob struct {
	json  []byte // or nil, for a layer
	size  int64  // of a layer, unpacked
	files int
}

var (
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	blobRE   = regexp.MustCompile(`^blobs/sha256/[0-9a-f]{64}$`)
)

var (
	ErrNone = errors.New("the build produced no image")
)

const (
	maxMetadata = 1 << 20
	maxEntries  = 500     // of the archive
	maxLayers   = 127     // as Docker
	MaxFiles    = 500_000 // in all layers, directories included: they take inodes
)

// The device files that base images of some distributions have, by major and
// minor number. gVisor has its own of these.
var plainDevices = map[[2]int64]bool{
	{1, 3}: true, // null
	{1, 5}: true, // zero
	{1, 7}: true, // full
	{1, 8}: true, // random
	{1, 9}: true, // urandom
	{4, 0}: true, // tty0
	{5, 0}: true, // tty
	{5, 1}: true, // console
	{5, 2}: true, // ptmx
}

// Copy leaves out the end of the archive, so that Docker doesn't take the image
// yet. Finish adds it.
func (f *Filter) Copy(dst io.Writer, src io.Reader) error {
	limited := &io.LimitedReader{R: src, N: f.Max + 1}
	in := tar.NewReader(limited)
	f.out = tar.NewWriter(dst)
	f.blobs = map[string]blob{}
	seen := map[string]bool{}
	total := int64(0)
	for {
		h, err := in.Next()
		if limited.N <= 0 {
			return f.tooLarge()
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("reading the image: %w", err)
		}
		name := strings.TrimSuffix(h.Name, "/")
		if len(seen) >= maxEntries || seen[name] {
			return fmt.Errorf("unexpected entry %.80q in the image", h.Name)
		}
		seen[name] = true
		if h.Typeflag == tar.TypeDir && (name == "blobs" || name == "blobs/sha256") {
			if err := f.out.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o755}); err != nil {
				return err
			}
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return fmt.Errorf("unexpected entry %.80q in the image", h.Name)
		}
		// Not the same as what is read: a sparse file claims zeros that aren't
		// in the archive, and the reader makes them up.
		if total += h.Size; total > f.Max || total < 0 {
			return f.tooLarge()
		}
		// A new header, so that nothing odd in the old one gets through.
		if err := f.out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o444, Size: h.Size}); err != nil {
			return err
		}
		if blobRE.MatchString(name) {
			err = f.blob("sha256:"+filepath.Base(name), io.TeeReader(in, f.out))
		} else {
			err = f.metadata(name, h.Size, io.TeeReader(in, f.out))
		}
		if limited.N <= 0 {
			return f.tooLarge()
		}
		if err != nil {
			return err
		}
	}
	if f.ID == "" || !seen["manifest.json"] || !seen["oci-layout"] {
		return ErrNone
	}
	if err := f.checkImage(); err != nil {
		return err
	}
	// Padding is fine, up to a point.
	if n, err := io.CopyN(io.Discard, src, 1<<20); err == nil {
		return fmt.Errorf("%d bytes or more after the image", n)
	} else if err != io.EOF {
		return err
	}
	return nil
}

func (f *Filter) Finish() error { return f.out.Close() }

func (f *Filter) tooLarge() error {
	return fmt.Errorf("the image is larger than %d MB", f.Max>>20)
}

func (f *Filter) tooManyFiles() error {
	return fmt.Errorf("the image has more than %d files", f.MaxFiles)
}

func (f *Filter) metadata(name string, size int64, body io.Reader) error {
	if size > maxMetadata {
		return fmt.Errorf("%s in the image is too large", name)
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	switch name {
	case "index.json":
		return f.checkIndex(b)
	case "manifest.json":
		return checkManifest(b)
	case "oci-layout":
		// Without a valid one, Docker goes by manifest.json instead.
		var layout struct{ ImageLayoutVersion string }
		if err := strictKeys(b); err != nil {
			return err
		}
		if err := json.Unmarshal(b, &layout); err != nil || layout.ImageLayoutVersion != "1.0.0" {
			return errors.New("oci-layout: not version 1.0.0")
		}
		return nil
	}
	return fmt.Errorf("unexpected entry %.80q in the image", name)
}

// blob reads a layer, or one of the two JSON files that describe the image.
func (f *Filter) blob(digest string, body io.Reader) error {
	hash := sha256.New()
	r := bufio.NewReader(io.TeeReader(body, hash))
	start, err := r.Peek(262)
	if err != nil && err != io.EOF {
		return err
	}
	var b blob
	// A layer's first file can have a name like {{this}}.
	isTar := len(start) == 262 && string(start[257:]) == "ustar"
	if len(start) > 0 && start[0] == '{' && !isTar {
		if b.json, err = io.ReadAll(io.LimitReader(r, maxMetadata+1)); err != nil {
			return err
		}
		if len(b.json) > maxMetadata {
			return errors.New("metadata in the image is too large")
		}
	} else if b.size, b.files, err = f.layer(start[:min(4, len(start))], r); err != nil {
		return err
	}
	if got := fmt.Sprintf("sha256:%x", hash.Sum(nil)); got != digest {
		return fmt.Errorf("%s in the image is really %s", digest, got)
	}
	f.blobs[digest] = b
	return nil
}

// layer adds up what a layer unpacks to. Docker reads it with the same library.
func (f *Filter) layer(start []byte, r io.Reader) (size int64, files int, err error) {
	// Docker recognizes compression by the first bytes. A tar starts with a
	// file name, padded with zeros, and no such name looks compressed.
	for _, c := range start {
		if c != 0 && (c < ' ' || c > '~') {
			return 0, 0, errors.New("compressed layer in the image")
		}
	}
	if bytes.HasPrefix(start, []byte("BZh")) {
		return 0, 0, errors.New("compressed layer in the image")
	}
	// By hash, because the names themselves could take gigabytes.
	dirs := map[[sha256.Size]byte]bool{}
	for in := tar.NewReader(r); ; {
		h, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, 0, fmt.Errorf("reading a layer: %w", err)
		}
		if size += h.Size; size > f.Max || size < 0 {
			return 0, 0, f.tooLarge()
		}
		// Unpacking also makes the directories that a name merely implies.
		// Linux takes no longer names, and going through them takes time.
		if len(h.Name) > 4096 || strings.Count(h.Name, "/") > 100 {
			return 0, 0, fmt.Errorf("the image has a file whose path is too long: %.80q", h.Name)
		}
		if h.Typeflag == tar.TypeBlock || h.Typeflag == tar.TypeChar && !plainDevices[[2]int64{h.Devmajor, h.Devminor}] {
			return 0, 0, fmt.Errorf("the image has a device file, which an app can't use: %.80q", h.Name)
		}
		files++
		for dir := path.Dir(path.Clean(h.Name)); dir != "." && dir != "/"; dir = path.Dir(dir) {
			key := sha256.Sum256([]byte(dir))
			if dirs[key] {
				break
			}
			dirs[key] = true
			files++
		}
		if files > f.MaxFiles {
			return 0, 0, f.tooManyFiles()
		}
	}
	_, err = io.Copy(io.Discard, r)
	return size, files, err
}

// checkImage follows the index to the manifest and from there to the config and
// the layers. All must be in the archive: Docker would look for a missing one
// among what it has, which is other apps' images.
func (f *Filter) checkImage() error {
	type descriptor struct{ Digest string }
	var config struct {
		RootFS struct {
			DiffIDs []string `json:"diff_ids"`
		}
	}
	var manifest struct {
		Manifests []any
		Config    descriptor
		Layers    []descriptor
	}
	b := f.blobs[f.ID].json
	if b == nil {
		return errors.New("the image has no manifest")
	}
	if err := strictKeys(b); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &manifest); err != nil {
		return fmt.Errorf("the image's manifest: %w", err)
	}
	if manifest.Manifests != nil {
		return errors.New("the manifest is not of a single image")
	}
	b = f.blobs[manifest.Config.Digest].json
	if b == nil {
		return errors.New("the image has no config")
	}
	if err := json.Unmarshal(b, &config); err != nil {
		return fmt.Errorf("the image's config: %w", err)
	}
	if len(manifest.Layers) > maxLayers {
		return fmt.Errorf("the image has more than %d layers", maxLayers)
	}
	f.Config = manifest.Config.Digest
	// Docker unpacks a layer each time it is listed, unless it already has what
	// the config says that it unpacks to. An uncompressed one is just that.
	if len(config.RootFS.DiffIDs) != len(manifest.Layers) {
		return errors.New("the image's config doesn't match its layers")
	}
	size, files := int64(0), 0
	for i, l := range manifest.Layers {
		b, ok := f.blobs[l.Digest]
		if !ok || b.json != nil {
			return fmt.Errorf("layer %.80q is not in the image", l.Digest)
		}
		if config.RootFS.DiffIDs[i] != l.Digest {
			return errors.New("the image's config doesn't match its layers")
		}
		if size += b.size; size > f.Max {
			return f.tooLarge()
		}
		if files += b.files; files > f.MaxFiles {
			return f.tooManyFiles()
		}
	}
	return nil
}

func (f *Filter) checkIndex(b []byte) error {
	var index struct {
		Manifests []struct {
			MediaType   string            `json:"mediaType"`
			Digest      string            `json:"digest"`
			Annotations map[string]string `json:"annotations"`
		} `json:"manifests"`
	}
	if err := strictKeys(b); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &index); err != nil {
		return fmt.Errorf("index.json: %w", err)
	}
	if len(index.Manifests) != 1 {
		return fmt.Errorf("%d images instead of one", len(index.Manifests))
	}
	m := index.Manifests[0]
	if !digestRE.MatchString(m.Digest) || strings.Contains(m.MediaType, "index") || strings.Contains(m.MediaType, "list") {
		return errors.New("index.json: not a single image")
	}
	for k := range m.Annotations {
		if k != "org.opencontainers.image.created" {
			return fmt.Errorf("index.json: unexpected annotation %.80q", k)
		}
	}
	f.ID = m.Digest
	return nil
}

func checkManifest(b []byte) error {
	var images []struct{ RepoTags []string }
	if err := strictKeys(b); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &images); err != nil {
		return fmt.Errorf("manifest.json: %w", err)
	}
	if len(images) != 1 || len(images[0].RepoTags) != 0 {
		return errors.New("manifest.json: not one nameless image")
	}
	return nil
}

// strictKeys refuses JSON where a key occurs twice, also when only its case
// differs, or where something follows the value: this parser and Docker's might
// then read different things.
func strictKeys(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	var value func(depth int) error
	value = func(depth int) error {
		if depth > 20 {
			return errors.New("image metadata is nested too deep")
		}
		t, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		keys := map[string]bool{}
		for dec.More() {
			if d == '{' {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				key := strings.ToLower(k.(string))
				if keys[key] {
					return fmt.Errorf("duplicate key %.80q in image metadata", key)
				}
				keys[key] = true
			}
			if err := value(depth + 1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	if err := value(0); err != nil {
		return fmt.Errorf("image metadata: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("image metadata: trailing data")
	}
	return nil
}
