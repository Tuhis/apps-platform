package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// With a public key, an app's secrets are kept in the database, sealed. The
// worker gets a copy of the whole set, with a revision that only grows. It has
// the private key, so a value that was typed here can't be read here again.
// Everything that sends or takes a set holds the app's lock and reads the set
// under it, so that an older one can't follow a newer one.

const maxSecrets = 50 // of one app, as in the worker

type sealedSecret struct {
	Key    string `json:"key"` // the ID of the one it is sealed for
	Sealed []byte `json:"sealed"`
}

// secretSet is all secrets of an app, by name. A savedSet does without the
// sealed values.
type secretSet struct {
	Revision int64                   `json:"revision"`
	Secrets  map[string]sealedSecret `json:"secrets"`
}

func (s *secretSet) names() []string { return slices.Sorted(maps.Keys(s.Secrets)) }

// plaintext says that the app's secrets are from before they were sealed, and
// aren't adopted. Afterwards SecretsPlaintext stays true until sendBack.
func (a workerApp) plaintext() bool { return a.SecretsRevision == 0 && len(a.Secrets) > 0 }

// unreadable says that the worker can't even tell which secrets the app has. It
// takes any revision in place of a sealed copy that is damaged.
func (a workerApp) unreadable() bool { return a.SecretsRevision == 0 && a.SecretsError != "" }

// ahead says that the worker has a set that the database never had, or no longer
// has since it was restored from a backup. Nothing overwrites it by itself. What
// it sealed again for another key, without us hearing of it, is the same as ours.
func (a workerApp) ahead(ours *savedSet) bool {
	return a.SecretsRevision > ours.Revision ||
		a.SecretsRevision > 0 && a.SecretsRevision == ours.Revision && !ours.resealing && a.SecretsDigest != "" && a.SecretsDigest != ours.digest()
}

// behind says that the worker needs the set from the database. An app that has
// none, here or there, needs nothing: it may have a revision from an app that was
// deleted.
func (a workerApp) behind(ours *savedSet) bool {
	return a.SecretsRevision < ours.Revision && (a.SecretsRevision > 0 || len(a.Secrets) > 0 || len(ours.Secrets) > 0 || a.unreadable())
}

// wants says that the worker should get the set from the database: it is behind,
// or hasn't got back yet what was adopted from it.
func (a workerApp) wants(ours *savedSet) bool {
	return !a.ahead(ours) && (a.behind(ours) || ours.unconfirmed || a.SecretsPlaintext && a.SecretsRevision > 0)
}

// has says that the set has all these secrets, and the worker the keys for them.
func (w *workerState) has(ours *savedSet, names []string) bool {
	return !slices.ContainsFunc(names, func(name string) bool { return !w.keys[ours.Secrets[name].Key] })
}

// mustAdopt says that some of an app's secrets are nowhere but in the worker's
// plaintext, so that the next change adopts them first. If all of them are here,
// the worker gets ours instead, even if it looks as if they had never been
// adopted: that is also how it looks if its sealed copy is damaged, and then ours
// may be newer.
func (w *workerState) mustAdopt(app string, ours *savedSet) bool {
	there := w.apps[app]
	switch {
	case there.plaintext():
	case !there.SecretsPlaintext:
		return false
	case there.SecretsRevision > ours.Revision && len(ours.Secrets) > 0:
		return false // most likely the answer got lost, but the operator decides
	}
	return !w.has(ours, there.Secrets)
}

// onlyHere is the names that the worker doesn't have.
func onlyHere(there workerApp, ours *savedSet) []string {
	return slices.DeleteFunc(ours.names(), func(name string) bool { return slices.Contains(there.Secrets, name) })
}

const secretsBehind = "The app server doesn't have the newest secrets yet. They are sent again by themselves."

// secretsNote tells an app's owner why the app doesn't have what is shown.
func (w *workerState) secretsNote(app string, ours *savedSet) string {
	there := w.apps[app]
	switch {
	case w.mustAdopt(app, ours):
		if len(onlyHere(there, ours)) > 0 {
			return "The app doesn't have all of its secrets yet. It gets them with the next change of one."
		}
	case there.ahead(ours):
		return "The app server has newer or other secrets than are saved here. Only the operator can settle that."
	case there.unreadable() && there.SecretsPlaintext && ours.Revision > 0:
		return "The app server can't read the secrets that the app had before, so it doesn't take the ones that are saved here. Tell the operator."
	case there.behind(ours) && !w.has(ours, ours.names()):
		return "The app server can't take the newest secrets, as it lacks the key for them. If it stays that way, tell the operator."
	case there.behind(ours):
		return secretsBehind
	}
	return ""
}

// savedSecrets reads the sets of these apps, or of all in the cloud, without the
// values: the newest row of each name. Deleted apps are left out.
func (p *Publisher) savedSecrets(ctx context.Context, apps ...string) (map[string]*savedSet, error) {
	return savedIn(ctx, p.db, apps...)
}

func savedIn(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, apps ...string) (map[string]*savedSet, error) {
	rows, err := q.QueryContext(ctx, `SELECT apps.name, secrets_revision, secrets_unconfirmed, secrets_revision > 0 AND secrets_resealing = secrets_revision, s.name, s.key, s.sum FROM apps LEFT JOIN
		(SELECT DISTINCT ON (app, name) app, name, key, sum FROM secrets ORDER BY app, name, revision DESC, key) AS s ON s.app = apps.name
		WHERE deleted IS NULL AND ($1::text[] IS NULL AND computer IS NULL OR apps.name = ANY($1))`, apps)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]*savedSet{}
	for rows.Next() {
		var app string
		var name, key sql.NullString
		var sum []byte
		s := &savedSet{Secrets: map[string]savedSecret{}}
		if err := rows.Scan(&app, &s.Revision, &s.unconfirmed, &s.resealing, &name, &key, &sum); err != nil {
			return nil, err
		}
		if all[app] == nil {
			all[app] = s
		}
		if name.Valid {
			all[app].Secrets[name.String] = savedSecret{key.String, string(sum)}
		}
	}
	return all, rows.Err()
}

func (p *Publisher) savedOf(ctx context.Context, app string) (*savedSet, error) {
	all, err := p.savedSecrets(ctx, app)
	if err == nil && all[app] == nil {
		err = sql.ErrNoRows // deleted
	}
	return all[app], err
}

// secretsOf reads an app's set to send it: the same rows as savedSecrets. It is
// one query, so that the revision belongs to them.
func (p *Publisher) secretsOf(ctx context.Context, app string) (*secretSet, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT secrets_revision, s.name, s.key, s.sealed FROM apps LEFT JOIN
		(SELECT DISTINCT ON (name) name, key, sealed FROM secrets WHERE app = $1 ORDER BY name, revision DESC, key) AS s ON true
		WHERE apps.name = $1 AND deleted IS NULL`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var set *secretSet
	for rows.Next() {
		if set == nil {
			set = &secretSet{Secrets: map[string]sealedSecret{}}
		}
		var name, key sql.NullString
		var sealed []byte
		if err := rows.Scan(&set.Revision, &name, &key, &sealed); err != nil {
			return nil, err
		}
		if name.Valid {
			set.Secrets[name.String] = sealedSecret{Key: key.String, Sealed: sealed}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if set == nil {
		return nil, sql.ErrNoRows // deleted
	}
	return set, nil
}

// saveSecret seals a value and saves it, or removes it if it is nil, and then
// sends the set to where the app runs. It needs the app's lock.
func (p *Publisher) saveSecret(ctx context.Context, u User, pl *place, a *App, name string, value *string) error {
	app := a.Name
	w, away := pl.state(ctx)
	send := false
	var err error
	if away != nil {
		p.log.Warn("asking the worker for its apps", "err", away)
		err = p.maySaveAway(ctx, pl, app)
	} else {
		send, err = p.maySave(ctx, u, pl, app, w, name, value)
	}
	if err != nil {
		return err
	}

	var sealed sealedSecret
	event := "secret.removed"
	if value != nil {
		event = "secret.set"
		if sealed, err = pl.sealer.seal(app, name, *value); err != nil {
			return err
		}
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		var revision int64
		err := tx.QueryRowContext(ctx, `UPDATE apps SET secrets_revision = secrets_revision + 1, secrets_unconfirmed = false WHERE name = $1 AND owner = $2 AND deleted IS NULL RETURNING secrets_revision`, app, u.ID).Scan(&revision)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse("you have no app called %q", app)
		} else if err != nil {
			return err
		}
		// Also what is sealed for another key.
		if _, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE app = $1 AND name = $2`, app, name); err != nil {
			return err
		}
		if value != nil {
			if err := p.keyRetired(ctx, tx, pl.sealer.id); err != nil {
				return err
			}
			var others int
			if err := tx.QueryRowContext(ctx, `SELECT count(DISTINCT name) FROM secrets WHERE app = $1`, app).Scan(&others); err != nil {
				return err
			} else if others >= maxSecrets {
				return refuse("%s has %d secrets, which is the most one app can have. Remove one first", app, others)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO secrets (app, name, key, sealed, revision) VALUES ($1, $2, $3, $4, $5)`, app, name, sealed.Key, sealed.Sealed, revision); err != nil {
				return err
			}
		}
		return p.audit(ctx, tx, u, app, event, name, "")
	}); err != nil {
		return err
	}

	// It is saved. From here on nothing is a failure to save.
	saved, with := "saved", "with"
	if value == nil {
		saved, with = "removed", "without"
	}
	if away != nil {
		return nil // it gets the set once it answers
	}
	if _, known := w.apps[app]; !known || !send {
		return nil // it gets the set with a deploy, or after an adoption
	}
	why, err := p.putSecrets(ctx, pl, app)
	var refused *workerError
	switch {
	case errors.As(err, &refused):
		return &userError{title: capital(saved), status: http.StatusOK, output: refused.text,
			text: fmt.Sprintf("%s is %s, but the app server hasn't taken the change yet. This is tried again every half a minute. If it stays that way, tell the operator", name, saved)}
	case err != nil:
		p.log.Warn("sending secrets", "app", app, "err", err)
		return nil // tried again
	case why != "":
		return &userError{title: capital(saved), status: http.StatusOK, output: why,
			text: fmt.Sprintf("%s is %s, but %s didn't start %s it", name, saved, app, with)}
	}
	return nil
}

// maySaveAway is maySave for when the worker doesn't answer.
func (p *Publisher) maySaveAway(ctx context.Context, pl *place, app string) error {
	// A value that it can't open would take the place of a good one. A computer's key
	// is its own, and never another.
	held := pl.home != nil
	if held {
	} else if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM secret_keys WHERE id = $1)`, pl.sealer.id).Scan(&held); err != nil {
		return err
	} else if !held {
		return refuse("nothing was changed: the app server doesn't answer, and hasn't shown yet that it can open what is saved here. Try again in a few minutes")
	}
	// It may have secrets that aren't here, and wouldn't take a set without them.
	// Or an attempt to set one failed long ago, which looks the same.
	if lost, err := p.lostSecrets(ctx, app, nil); err != nil {
		return err
	} else if len(lost) > 0 {
		return refuse("nothing was changed: the app server doesn't answer, and may have secrets of %s that aren't saved here: %s. Once it answers, set them again, or remove those that the app doesn't need", app, strings.Join(lost, ", "))
	}
	// Without one that it waits for, it would refuse this set and all later ones.
	if ours, err := p.savedOf(ctx, app); err != nil {
		return err
	} else if ours.unconfirmed {
		return refuse("nothing was changed: the app server doesn't answer, and first has to confirm that the secrets of %s are saved here. Try again in a few minutes", app)
	}
	return nil
}

// maySave refuses what would lose secrets. An app whose secrets only the worker
// has is adopted first, and the worker gets back what it hasn't got back yet.
// Afterwards the worker takes the changed set, if send is true.
func (p *Publisher) maySave(ctx context.Context, u User, pl *place, app string, w *workerState, name string, value *string) (send bool, err error) {
	if !w.keys[pl.sealer.id] {
		p.log.Error("the worker doesn't hold the private key for what is sealed for it", "place", pl.name(), "key", pl.sealer.id)
		return false, refuse("nothing was changed: the app server couldn't open what is saved here. Tell the operator")
	}
	there := w.apps[app]
	ours, err := p.savedOf(ctx, app)
	if err != nil {
		return false, err
	}
	// At home no operator settles it, and what it has is its owner's.
	if w.mustAdopt(app, ours) || pl.home != nil && there.ahead(ours) {
		if value == nil && tooMany(app, there, ours) != nil && slices.Contains(onlyHere(there, ours), name) {
			return false, nil // the way out
		}
		if _, err := p.adopt(ctx, u, pl, app, w); err != nil {
			if asked := (*userError)(nil); errors.As(err, &asked) {
				return false, err
			}
			return false, told(err)
		}
		return true, p.mustSendBack(ctx, pl, app)
	}
	if there.unreadable() {
		if there.SecretsPlaintext { // it takes no set at all
			return false, refuse("nothing was changed: the app server can't read the secrets that %s has. Tell the operator", app)
		}
		if lost, err := p.lostSecrets(ctx, app, nil); err != nil {
			return false, err
		} else if len(lost) > 0 {
			return false, refuse("nothing was changed: the app server can't read the secrets that %s has, and not all of them are saved here. Tell the operator", app)
		}
	}
	if there.ahead(ours) {
		return false, refuse("nothing was changed: the app server has newer secrets of %s than are saved here, or others. Tell the operator, who can settle it with secrets-adopt", app)
	}
	if there.SecretsPlaintext {
		if err := p.mustSendBack(ctx, pl, app); err != nil {
			return false, err
		}
		p.sayReplaced(app, there, ours)
	}
	return true, nil
}

// tooMany refuses an adoption after which the app would have too many secrets.
// The worker isn't asked then: it would be ahead for nothing.
func tooMany(app string, there workerApp, ours *savedSet) error {
	mine := onlyHere(there, ours)
	n := len(there.Secrets) + len(mine)
	if n <= maxSecrets || len(mine) == 0 {
		return nil
	}
	text := fmt.Sprintf("nothing was changed: %s would have %d secrets with those that the app server has, and can have %d. ", app, n, maxSecrets)
	return &userError{text: text + fmt.Sprintf("Remove %d of these first: %s", n-maxSecrets, strings.Join(mine, ", ")),
		nameless: text + fmt.Sprintf("Its author has to remove %d first", n-maxSecrets)}
}

// sayReplaced is for when the worker took ours in place of plaintext, both as they
// were before. Its values were most likely the same or older. But an older release
// could have set newer ones, and nobody can tell. What was adopted, and is only
// sent back, replaces nothing.
func (p *Publisher) sayReplaced(app string, there workerApp, ours *savedSet) (replaced bool) {
	replaced = there.plaintext() || there.SecretsPlaintext && !ours.unconfirmed && there.SecretsDigest != ours.digest()
	if replaced {
		p.log.Warn("the set from the database replaced secrets that the worker had in plaintext, and that may have been newer", "app", app, "secrets", there.Secrets)
	}
	return replaced
}

func (p *Publisher) mustSendBack(ctx context.Context, pl *place, app string) error {
	err := p.sendBack(ctx, pl, app)
	if err == nil {
		return nil
	}
	p.log.Warn("sending adopted secrets back", "app", app, "err", err)
	e := &userError{text: fmt.Sprintf("nothing was changed: the app server first has to confirm that the secrets of %s are saved here, and didn't. Try again in a few minutes. If it stays that way, tell the operator", app)}
	if refused := (*workerError)(nil); errors.As(err, &refused) {
		e.output = refused.text
	}
	return e
}

// sendBack shows the worker that what was adopted is saved here: it gets the
// set. Until then it keeps the plaintext, and refuses a set that lacks one of
// those secrets. So nothing may change in the database before that. The app isn't
// restarted, unless the database had more. It needs the app's lock.
func (p *Publisher) sendBack(ctx context.Context, pl *place, app string) error {
	if _, err := p.putSecrets(ctx, pl, app); err != nil {
		return err
	}
	w, err := pl.state(ctx)
	if err != nil {
		return err
	}
	if w.apps[app].SecretsPlaintext {
		return errors.New("the worker took the set, and still has the plaintext")
	}
	return nil
}

// putSecrets sends an app's set, and notes that the worker has it. It needs the
// app's lock.
func (p *Publisher) putSecrets(ctx context.Context, pl *place, app string) (why string, err error) {
	set, err := p.secretsOf(ctx, app)
	if err != nil {
		return "", err
	}
	if why, err = pl.putSecrets(ctx, app, set); err != nil {
		return "", err
	}
	// If this fails, the set is sent once more.
	if _, err := p.db.ExecContext(ctx, `UPDATE apps SET secrets_unconfirmed = false WHERE name = $1 AND secrets_revision = $2 AND secrets_unconfirmed`, app, set.Revision); err != nil {
		p.log.Error("noting that the worker has the adopted secrets", "app", app, "err", err)
	}
	return why, nil
}

// adopted is what adopt did.
type adopted struct {
	secrets  int      // taken from the worker
	replaced []string // that were here too, sealed otherwise
	dropped  []string // that the worker no longer had
	kept     []string // that the worker never had
	ours     []string // of which the worker had other values, that weren't taken
}

// adopt has the worker seal what it has for our key, and takes that as the app's
// set. It returns nil if the database has the same already. It needs the app's
// lock. The app isn't restarted. If it worked, sendBack is next.
func (p *Publisher) adopt(ctx context.Context, u User, pl *place, app string, w *workerState) (*adopted, error) {
	if err := p.keyRetired(ctx, p.db, pl.sealer.id); err != nil {
		return nil, err
	}
	there := w.apps[app]
	ours, err := p.savedOf(ctx, app)
	if err != nil {
		return nil, err
	}
	// Then the worker has taken no set since the adoption, so what it lacks wasn't
	// removed there: it was saved here before the worker knew the app.
	adopting := there.plaintext() || there.SecretsPlaintext
	if adopting {
		if err := tooMany(app, there, ours); err != nil {
			return nil, err
		}
	}
	if there.SecretsRevision > ours.Revision+maxJump {
		return nil, p.nonsense(app, fmt.Sprintf("revision %d, where ours is %d", there.SecretsRevision, ours.Revision))
	}
	next := max(there.SecretsRevision, ours.Revision) + 1
	theirs, err := p.sealThere(ctx, pl, app, there.Secrets, next)
	if err != nil {
		return nil, err
	}
	// If there was nothing to seal, it is the set that the worker had.
	if theirs.Revision != next && (theirs.Revision < 1 || theirs.Revision != there.SecretsRevision) {
		return nil, p.nonsense(app, fmt.Sprintf("revision %d, where %d was asked for", theirs.Revision, next))
	}
	taken := theirs.saved()
	if taken.digest() == ours.digest() {
		return nil, nil
	}

	did := &adopted{}
	// A value from here is usually at least as new as the plaintext: without a
	// public key, SetSecret changes no app that has secrets here. Only an older
	// release does. If the worker is ahead and some are missing here, its answer to
	// an adoption got lost, and the same holds. If none is missing, it most likely
	// got a newer set from here, before the database was restored. But the
	// only missing one can also have been set here since the lost answer, and then
	// the older value wins. Nobody can tell, so what was given up is always said.
	older := adopting && (!there.ahead(ours) || !w.has(ours, there.Secrets))
	for _, name := range ours.names() {
		switch t, ok := taken.Secrets[name]; {
		case !ok && adopting:
			did.kept = append(did.kept, name)
		case !ok:
			did.dropped = append(did.dropped, name)
		case older && w.keys[ours.Secrets[name].Key]:
			did.ours = append(did.ours, name)
			delete(theirs.Secrets, name)
		case t != ours.Secrets[name]:
			did.replaced = append(did.replaced, name)
		}
	}
	did.secrets = len(theirs.Secrets)
	revision := theirs.Revision
	if revision < ours.Revision || len(did.kept)+len(did.ours) > 0 {
		revision = max(revision, ours.Revision) + 1 // the worker gets it with sendBack
	}
	detail := fmt.Sprintf("%d secrets, revision %d", did.secrets, revision)
	if len(did.replaced) > 0 {
		detail += ", replaced: " + strings.Join(did.replaced, " ")
	}
	if len(did.dropped) > 0 {
		detail += ", removed: " + strings.Join(did.dropped, " ")
	}
	if len(did.ours) > 0 {
		detail += ", not taken: " + strings.Join(did.ours, " ")
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := p.keyRetired(ctx, tx, pl.sealer.id); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, `UPDATE apps SET secrets_revision = $1, secrets_unconfirmed = true WHERE name = $2 AND deleted IS NULL AND secrets_revision = $3`, revision, app, ours.Revision)
		if err != nil {
			return err
		} else if n, _ := r.RowsAffected(); n == 0 {
			return refuse("%s changed meanwhile. Try again", app)
		}
		for _, name := range did.dropped {
			if _, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE app = $1 AND name = $2`, app, name); err != nil {
				return err
			}
			if err := p.audit(ctx, tx, u, app, "secret.removed", name, ""); err != nil {
				return err
			}
		}
		// What is sealed for another key stays, and is older. If it isn't, as after
		// the database was restored, it would win.
		for name, s := range theirs.Secrets {
			if _, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE app = $1 AND name = $2 AND revision >= $3`, app, name, revision); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO secrets (app, name, key, sealed, revision) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (app, name, key) DO UPDATE SET sealed = excluded.sealed, revision = excluded.revision`, app, name, s.Key, s.Sealed, revision); err != nil {
				return err
			}
		}
		return p.audit(ctx, tx, u, app, "secrets.adopted", detail, "")
	}); err != nil {
		return nil, err
	}
	if len(did.replaced)+len(did.dropped)+len(did.ours) > 0 {
		// Here for every caller: whoever set the other value may have to do it again.
		// "May", as the same value looks different each time it is sealed.
		p.log.Warn("the database and the worker may have had different values of an app's secrets, and one of each was given up", "app", app, "replaced", did.replaced, "removed", did.dropped, "not_taken", did.ours)
	}
	return did, nil
}

// sealThere has the worker seal what it has for our key: secrets with these names.
// The answer isn't trusted. A false value can't be told from a true one, but what
// isn't even a set must not replace ours. The revision is for the caller to check.
func (p *Publisher) sealThere(ctx context.Context, pl *place, app string, names []string, revision int64) (*secretSet, error) {
	theirs, err := pl.sealSecrets(ctx, app, pl.sealer.id, revision)
	if err != nil {
		return nil, err
	}
	if len(theirs.Secrets) > maxSecrets {
		return nil, p.nonsense(app, fmt.Sprintf("%d secrets", len(theirs.Secrets)))
	}
	for name, s := range theirs.Secrets {
		switch size := len(s.Sealed); {
		case !validSecretName(name):
			return nil, p.nonsense(app, "a bad name")
		case s.Key != pl.sealer.id:
			return nil, p.nonsense(app, name+" is sealed for another key")
		case size < sealOverhead || size > sealOverhead+maxSecret:
			return nil, p.nonsense(app, fmt.Sprintf("%s has %d bytes", name, size))
		}
	}
	if !slices.Equal(theirs.names(), slices.Sorted(slices.Values(names))) {
		return nil, p.nonsense(app, "other names than it listed")
	}
	return theirs, nil
}

func (p *Publisher) nonsense(app, what string) error {
	p.log.Error("the worker's answer about secrets makes no sense", "app", app, "what", what)
	const text = "the app server gave an answer about secrets that makes no sense"
	return &userError{text: text + ": " + what + ". Nothing was changed. Tell the operator", nameless: text + ". Nothing was changed. The publisher's log says more"}
}

func validSecretName(name string) bool { return secretRE.MatchString(name) && name != "PORT" }

// errNotNow is for what has nothing to do with the worker and passes: someone
// else has the app's lock, or the database didn't answer.
var errNotNow = errors.New("not now")

// catchUp sends an app's set if the worker wants it. Only a deploy may make the
// app there.
func (p *Publisher) catchUp(ctx context.Context, app string, deploying bool) error {
	unlock, err := p.tryLock(ctx, "app "+app)
	if err != nil {
		return fmt.Errorf("%w: %w", errNotNow, err)
	}
	defer unlock()
	// All of it again, now that nothing else changes it.
	ours, err := p.savedOf(ctx, app)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return fmt.Errorf("%w: %w", errNotNow, err)
	}
	if !deploying {
		if n, err := unfinished(ctx, p.db, app); err != nil || n != 0 {
			return err // that deployment brings the set, or the next look does
		}
	}
	pl, err := p.placeOf(ctx, app)
	if err != nil {
		return fmt.Errorf("%w: %w", errNotNow, err)
	}
	w, err := pl.state(ctx)
	if err != nil {
		return err
	}
	there, known := w.apps[app]
	if !known && !deploying || !there.wants(ours) || w.mustAdopt(app, ours) {
		return nil
	}
	why, err := p.putSecrets(ctx, pl, app)
	if err != nil {
		return err
	}
	p.sayReplaced(app, there, ours)
	p.log.Info("sent an app's secrets", "app", app, "revision", ours.Revision, "started", why == "")
	return nil
}

// secretsFirst brings the worker an app's set before a new version. It fails for
// good only if the worker finds the set itself wrong.
func (p *Publisher) secretsFirst(ctx context.Context, app string) error {
	pl, err := p.placeOf(ctx, app)
	if err != nil {
		return fmt.Errorf("%w: %w", errNotNow, err)
	}
	if pl.sealer == nil {
		return nil
	}
	// Without the lock, which whoever asked for the deployment may still hold.
	ours, err := p.savedOf(ctx, app)
	if err != nil {
		return fmt.Errorf("%w: %w", errNotNow, err)
	}
	if ours.Revision == 0 {
		return nil
	}
	w, err := pl.state(ctx)
	if err != nil {
		return err
	}
	if !w.apps[app].behind(ours) {
		return nil // if it is ahead, the new version runs with what is there
	}
	err = p.catchUp(ctx, app, true)
	var refused *workerError
	if errors.As(err, &refused) {
		if refused.status == http.StatusInsufficientStorage {
			return refused // no room for a new app: the same as for its source
		}
		status := http.StatusConflict // may pass: follow tries again a few times
		if refused.status == http.StatusBadRequest {
			status = refused.status
		}
		return &workerError{status: status, text: "the app server didn't take the app's secrets: " + refused.text}
	}
	return err
}

// SendSecrets brings the worker, twice a minute, the sets that it didn't get.
func (p *Publisher) SendSecrets(ctx context.Context) {
	if p.sealer == nil {
		return
	}
	for {
		if err := p.sendSecrets(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("sending secrets again", "err", err)
		}
		if !pause(ctx, 30*time.Second) {
			return
		}
	}
}

func (p *Publisher) sendSecrets(ctx context.Context) error {
	w, err := p.worker.state(ctx)
	if err != nil {
		p.secretsDiffer.Store(-1)
		return err
	}
	// For changes while it is away.
	if _, err := p.db.ExecContext(ctx, `WITH gone AS (DELETE FROM secret_keys WHERE id != ALL($1))
		INSERT INTO secret_keys SELECT unnest($1::text[]) ON CONFLICT DO NOTHING`, slices.AppendSeq([]string{}, maps.Keys(w.keys))); err != nil {
		return err
	}
	saved, err := p.savedSecrets(ctx)
	if err != nil {
		return err
	}
	var failed error
	differ := int64(0)
	for _, app := range slices.Sorted(maps.Keys(saved)) {
		ours := saved[app]
		there, known := w.apps[app]
		adopt := w.mustAdopt(app, ours)
		switch {
		case !known:
		case there.ahead(ours) || adopt && len(ours.Secrets) > 0:
			differ++
			// Once, and not twice a minute.
			if what := fmt.Sprint(there.SecretsRevision, there.SecretsDigest, ours.Revision); p.adoptSaid[app] != what {
				p.adoptSaid[app] = what
				p.log.Warn("the worker has secrets that aren't in the database, or newer ones: run secrets-adopt", "app", app, "there", there.SecretsRevision, "here", ours.Revision)
			}
		case !adopt && there.wants(ours):
			if there.behind(ours) {
				differ++
			}
			if err := p.catchUp(ctx, app, false); err != nil && !errors.Is(err, errLocked) {
				failed = errors.Join(failed, fmt.Errorf("%s: %w", app, err))
			}
		}
	}
	p.secretsDiffer.Store(differ)
	return failed
}

// allApps are those in the cloud: the operator's commands for secrets are about its
// key only.
func (p *Publisher) allApps(ctx context.Context) ([]string, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT name FROM apps WHERE deleted IS NULL AND computer IS NULL ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var app string
		if err := rows.Scan(&app); err != nil {
			return nil, err
		}
		all = append(all, app)
	}
	return all, rows.Err()
}

// adoptOne settles one app: it takes over the secrets that only the worker has,
// and those that are newer or others there.
func (p *Publisher) adoptOne(ctx context.Context, by User, app string) (did outcome, err error) {
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return did, err
	}
	defer unlock()
	ours, err := p.savedOf(ctx, app)
	if errors.Is(err, sql.ErrNoRows) {
		return deletedMeanwhile, nil
	} else if err != nil {
		return did, err
	}
	if n, err := unfinished(ctx, p.db, app); err != nil {
		return did, err
	} else if n != 0 {
		return did, refuse("version %d is still being deployed. Run this again after that", n)
	}
	w, err := p.worker.state(ctx)
	if err != nil {
		return did, err
	}
	allHere := outcome{"done", "all of its secrets were here already, and the app server has them now", "All of its secrets were here already, and the app server has them now."}
	there, known := w.apps[app]
	switch {
	case !known && len(ours.Secrets) > 0:
		return outcome{"same", fmt.Sprintf("nothing done: not on the app server, which gets its %d secrets with a deployment", len(ours.Secrets)),
			"It isn’t on the app server, which gets its secrets with a deployment."}, nil
	case !known:
		return outcome{"same", "nothing done: not on the app server, and no secrets here", noSecrets}, nil
	case w.mustAdopt(app, ours):
	case there.plaintext():
		if err := p.sendBack(ctx, p.cloud(), app); err != nil {
			return p.notYet(app, "all of its secrets are here already, but the app server hasn't taken them, which is tried again: ", err,
				"All of its secrets are here already, but the app server hasn’t taken them. That is tried again by itself."), nil
		}
		p.sayReplaced(app, there, ours)
		return allHere, nil
	case there.behind(ours) && !there.SecretsPlaintext && !ours.unconfirmed:
		return outcome{"same", "nothing done: the app server has older secrets, and gets the newer ones by itself", "The app server has older secrets, and gets the newer ones by itself."}, nil
	case there.wants(ours) && !(there.unreadable() && there.SecretsPlaintext):
		if err := p.sendBack(ctx, p.cloud(), app); err != nil {
			return p.notYet(app, "the app server hasn't taken back what it had given, which is tried again: ", err,
				"The app server hasn’t taken back what it had given. That is tried again by itself."), nil
		}
		if p.sayReplaced(app, there, ours) {
			return allHere, nil
		}
		return outcome{"done", "the app server has taken back what it had given", "The app server has taken back what it had given."}, nil
	case there.unreadable():
		return outcome{"left", "nothing done: the app server can't read its secrets: " + there.SecretsError, there.cantOpen()}, nil
	case there.SecretsRevision == 0:
		return outcome{"same", "nothing done: it has no secrets", noSecrets}, nil
	case !there.ahead(ours):
		for _, s := range ours.Secrets {
			if s.Key != p.sealer.id {
				return outcome{"same", "nothing done: its secrets are sealed for another key, " + s.Key + ". secrets-rekey replaces it",
					"There was nothing to take over. Its secrets are sealed for another key, " + s.Key + "."}, nil
			}
		}
	}
	took, err := p.adopt(ctx, by, p.cloud(), app, w)
	if err != nil {
		return did, err
	}
	if took == nil {
		return outcome{"same", "nothing to do: the same secrets here and there", "The same secrets here and there."}, nil
	}
	did = outcome{"done", fmt.Sprintf("took %d secrets from the app server", took.secrets), "Took " + counted(took.secrets, "secret", "secrets") + " from the app server."}
	add := func(names []string, text, page string) {
		if len(names) > 0 {
			did.text += ". " + text + ": " + strings.Join(names, ", ")
			did.page += " " + page + ": " + inWords(len(names)) + "."
		}
	}
	add(took.replaced, "Replaced here", "Replaced here")
	add(took.dropped, "Removed here, as it no longer had them", "Removed here, as it no longer had them")
	add(took.kept, "Only the database had these", "Only the database had")
	add(took.ours, "The database had its own values of these, and kept them", "Of which the database had its own values, and kept them")
	if err := p.sendBack(ctx, p.cloud(), app); err != nil {
		return p.notYet(app, did.text+". It hasn't taken them back yet, which is tried again: ", err,
			did.page+" It hasn’t taken them back yet. That is tried again by itself."), nil
	}
	return did, nil
}
