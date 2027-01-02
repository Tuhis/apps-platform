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

// Replacing the key that apps' secrets are sealed for. Only the worker can open
// what is saved here, so it seals each set again, for the key in
// SECRETS_PUBLIC_KEY. What was sealed for the old one stays in the database
// until the operator retires that key.
//
// The database counts one revision further before the worker is asked, and notes
// it in secrets_resealing. So if the answer is lost, the worker is known to have
// the same values under that revision, and any later change has a higher one.

// keyRetired refuses to seal anything more for a key whose private half may be
// gone. In a transaction the answer holds until its end, as inTx has one at a time.
func (p *Publisher) keyRetired(ctx context.Context, q querier, key string) error {
	var retired bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM retired_keys WHERE id = $1)`, key).Scan(&retired); err != nil || !retired {
		return err
	}
	p.log.Error("the key to seal secrets for was retired", "key", key)
	return refuse("nothing was changed: this copy of the publisher still seals secrets for a key that was retired. Tell the operator")
}

// otherKeys are those that the database has values for, and that aren't ours. Those of
// people's computers aren't the operator's.
func (p *Publisher) otherKeys(ctx context.Context) (keys []string, err error) {
	ours := ""
	if p.sealer != nil {
		ours = p.sealer.id
	}
	rows, err := p.db.QueryContext(ctx, `SELECT DISTINCT key FROM secrets JOIN apps ON apps.name = app WHERE key != $1 AND computer IS NULL ORDER BY key`, ours)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// rekeyOne has the worker seal an app's set for our key, and saves that.
// The app isn't restarted.
func (p *Publisher) rekeyOne(ctx context.Context, by User, app string) (did outcome, err error) {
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
	there, known := w.apps[app]
	if there.plaintext() || there.SecretsPlaintext || there.ahead(ours) {
		return outcome{"left", "nothing done: the app server has secrets that aren't in the database, or newer ones. Run secrets-adopt, and then this again",
			"The app server has secrets that aren’t in the database, or newer ones. Take those over, and then do this again."}, nil
	}
	if len(ours.Secrets) == 0 {
		return outcome{"same", "nothing to do: it has no secrets", noSecrets}, nil
	}
	missing := map[string]bool{} // keys that the worker needs for our set
	old := false
	for _, s := range ours.Secrets {
		old = old || s.Key != p.sealer.id
		if !w.keys[s.Key] {
			missing[s.Key] = true
		}
	}
	sends := there.wants(ours) // also if it doesn't know the app
	if !old && (!known || !sends) {
		return outcome{"same", "nothing to do: its secrets are sealed for this key already", "Its secrets are sealed for this key already."}, nil
	}

	// An earlier run ended between the worker's part and ours. What the worker has
	// is then the same values, and it may be able to open only its own.
	resealed := !sends && ours.resealing && there.SecretsRevision == ours.Revision && there.SecretsDigest != ours.digest()
	if !resealed && len(missing) > 0 {
		return did, refuse("the app server doesn't hold the key that its secrets are sealed for: %s", strings.Join(slices.Sorted(maps.Keys(missing)), ", "))
	}
	first, firstPage := "", ""
	if sends {
		if _, err := p.putSecrets(ctx, p.cloud(), app); err != nil {
			return did, err
		}
		first, firstPage = ". The app server got them first, as it had older ones", " The app server got them first, as it had older ones."
		if there.SecretsRevision == 0 {
			first, firstPage = ". The app server got them first, as it had none", " The app server got them first, as it had none."
		}
		if !old {
			return outcome{"done", "its secrets were sealed for this key already" + first, "Its secrets were sealed for this key already." + firstPage}, nil
		}
	}

	revision := ours.Revision
	var theirs *secretSet
	if resealed {
		theirs, err = p.reseal(ctx, app, ours, revision)
		if resealed = !isStatus(err, http.StatusConflict); resealed && err != nil { // or it was for a third key
			return did, err
		}
	}
	if !resealed {
		if revision, err = p.reserve(ctx, app, ours.Revision); err != nil {
			return did, err
		}
		if theirs, err = p.reseal(ctx, app, ours, revision); err != nil {
			return did, err
		}
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := p.keyRetired(ctx, tx, p.sealer.id); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, `UPDATE apps SET secrets_resealing = 0 WHERE name = $1 AND deleted IS NULL AND secrets_revision = $2`, app, revision)
		if err != nil {
			return err
		} else if n, _ := r.RowsAffected(); n == 0 {
			return refuse("%s changed meanwhile. Try again", app)
		}
		for name, s := range theirs.Secrets {
			if _, err := tx.ExecContext(ctx, `INSERT INTO secrets (app, name, key, sealed, revision) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (app, name, key) DO UPDATE SET sealed = excluded.sealed, revision = excluded.revision`, app, name, s.Key, s.Sealed, revision); err != nil {
				return err
			}
		}
		return p.audit(ctx, tx, by, app, "secrets.resealed", fmt.Sprintf("%d secrets, revision %d, key %s", len(theirs.Secrets), revision, p.sealer.id), "")
	}); err != nil {
		return did, err
	}
	n := len(theirs.Secrets)
	is := " are"
	if n == 1 {
		is = " is"
	}
	return outcome{"done", fmt.Sprintf("%d secrets are sealed for the new key now%s", n, first),
		capital(counted(n, "secret", "secrets")) + is + " sealed for the new key now." + firstPage}, nil
}

// reserve takes the next revision for what the worker is about to seal.
func (p *Publisher) reserve(ctx context.Context, app string, ours int64) (revision int64, err error) {
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := p.keyRetired(ctx, tx, p.sealer.id); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `UPDATE apps SET secrets_revision = secrets_revision + 1, secrets_resealing = secrets_revision + 1
			WHERE name = $1 AND deleted IS NULL AND secrets_revision = $2 RETURNING secrets_revision`, app, ours).Scan(&revision)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse("%s changed meanwhile. Try again", app)
		}
		return err
	})
	return revision, err
}

// reseal has the worker seal its copy of our set for our key. What was sealed for
// that key before must come back as it was: there may be no other copy of it.
func (p *Publisher) reseal(ctx context.Context, app string, ours *savedSet, revision int64) (*secretSet, error) {
	theirs, err := p.sealThere(ctx, p.cloud(), app, ours.names(), revision)
	if err != nil {
		return nil, err
	}
	if theirs.Revision != revision {
		return nil, p.nonsense(app, fmt.Sprintf("revision %d, where %d was asked for", theirs.Revision, revision))
	}
	taken := theirs.saved()
	for name, s := range ours.Secrets {
		if s.Key == p.sealer.id && taken.Secrets[name] != s {
			return nil, p.nonsense(app, name+" isn't what it was")
		}
	}
	return theirs, nil
}

// needed is why an app may still need a key.
type needed struct {
	app      string
	stranger bool   // that only the worker knows, so its name can be anything
	why      string // what the command says
	page     string // what the page says, if that is something else
}

func (n needed) String() string {
	if n.stranger {
		return fmt.Sprintf("%.60q: %s", n.app, n.why)
	}
	return n.app + ": " + n.why
}

func listed(why []needed) string {
	var all []string
	for _, n := range why {
		all = append(all, n.String())
	}
	return strings.Join(all, "\n")
}

// stillNeeded refuses to retire a key.
type stillNeeded []needed

func (s stillNeeded) Error() string {
	return "the key may still be needed. secrets-rekey replaces it.\n" + listed(s)
}

// whyNotRetire says for each app why a key must stay: its newest set may need it,
// here or in the worker. The worker doesn't say which keys its sets need, but if
// the digest is that of ours, so are the keys. It also opens each set to list it.
func (w *workerState) whyNotRetire(saved map[string]*savedSet, key string) (why []needed) {
	apps := slices.Concat(slices.Collect(maps.Keys(saved)), slices.Collect(maps.Keys(w.apps)))
	slices.Sort(apps)
	for _, app := range slices.Compact(apps) {
		ours := saved[app]
		there, known := w.apps[app]
		none := len(there.Secrets) == 0 && there.SecretsError == "" && !there.SecretsPlaintext
		if ours == nil {
			if !none {
				why = append(why, needed{app: app, stranger: true, why: "only the app server knows it and has secrets of it, and nobody can say for which key: delete it"})
			}
			continue
		}
		switch {
		case slices.ContainsFunc(slices.Collect(maps.Values(ours.Secrets)), func(s savedSecret) bool { return s.Key == key }):
			why = append(why, needed{app: app, why: "its newest secrets in the database are sealed for it"})
		case !known || none && len(ours.Secrets) == 0:
		case there.SecretsError != "":
			why = append(why, needed{app: app, why: "the app server can't open its secrets: " + strings.Join(strings.Fields(there.SecretsError), " "), page: there.cantOpen()})
		case there.SecretsPlaintext || there.SecretsRevision != ours.Revision || there.SecretsDigest != ours.digest():
			why = append(why, needed{app: app, why: "the app server has other secrets than the database. That passes by itself within a minute, or secrets-adopt settles it",
				page: "The app server has other secrets than the database. That passes by itself within a minute, or taking over what the app server has settles it."})
		}
	}
	return why
}

// adminSecretsRetire deletes what is sealed for a key that nothing needs any more,
// and sees to it that nothing more is sealed for it.
func (p *Publisher) adminSecretsRetire(rw http.ResponseWriter, r *http.Request) {
	deleted, err := p.retireKey(context.WithoutCancel(r.Context()), operator, r.PathValue("key"))
	if err != nil {
		http.Error(rw, "nothing was deleted: "+err.Error(), http.StatusConflict)
		return
	}
	fmt.Fprintf(rw, "deleted %d sealed values. Nothing in the database or on the app server is sealed for this key any more, and nothing will be: its private half can go\ndone\n", deleted)
}

func (p *Publisher) retireKey(ctx context.Context, by User, key string) (deleted int64, err error) {
	switch {
	case p.sealer == nil:
		return 0, refuse("SECRETS_PUBLIC_KEY is not set")
	case !keyIDRE.MatchString(key):
		return 0, refuse("that is not the ID of a key, which has 16 digits from 0 to f")
	case key == p.sealer.id:
		return 0, refuse("%s is the key in SECRETS_PUBLIC_KEY", key)
	}
	lock, err := p.holdSecrets(ctx)
	if err != nil {
		return 0, err
	}
	defer release(lock, secretsLock)
	w, err := p.worker.state(ctx)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errWorkerAway, err)
	}
	if !w.keys[p.sealer.id] {
		return 0, refuse(lacksOurKey+"%s", p.sealer.id)
	}
	// No secret is saved while this runs, by any copy, and later ones see that the
	// key is retired. If the worker got a set since it answered, this is refused.
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := p.ownKeyRetired(ctx, tx); err != nil {
			return err
		}
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM secrets JOIN apps ON apps.name = app WHERE key = $1 AND computer IS NULL) OR EXISTS (SELECT 1 FROM retired_keys WHERE id = $1)`, key).Scan(&known); err != nil {
			return err
		} else if !known && !w.keys[key] {
			return refuse("neither the database nor the worker knows the key %s", key)
		}
		saved, err := savedIn(ctx, tx)
		if err != nil {
			return err
		}
		if why := w.whyNotRetire(saved, key); len(why) > 0 {
			return stillNeeded(why)
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM secrets USING apps WHERE apps.name = app AND computer IS NULL AND key = $1`, key)
		if err != nil {
			return err
		}
		if deleted, err = result.RowsAffected(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO retired_keys VALUES ($1, $2) ON CONFLICT DO NOTHING`, key, time.Now().Unix()); err != nil {
			return err
		}
		return p.audit(ctx, tx, by, "", "secrets.key_retired", fmt.Sprintf("%s, %d values", key, deleted), news(by, "retired the key %s for secrets, and deleted %d sealed values", key, deleted))
	})
	return deleted, err
}

const lacksOurKey = "the worker doesn't hold the private key for SECRETS_PUBLIC_KEY, which is "

// ownKeyRetired is keyRetired for the operator.
func (p *Publisher) ownKeyRetired(ctx context.Context, q querier) error {
	err := p.keyRetired(ctx, q, p.sealer.id)
	if asked := (*userError)(nil); errors.As(err, &asked) {
		return refuse("the key in SECRETS_PUBLIC_KEY, %s, was retired", p.sealer.id)
	}
	return err
}

// secretsLock keeps the operator's commands for secrets apart, also those of the
// release before this one, which knows no other name for it.
const secretsLock = "secrets-adopt"

var errSecretsBusy = errors.New("this or another command for secrets runs already")

func (p *Publisher) holdSecrets(ctx context.Context) (*sql.Conn, error) {
	conn, err := hold(ctx, p.locks, secretsLock)
	if errors.Is(err, errLocked) {
		err = errSecretsBusy
	}
	return conn, err
}
