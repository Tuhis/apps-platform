package worker

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// The image comes out of a sandbox that ran a friend's build, so it may not be
// what BuildKit would have written. Docker would accept an archive with several
// images and any names in it, and a name can replace another app's image or the
// builder's. imageFilter passes the archive on to Docker while reading it, and
// fails before the end if it is anything but one nameless image. Docker
// discards an archive that breaks off.
type imageFilter struct {
	max int64 // bytes in total
	id  string
}

var (
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	blobRE   = regexp.MustCompile(`^blobs/sha256/[0-9a-f]{64}$`)
)

const maxMetadata = 1 << 20

func (f *imageFilter) copy(dst io.Writer, src io.Reader) error {
	limited := &io.LimitedReader{R: src, N: f.max + 1}
	in := tar.NewReader(limited)
	out := tar.NewWriter(dst)
	seen := map[string]bool{}
	for {
		h, err := in.Next()
		if limited.N <= 0 {
			return fmt.Errorf("the image is larger than %d MB", f.max>>20)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("reading the image: %w", err)
		}
		name := strings.TrimSuffix(h.Name, "/")
		if h.Typeflag == tar.TypeDir && (name == "blobs" || name == "blobs/sha256") {
			if err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o755}); err != nil {
				return err
			}
			continue
		}
		if h.Typeflag != tar.TypeReg || seen[name] {
			return fmt.Errorf("unexpected entry %.80q in the image", h.Name)
		}
		seen[name] = true

		var body io.Reader = in
		switch {
		case name == "index.json" || name == "manifest.json" || name == "oci-layout":
			if h.Size > maxMetadata {
				return fmt.Errorf("%s in the image is too large", name)
			}
			b, err := io.ReadAll(in)
			if err != nil {
				return err
			}
			switch name {
			case "index.json":
				err = f.checkIndex(b)
			case "manifest.json":
				err = checkManifest(b)
			}
			if err != nil {
				return err
			}
			body = bytes.NewReader(b)
		case blobRE.MatchString(name):
			// Layers are asked for uncompressed, so the size limit is about what
			// ends up on the disk. A compressed one could unpack to anything.
			var magic [4]byte
			n, err := io.ReadFull(in, magic[:])
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return err
			}
			if bytes.HasPrefix(magic[:n], []byte{0x1f, 0x8b}) || bytes.Equal(magic[:n], []byte{0x28, 0xb5, 0x2f, 0xfd}) {
				return errors.New("compressed layer in the image")
			}
			body = io.MultiReader(bytes.NewReader(magic[:n]), in)
		default:
			return fmt.Errorf("unexpected entry %.80q in the image", h.Name)
		}
		// A new header, so that nothing odd in the old one gets through.
		if err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o444, Size: h.Size}); err != nil {
			return err
		}
		if _, err := io.Copy(out, body); err != nil {
			if limited.N <= 0 {
				return fmt.Errorf("the image is larger than %d MB", f.max>>20)
			}
			return err
		}
	}
	if f.id == "" || !seen["manifest.json"] || !seen["oci-layout"] {
		return errors.New("the build produced no image")
	}
	return out.Close()
}

func (f *imageFilter) checkIndex(b []byte) error {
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
	f.id = m.Digest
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
