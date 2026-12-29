package publisher

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"errors"
	"io"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Archives are only ever read as streams. Nothing in one is written to a path
// it names, here or in the worker: only the build container unpacks it.

const (
	maxUpload   = 50 << 20
	maxUnpacked = 500 << 20
	maxEntries  = 20000
	maxPath     = 512
)

type archiveInfo struct {
	Files int
	Bytes int64
}

// inspect reads a whole .tar.gz and refuses what doesn't belong in a source.
func inspect(r io.Reader) (*archiveInfo, error) {
	info := &archiveInfo{}
	dockerfile := false
	var top []string
	err := eachEntry(r, func(h *tar.Header, name string, _ io.Reader) error {
		if h.Typeflag != tar.TypeDir {
			info.Files++
			info.Bytes += h.Size
		}
		if name == "Dockerfile" {
			dockerfile = h.Typeflag == tar.TypeReg
		}
		if !strings.Contains(name, "/") && name != "." && len(top) < 20 {
			top = append(top, name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !dockerfile {
		return nil, refuse("there is no Dockerfile at the top of the archive. It has: %s", strings.Join(top, " "))
	}
	return info, nil
}

// eachEntry checks every entry and passes it on with its cleaned name.
func eachEntry(r io.Reader, f func(h *tar.Header, name string, content io.Reader) error) error {
	broken := refuse("this is not a complete .tar.gz archive")
	gz, err := gzip.NewReader(bufio.NewReader(r))
	if err != nil {
		return broken
	}
	// Counted twice: the stream, and the sizes, which a sparse file can claim
	// without having them.
	unpacked := &capped{r: gz, left: maxUnpacked}
	tr := tar.NewReader(unpacked)
	var total int64
	for n := 0; ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if unpacked.left < 0 {
			return errUnpacked
		}
		if err != nil {
			return broken
		}
		if n >= maxEntries {
			return refuse("the archive has more than %d files. Leave out dependencies and build output", maxEntries)
		}
		if h.Typeflag == tar.TypeXGlobalHeader { // `git archive` writes one
			continue
		}
		name, err := cleanPath(h.Name)
		if err != nil {
			return err
		}
		if h.Size < 0 || h.Size > maxUnpacked {
			return errUnpacked
		}
		if total += h.Size; total > maxUnpacked {
			return errUnpacked
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir:
		case tar.TypeGNUSparse:
			h.Typeflag = tar.TypeReg
		case tar.TypeSymlink:
			// Helps with honest mistakes only: it reads the text of the path, and
			// a link that goes through another link gets past it. What contains
			// the unpacked files is the build container.
			if path.IsAbs(h.Linkname) || outside(path.Join(path.Dir(name), h.Linkname)) {
				return refuse("%q is a link to outside the archive", name)
			}
		case tar.TypeLink:
			if _, err := cleanPath(h.Linkname); err != nil {
				return refuse("%q is a link to outside the archive", name)
			}
		default:
			return refuse("%q is not a file, folder or link", name)
		}
		if h.Typeflag != tar.TypeDir && isEnvFile(name) {
			return refuse("%q may hold secrets, so it can't be uploaded. Leave it out and use request_secret", name)
		}
		if err := f(h, name, tr); err != nil {
			return err
		}
	}
	// What follows the end of the tar must unpack within the limit as well.
	if _, err := io.Copy(io.Discard, unpacked); unpacked.left < 0 {
		return errUnpacked
	} else if err != nil {
		return broken
	}
	return nil
}

var errUnpacked = refuse("the archive unpacks to more than %d MB. Leave out dependencies and build output", maxUnpacked>>20)

type capped struct {
	r    io.Reader
	left int64
}

func (c *capped) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	if c.left -= int64(n); c.left < 0 {
		return 0, errUnpacked
	}
	return n, err
}

func outside(p string) bool { return p == ".." || strings.HasPrefix(p, "../") }

// cleanPath returns "a/b" for "./a/b/". It refuses paths that leave the
// archive, even if they come back.
func cleanPath(p string) (string, error) {
	bad := p == "" || len(p) > maxPath || path.IsAbs(p) || !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl)
	for part := range strings.SplitSeq(p, "/") {
		bad = bad || part == ".."
	}
	if bad {
		return "", refuse("bad file name %.100q: use relative names without \"..\", at most %d bytes", p, maxPath)
	}
	return path.Clean(p), nil
}

func isEnvFile(name string) bool {
	base := path.Base(name)
	switch path.Ext(base) {
	case ".example", ".sample", ".template":
		return false
	}
	return base == ".env" || strings.HasPrefix(base, ".env.")
}

// File is a text file from put_files.
type File struct {
	Path    string `json:"path" jsonschema:"relative path, such as src/index.html"`
	Content string `json:"content" jsonschema:"the whole file, as text"`
}

// edit writes base (nil for none) to w, without the files in remove, a file or
// a whole folder each, and with files added or replaced.
func edit(w io.Writer, base io.Reader, files []File, remove []string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	replaced := map[string]bool{}
	for i, f := range files {
		name, err := cleanPath(f.Path)
		if err != nil {
			return err
		}
		if name == "." || strings.HasSuffix(f.Path, "/") {
			return refuse("%q is a folder", f.Path)
		}
		if replaced[name] {
			return refuse("%q is there twice", name)
		}
		if !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0) {
			return refuse("%q is not text. put_files takes text only: draw images as SVG, or publish from Claude Code", name)
		}
		replaced[name] = true
		files[i].Path = name
	}
	removed := map[string]bool{} // whether something matched
	for _, p := range remove {
		name, err := cleanPath(p)
		if err != nil {
			return err
		}
		removed[name] = false
	}
	// under is the entry of removed that name is in, if any.
	under := func(name string) (string, bool) {
		for p := name; p != "."; p = path.Dir(p) {
			if _, ok := removed[p]; ok {
				return p, true
			}
		}
		return "", false
	}
	if base != nil {
		err := eachEntry(base, func(h *tar.Header, name string, content io.Reader) error {
			if p, ok := under(name); ok {
				removed[p] = true
				return nil
			}
			if replaced[name] {
				return nil
			}
			if h.Typeflag == tar.TypeLink {
				// It has no content of its own, and must come after its target.
				target := path.Clean(h.Linkname)
				if _, ok := under(target); ok || replaced[target] {
					return refuse("%q is a hard link to %q in the uploaded source. Send or delete both", name, target)
				}
			}
			// Only what matters, or the writer refuses what the reader took.
			out := &tar.Header{Typeflag: h.Typeflag, Name: name, Linkname: h.Linkname, Size: h.Size, Mode: h.Mode & 0o777, ModTime: h.ModTime, Format: tar.FormatPAX}
			if h.Typeflag == tar.TypeDir {
				out.Name += "/"
			}
			if err := tw.WriteHeader(out); err != nil {
				return err
			}
			_, err := io.Copy(tw, content)
			return err
		})
		if err != nil {
			return err
		}
	}
	for name, matched := range removed {
		if !matched {
			return refuse("can't delete %q: there is no such file", name)
		}
	}
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.Path, Size: int64(len(f.Content)), Mode: 0o644, ModTime: time.Now(), Format: tar.FormatPAX}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, f.Content); err != nil {
			return err
		}
	}
	return errors.Join(tw.Close(), gz.Close())
}
