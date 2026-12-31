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
func (p *Publisher) keyRetired(ctx context.Context, q querier) error {
	var retired bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM retired_keys WHERE id = $1)`, p.sealer.id).Scan(&retired); err != nil || !retired {
		return err
	}
	p.log.Error("the key in SECRETS_PUBLIC_KEY was retired", "key", p.sealer.id)
	return refuse("nothing was changed: this copy of the publisher still seals secrets for a key that was retired. Tell the operator")
}

func (p *Publisher) adminSecretsRekey(rw http.ResponseWriter, r *http.Request) {
	p.eachApp(rw, r, p.rekeyOne, func(ctx context.Context, say func(format string, args ...any)) {
		w, err := p.worker.state(ctx)
		keys, keysErr := p.otherKeys(ctx)
		saved, savedErr := p.savedSecrets(ctx)
		if err := errors.Join(err, keysErr, savedErr); err != nil {
			say("whether an old key is still needed isn't known: %v", err)
			return
		}
		for _, key := range keys {
			if why := w.whyNotRetire(saved, key); len(why) > 0 {
				say("the key %s can't be retired yet:\n  %s", key, strings.Join(why, "\n  "))
			} else {
				say("nothing needs the key %s any more: secrets-retire %[1]s deletes what is still sealed for it", key)
			}
		}
	})
}

// otherKeys are those that the database has values for, and that aren't ours.
func (p *Publisher) otherKeys(ctx context.Context) (keys []string, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT DISTINCT key FROM secrets WHERE key != $1 ORDER BY key`, p.sealer.id)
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

// rekeyOne has the worker seal an app's set for our key, and saves that. It
// returns what the operator should read. The app isn't restarted.
func (p *Publisher) rekeyOne(ctx context.Context, app string) (string, error) {
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return "", err
	}
	defer unlock()
	ours, err := p.savedOf(ctx, app)
	if errors.Is(err, sql.ErrNoRows) {
		return "nothing done: it was deleted meanwhile", nil
	} else if err != nil {
		return "", err
	}
	if n, err := unfinished(ctx, p.db, app); err != nil {
		return "", err
	} else if n != 0 {
		return "", refuse("version %d is still being deployed. Run this again after that", n)
	}
	w, err := p.worker.state(ctx)
	if err != nil {
		return "", err
	}
	there, known := w.apps[app]
	if there.plaintext() || there.SecretsPlaintext || there.ahead(ours) {
		return "nothing done: the app server has secrets that aren't in the database, or newer ones. Run secrets-adopt, and then this again", nil
	}
	if len(ours.Secrets) == 0 {
		return "nothing to do: it has no secrets", nil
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
		return "nothing to do: its secrets are sealed for this key already", nil
	}

	// An earlier run ended between the worker's part and ours. What the worker has
	// is then the same values, and it may be able to open only its own.
	resealed := !sends && ours.resealing && there.SecretsRevision == ours.Revision && there.SecretsDigest != ours.digest()
	if !resealed && len(missing) > 0 {
		return "", refuse("the app server doesn't hold the key that its secrets are sealed for: %s", strings.Join(slices.Sorted(maps.Keys(missing)), ", "))
	}
	first := ""
	if sends {
		if _, err := p.putSecrets(ctx, app); err != nil {
			return "", err
		}
		first = ". The app server got them first, as it had older ones"
		if there.SecretsRevision == 0 {
			first = ". The app server got them first, as it had none"
		}
		if !old {
			return "its secrets were sealed for this key already" + first, nil
		}
	}

	revision := ours.Revision
	var theirs *secretSet
	if resealed {
		theirs, err = p.reseal(ctx, app, ours, revision)
		if resealed = !isStatus(err, http.StatusConflict); resealed && err != nil { // or it was for a third key
			return "", err
		}
	}
	if !resealed {
		if revision, err = p.reserve(ctx, app, ours.Revision); err != nil {
			return "", err
		}
		if theirs, err = p.reseal(ctx, app, ours, revision); err != nil {
			return "", err
		}
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := p.keyRetired(ctx, tx); err != nil {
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
		return p.audit(ctx, tx, operator, app, "secrets.resealed", fmt.Sprintf("%d secrets, revision %d, key %s", len(theirs.Secrets), revision, p.sealer.id), "")
	}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d secrets are sealed for the new key now%s", len(theirs.Secrets), first), nil
}

// reserve takes the next revision for what the worker is about to seal.
func (p *Publisher) reserve(ctx context.Context, app string, ours int64) (revision int64, err error) {
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := p.keyRetired(ctx, tx); err != nil {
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
	theirs, err := p.sealThere(ctx, app, ours.names(), revision)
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

// whyNotRetire says for each app why a key must stay: its newest set may need it,
// here or in the worker. The worker doesn't say which keys its sets need, but if
// the digest is that of ours, so are the keys. It also opens each set to list it.
func (w *workerState) whyNotRetire(saved map[string]*savedSet, key string) (why []string) {
	apps := slices.Concat(slices.Collect(maps.Keys(saved)), slices.Collect(maps.Keys(w.apps)))
	slices.Sort(apps)
	for _, app := range slices.Compact(apps) {
		ours := saved[app]
		there, known := w.apps[app]
		none := len(there.Secrets) == 0 && there.SecretsError == "" && !there.SecretsPlaintext
		if ours == nil {
			if !none {
				why = append(why, fmt.Sprintf("%.60q: only the app server knows it and has secrets of it, and nobody can say for which key: delete it", app))
			}
			continue
		}
		switch {
		case slices.ContainsFunc(slices.Collect(maps.Values(ours.Secrets)), func(s savedSecret) bool { return s.Key == key }):
			why = append(why, app+": its newest secrets in the database are sealed for it")
		case !known || none && len(ours.Secrets) == 0:
		case there.SecretsError != "":
			why = append(why, app+": the app server can't open its secrets: "+strings.Join(strings.Fields(there.SecretsError), " "))
		case there.SecretsPlaintext || there.SecretsRevision != ours.Revision || there.SecretsDigest != ours.digest():
			why = append(why, app+": the app server has other secrets than the database. That passes by itself within a minute, or secrets-adopt settles it")
		}
	}
	return why
}

// adminSecretsRetire deletes what is sealed for a key that nothing needs any more,
// and sees to it that nothing more is sealed for it.
func (p *Publisher) adminSecretsRetire(rw http.ResponseWriter, r *http.Request) {
	deleted, err := p.retireKey(context.WithoutCancel(r.Context()), r.PathValue("key"))
	if err != nil {
		http.Error(rw, "nothing was deleted: "+err.Error(), http.StatusConflict)
		return
	}
	fmt.Fprintf(rw, "deleted %d sealed values. Nothing in the database or on the app server is sealed for this key any more, and nothing will be: its private half can go\ndone\n", deleted)
}

func (p *Publisher) retireKey(ctx context.Context, key string) (deleted int64, err error) {
	switch {
	case p.sealer == nil:
		return 0, errors.New("SECRETS_PUBLIC_KEY is not set")
	case !keyIDRE.MatchString(key):
		return 0, errors.New("that is not the ID of a key, which has 16 digits from 0 to f")
	case key == p.sealer.id:
		return 0, errors.New(key + " is the key in SECRETS_PUBLIC_KEY")
	}
	unlock, err := p.secretsLock(ctx)
	if err != nil {
		return 0, err
	}
	defer unlock()
	w, err := p.worker.state(ctx)
	if err != nil {
		return 0, fmt.Errorf("the worker doesn't answer: %w", err)
	}
	if !w.keys[p.sealer.id] {
		return 0, errors.New(lacksOurKey + p.sealer.id)
	}
	// No secret is saved while this runs, by any copy, and later ones see that the
	// key is retired. If the worker got a set since it answered, this is refused.
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := p.ownKeyRetired(ctx, tx); err != nil {
			return err
		}
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM secrets WHERE key = $1) OR EXISTS (SELECT 1 FROM retired_keys WHERE id = $1)`, key).Scan(&known); err != nil {
			return err
		} else if !known && !w.keys[key] {
			return errors.New("neither the database nor the worker knows the key " + key)
		}
		saved, err := savedIn(ctx, tx)
		if err != nil {
			return err
		}
		if why := w.whyNotRetire(saved, key); len(why) > 0 {
			return errors.New("the key may still be needed. secrets-rekey replaces it.\n" + strings.Join(why, "\n"))
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE key = $1`, key)
		if err != nil {
			return err
		}
		if deleted, err = result.RowsAffected(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO retired_keys VALUES ($1, $2) ON CONFLICT DO NOTHING`, key, time.Now().Unix()); err != nil {
			return err
		}
		return p.audit(ctx, tx, operator, "", "secrets.key_retired", fmt.Sprintf("%s, %d values", key, deleted), "")
	})
	return deleted, err
}

const lacksOurKey = "the worker doesn't hold the private key for SECRETS_PUBLIC_KEY, which is "

// ownKeyRetired is keyRetired for the operator.
func (p *Publisher) ownKeyRetired(ctx context.Context, q querier) error {
	err := p.keyRetired(ctx, q)
	if asked := (*userError)(nil); errors.As(err, &asked) {
		return errors.New("the key in SECRETS_PUBLIC_KEY, " + p.sealer.id + ", was retired")
	}
	return err
}

// secretsLock keeps the operator's commands for secrets apart, also those of the
// release before this one.
func (p *Publisher) secretsLock(ctx context.Context) (unlock func(), err error) {
	unlock, err = p.tryLock(ctx, "secrets-adopt")
	if errors.Is(err, errLocked) {
		return nil, errors.New("this or another command for secrets runs already")
	}
	return unlock, err
}
