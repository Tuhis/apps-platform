package worker

import (
	"context"
	"crypto/hpke"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/sealed"
)

func (w *Worker) sealedFile(app string) string { return filepath.Join(w.appDir(app), "sealed.json") }
func (w *Worker) plainFile(app string) string  { return filepath.Join(w.appDir(app), "secrets.json") }

var errDamaged = errors.New("the VM's copy of the app's secrets is damaged")

// sealed returns nil for an app that never got a set. A copy that can't be read,
// or doesn't open although its keys are there, is damaged. That doesn't matter
// while the plaintext is there, which has the same in it: then it is nil too.
func (w *Worker) sealed(app string) (*sealed.Set, error) {
	s := &sealed.Set{}
	err := files.ReadJSON(w.sealedFile(app), s)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if errors.As(err, new(*fs.PathError)) {
		return nil, err // may pass
	}
	if err == nil && (s.Revision < 1 || s.Secrets == nil) {
		err = errors.New("not a set of sealed secrets")
	}
	if err == nil {
		keys, _ := w.secretKeys() // once: they can change at any time
		if s.Missing(keys) != "" {
			return s, nil // nobody can tell
		}
		if _, err = openWith(app, s, keys); err == nil {
			return s, nil
		}
	}
	if plain, plainErr := w.secrets(app); plainErr != nil {
		err = errors.Join(err, plainErr)
	} else if len(plain) > 0 {
		return nil, nil
	}
	// Not %w: what is wrong with the file isn't the caller's mistake.
	return nil, fmt.Errorf("%w: %v", errDamaged, err)
}

// secretKeys reads the private keys, by ID. The files are read each time, like
// the certificates, so that a new key needs no restart.
func (w *Worker) secretKeys() (map[string]hpke.PrivateKey, error) {
	return sealed.Keys(w.cfg.SecretKeys)
}

// openWith returns the values.
func openWith(app string, s *sealed.Set, keys map[string]hpke.PrivateKey) (map[string]string, error) {
	values, err := s.Open(app, keys)
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "%v", err)
	}
	return values, nil
}

func noKey(id string, err error) error {
	if err != nil {
		return refuse(http.StatusPreconditionFailed, "the VM has no key %.40q to open its secrets with: %v", id, err)
	}
	return refuse(http.StatusPreconditionFailed, "the VM has no key %.40q to open its secrets with", id)
}

// open returns the values.
func (w *Worker) open(app string, s *sealed.Set) (map[string]string, error) {
	keys, keyErr := w.secretKeys()
	if id := s.Missing(keys); id != "" {
		return nil, noKey(id, keyErr)
	}
	return openWith(app, s, keys)
}

// secretValues is what the app's container gets.
func (w *Worker) secretValues(app string) (map[string]string, error) {
	s, err := w.sealed(app)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return w.secrets(app)
	}
	return w.open(app, s)
}

// SetSecrets replaces all secrets of an app, which may be one that isn't
// deployed yet. The app is restarted only if it runs with other values. problem
// says why it didn't start then: the set is kept all the same.
func (w *Worker) SetSecrets(ctx context.Context, name string, set *sealed.Set) (problem error, err error) {
	if !appRE.MatchString(name) {
		return nil, refuse(http.StatusBadRequest, "bad app name")
	}
	if set.Revision < 1 {
		return nil, refuse(http.StatusBadRequest, "bad revision")
	}
	if set.Secrets == nil { // not the same as none
		return nil, refuse(http.StatusBadRequest, "not a set of sealed secrets")
	}
	if len(set.Secrets) > sealed.Max {
		return nil, refuse(http.StatusBadRequest, "an app can have %d secrets", sealed.Max)
	}
	for key := range set.Secrets {
		if sealed.BadName(key) {
			return nil, refuse(http.StatusBadRequest, "bad secret name: capital letters, digits and _, and not PORT")
		}
	}
	values, err := w.open(name, set)
	if err != nil {
		return nil, err
	}
	for key, value := range values {
		// Docker takes the environment as JSON, which would change other bytes.
		if int64(len(value)) > w.cfg.MaxSecret || strings.ContainsRune(value, 0) || !utf8.ValidString(value) {
			return nil, refuse(http.StatusBadRequest, "bad value of %s: at most %d bytes of UTF-8, without NUL", key, w.cfg.MaxSecret)
		}
	}
	if err := w.ensure(ctx, name); err != nil {
		return nil, err
	}
	err = w.locked(ctx, name, func(e *entry, a App) error {
		old, err := w.sealed(name)
		damaged := errors.Is(err, errDamaged) // it is only a copy
		if err != nil && !damaged {
			return err
		}
		plain, err := w.secrets(name)
		if err != nil && old == nil {
			return err
		}
		if err != nil || len(plain) > 0 {
			// The publisher may not have those that it leaves out, also if they were
			// adopted: the answer can get lost.
			names := slices.Collect(maps.Keys(plain))
			if old != nil {
				names = slices.Collect(maps.Keys(old.Secrets))
			}
			for _, key := range names {
				if _, ok := set.Secrets[key]; !ok {
					return refuse(http.StatusConflict, "the app has secrets that aren't adopted yet, and would lose them")
				}
			}
		}
		if old != nil && (set.Revision < old.Revision || set.Revision == old.Revision && !set.Equal(old)) {
			return refuse(http.StatusConflict, "revision %d of the secrets is not newer than %d", set.Revision, old.Revision)
		}
		if old == nil || !set.Equal(old) {
			if err := files.WriteJSON(w.sealedFile(name), set); err != nil {
				return err
			}
			e.stale = true
		}
		// The publisher has every one of them now. If this fails, it sends the set
		// again, and housekeeping sees to the app.
		if err := os.Remove(w.plainFile(name)); err == nil {
			if err := files.SyncDir(w.appDir(name)); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing the plaintext secrets: %w", err)
		}
		w.log.Info("secrets", "app", name, "revision", set.Revision, "number", len(set.Secrets), "replaces a damaged copy", damaged)
		if a.Current == 0 || a.Stopped {
			return nil
		}
		if problem = w.renewSecrets(ctx, e, values); problem == nil {
			problem = w.waitReady(ctx, a)
		}
		return nil
	})
	return problem, err
}

// renewSecrets restarts the app if it runs with other secrets than values. Until
// that has worked, housekeeping tries again. Call it with the app's lock held.
func (w *Worker) renewSecrets(ctx context.Context, e *entry, values map[string]string) error {
	a := w.get(e)
	e.stale = true
	c, err := w.docker.Inspect(ctx, containerName(a.Name))
	if err != nil && !docker.IsStatus(err, http.StatusNotFound) {
		return err
	}
	if err == nil {
		image, err := w.docker.Image(ctx, c.Image)
		if err != nil {
			return err
		}
		if runsWith(c.Config.Env, image.Config.Env, values) {
			e.stale = false
			return nil
		}
		if err := w.docker.Stop(ctx, containerName(a.Name)); err != nil {
			return err
		}
	}
	if err := w.startWith(ctx, a, a.Current, values); err != nil {
		return err
	}
	e.stale = false
	return nil
}

// runsWith compares a container's environment with what it should be: the
// image's, PORT and the secrets.
func runsWith(env, image []string, secrets map[string]string) bool {
	for name, value := range secrets {
		if !slices.Contains(env, name+"="+value) {
			return false
		}
	}
	for _, x := range env {
		name, _, _ := strings.Cut(x, "=")
		if _, known := secrets[name]; !known && name != "PORT" && !slices.Contains(image, x) {
			return false // one that was removed
		}
	}
	return true
}

// recoverSecrets finishes a change of the secrets that was interrupted. Without
// the key, what runs stays up, and housekeeping tries again.
func (w *Worker) recoverSecrets(ctx context.Context, e *entry) error {
	a := w.get(e)
	if a.Current == 0 || a.Stopped {
		e.stale = false
		return nil
	}
	e.stale = true
	values, err := w.secretValues(a.Name)
	if err != nil {
		return err
	}
	return w.renewSecrets(ctx, e, values)
}

// ensure makes an app that isn't there yet, without a version.
func (w *Worker) ensure(ctx context.Context, name string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.apps[name] != nil {
		return nil
	}
	if err := w.needRoom(); err != nil {
		return err
	}
	e, err := w.newEntry(ctx, name, Asked{})
	if err != nil {
		return err
	}
	if err := w.save(&e.app); err != nil {
		return err
	}
	w.apps[name] = e
	return nil
}

// Seal seals what the app has for the key with this ID, and keeps the result as
// the given revision. That is how secrets from before they were sealed get to
// the publisher, and how a key is replaced. If there is nothing to change, it
// returns what there is. The app isn't touched: its values stay the same.
func (w *Worker) Seal(name, id string, revision int64) (set *sealed.Set, err error) {
	keys, keyErr := w.secretKeys()
	key := keys[id]
	if key == nil {
		return nil, noKey(id, keyErr)
	}
	err = w.lockedAsItIs(name, func(*entry, App) error {
		old, err := w.sealed(name)
		if err != nil {
			return err
		}
		set = &sealed.Set{Revision: revision, Secrets: map[string]sealed.Secret{}}
		if old != nil {
			if !slices.ContainsFunc(slices.Collect(maps.Values(old.Secrets)), func(x sealed.Secret) bool { return x.Key != id }) {
				set = old
				return nil
			}
			if revision <= old.Revision {
				return refuse(http.StatusConflict, "revision %d of the secrets is not newer than %d", revision, old.Revision)
			}
		}
		values, err := w.secretValues(name)
		if err != nil && old != nil && old.Missing(keys) != "" {
			// Its key is gone. The plaintext may still be there, with the same.
			plain, plainErr := w.secrets(name)
			if plainErr == nil && len(plain) > 0 && slices.Equal(slices.Sorted(maps.Keys(plain)), slices.Sorted(maps.Keys(old.Secrets))) {
				values, err = plain, nil
			}
		}
		if err != nil {
			return err
		}
		if len(values) == 0 {
			set.Revision = 0
			return nil
		}
		if revision < 1 {
			return refuse(http.StatusBadRequest, "bad revision")
		}
		for secret, value := range values {
			if old != nil && old.Secrets[secret].Key == id {
				set.Secrets[secret] = old.Secrets[secret]
				continue
			}
			b, err := sealed.Seal(key.PublicKey(), name, secret, []byte(value))
			if err != nil {
				return err
			}
			set.Secrets[secret] = sealed.Secret{Key: id, Sealed: b}
		}
		// Before anything relies on it.
		if opened, err := w.open(name, set); err != nil {
			return err
		} else if !maps.Equal(opened, values) {
			return errors.New("the sealed secrets don't open to what they were")
		}
		if err := files.WriteJSON(w.sealedFile(name), set); err != nil {
			return err
		}
		w.log.Info("secrets sealed", "app", name, "key", id, "revision", revision, "number", len(values))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return set, nil
}

// describeSecrets fills in what the publisher may know: never a value.
func (w *Worker) describeSecrets(s *appStatus, keys map[string]hpke.PrivateKey) {
	plain, err := w.secrets(s.Name)
	s.SecretsPlaintext = err != nil || len(plain) > 0
	if err != nil {
		w.log.Error("reading secrets", "app", s.Name, "err", err)
		s.SecretsError = "the app's secrets can't be read"
	}
	set, err := w.sealed(s.Name)
	if err != nil {
		w.log.Error("reading secrets", "app", s.Name, "err", err)
		s.SecretsError = "the VM's copy of its secrets can't be read"
		return
	}
	if set == nil {
		s.Secrets = append(s.Secrets, slices.Sorted(maps.Keys(plain))...)
		return
	}
	s.SecretsRevision, s.SecretsDigest = set.Revision, set.Digest()
	s.Secrets = append(s.Secrets, slices.Sorted(maps.Keys(set.Secrets))...)
	if id := set.Missing(keys); id != "" {
		s.SecretsError = noKey(id, nil).Error()
	}
}

// dropSecrets removes a deleted app's secrets, which nobody will need again. Its
// data stays in the trash for a while.
func dropSecrets(app string) error {
	files, err := filepath.Glob(filepath.Join(app, ".tmp-*")) // half a write
	for _, f := range append(files, filepath.Join(app, "secrets.json"), filepath.Join(app, "sealed.json")) {
		if e := os.Remove(f); e != nil && !errors.Is(e, os.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return err
}

// LogKeys says which keys there are, so that a VM without one shows it.
func (w *Worker) LogKeys() {
	keys, err := w.secretKeys()
	w.log.Info("keys for secrets", "ids", slices.Sorted(maps.Keys(keys)), "err", err)
}
