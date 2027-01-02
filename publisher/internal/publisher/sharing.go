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
	"text/tabwriter"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// Who can open an app (docs/02-app-access.md). The database has the record, and
// OpenFGA a copy, from which the access check decides. A change is written to
// the record and then copied, always as the app's whole state.

const (
	// Any change of an app must fit in one write to OpenFGA, which takes 100
	// relations.
	maxGuests = 40

	accessChanged = "access.changed"
)

// sharing is what the record has about who can open an app.
type sharing struct {
	App      string
	Owner    string // an ID, like Guests
	Everyone bool   // everyone with a role
	Guests   []guest
	Deleted  bool

	revision                int64 // of the last change
	ownerSince, sharedSince int64 // the revisions that made the owner and Everyone so
}

type guest struct {
	ID, Name string // no name if they never visited and the login didn't tell
	full     string // first and last name, if we know it. Only for the console
	since    int64
	seen     int64 // when they first visited, 0 for never
}

// grants are what OpenFGA should have, with the revisions that added them.
func (s *sharing) grants() map[access.Grant]int64 {
	all := map[access.Grant]int64{}
	if s.Deleted {
		return all
	}
	for _, g := range s.Guests {
		all[access.Guest(g.ID)] = g.since
	}
	all[access.Owner(s.Owner)] = s.ownerSince
	if s.Everyone {
		all[access.Everyone] = s.sharedSince
	}
	return all
}

type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// getSharing reads the record of one app, or of all if app is "", deleted ones
// included. It is one query, so that what it returns was true at one time.
func getSharing(ctx context.Context, q rowsQuerier, app string) (map[string]*sharing, error) {
	rows, err := q.QueryContext(ctx, `SELECT apps.name, owner, everyone, deleted IS NOT NULL, access_rev, owner_rev, everyone_rev,
			coalesce(guests.user_id, ''), coalesce(users.name, l.name, ''), coalesce(rev, 0), coalesce(first_seen, 0), coalesce(users.full_name, l.full_name, '')
		FROM apps LEFT JOIN guests ON app = apps.name LEFT JOIN users ON users.id = guests.user_id LEFT JOIN login_people l ON l.user_id = guests.user_id
		WHERE $1 = '' OR apps.name = $1 ORDER BY apps.name, coalesce(users.name, l.name), guests.user_id`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]*sharing{}
	for rows.Next() {
		var s sharing
		var g guest
		if err := rows.Scan(&s.App, &s.Owner, &s.Everyone, &s.Deleted, &s.revision, &s.ownerSince, &s.sharedSince, &g.ID, &g.Name, &g.since, &g.seen, &g.full); err != nil {
			return nil, err
		}
		if all[s.App] == nil {
			all[s.App] = &s
		}
		if g.ID != "" {
			all[s.App].Guests = append(all[s.App].Guests, g)
		}
	}
	return all, rows.Err()
}

// readBoth reads the record of an app, and what OpenFGA has. One comes after the
// other, so it does both again if the record has changed meanwhile. haveErr says
// why what OpenFGA has isn't known.
func (p *Publisher) readBoth(ctx context.Context, app string) (s *sharing, have *access.AppAccess, haveErr, err error) {
	for range 5 {
		all, err := getSharing(ctx, p.db, app)
		if err != nil {
			return nil, nil, nil, err
		}
		before := s
		if s = all[app]; s == nil || s.Deleted {
			return nil, nil, nil, refuse("there is no app called %q", app)
		}
		if before != nil && before.revision == s.revision {
			return s, have, nil, nil
		}
		if have, haveErr = p.access.App(ctx, app); haveErr != nil {
			return s, nil, haveErr, nil
		}
	}
	return s, nil, errors.New("it was changed all the time"), nil
}

func (p *Publisher) accessLock(ctx context.Context, app string) (unlock func(), err error) {
	for end := time.Now().Add(p.accessWait); ; {
		unlock, err = p.tryLockIn(ctx, p.inner, "access "+app) // the caller may have the app's lock
		if !errors.Is(err, errLocked) || time.Now().After(end) {
			return unlock, err
		}
		if !pause(ctx, 50*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
}

// difference is a grant that the record has and OpenFGA doesn't, although it
// has that revision. Either could be right after a restore, so the operator
// decides, and until then nobody gets in by it.
type difference struct {
	app   string
	grant access.Grant
}

// copyAccess makes OpenFGA have what the record says about an app. It returns
// what it left out, and the revision that OpenFGA has now.
func (p *Publisher) copyAccess(ctx context.Context, app string) (left []difference, now int64, err error) {
	unlock, err := p.accessLock(ctx, app)
	if err != nil {
		return nil, 0, fmt.Errorf("copying who can open %s: %w", app, err)
	}
	defer unlock()
	return p.copyLocked(ctx, app)
}

// copyLocked needs accessLock. Should that be lost with the database, a write
// that comes late still changes nothing: see access.ChangeApp.
func (p *Publisher) copyLocked(ctx context.Context, app string) (left []difference, now int64, err error) {
	for range 8 {
		var done bool
		if left, now, done, err = p.copyOnce(ctx, app); done {
			return left, now, nil
		} else if err != nil && !errors.Is(err, access.ErrChanged) {
			break
		}
	}
	if err == nil {
		err = errors.New("there was always something left to do")
	}
	return nil, 0, fmt.Errorf("copying who can open %s: %w", app, err)
}

// copyOnce does one step. It isn't done until it finds nothing to do.
func (p *Publisher) copyOnce(ctx context.Context, app string) (left []difference, now int64, done bool, err error) {
	records, err := getSharing(ctx, p.db, app)
	if err != nil {
		return nil, 0, false, err
	}
	have, err := p.access.App(ctx, app)
	if err != nil {
		return nil, 0, false, err
	}
	record := records[app]
	d := compareAccess(app, record, have)
	if d.same() {
		return d.left, have.Revision, true, nil
	}
	if have.Revision < 0 {
		return nil, 0, false, p.access.ChangeApp(ctx, app, have, 0, nil, nil)
	}
	to := have.Revision + 1 // for an app that only OpenFGA knows
	if record != nil {
		if to = record.revision; to <= have.Revision {
			// There is something to remove, but the record isn't newer. The
			// grants keep their own revisions, so none looks new by this.
			return nil, 0, false, inTx(ctx, p.db, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE apps SET access_rev = greatest(access_rev, $1) + 1 WHERE name = $2`, have.Revision, app)
				return err
			})
		}
	}
	if err := p.access.ChangeApp(ctx, app, have, to, d.add, d.remove); err != nil {
		return nil, 0, false, err
	}
	p.log.Info("copied who can open an app", "app", app, "revision", to, "before", have.Revision, "added", fmt.Sprint(d.add), "removed", fmt.Sprint(d.remove))
	return nil, 0, false, nil
}

type accessDiff struct {
	add, remove []access.Grant
	left        []difference
	behind      bool // OpenFGA has an older revision, or more than one
}

func (d *accessDiff) same() bool { return !d.behind && d.add == nil && d.remove == nil }

// compareAccess never adds a grant that isn't newer than what OpenFGA has. A
// record that came back from a backup may have people who were removed since.
func compareAccess(app string, record *sharing, have *access.AppAccess) (d accessDiff) {
	var want map[access.Grant]int64
	if record != nil {
		want = record.grants()
		d.behind = record.revision > have.Revision
	}
	d.behind = d.behind || len(have.Late) > 0
	for g := range have.Grants {
		if _, ok := want[g]; !ok {
			d.remove = append(d.remove, g)
		}
	}
	for g, since := range want {
		if have.Grants[g] {
			continue
		}
		if since > have.Revision {
			d.add = append(d.add, g)
		} else {
			d.left = append(d.left, difference{app, g})
		}
	}
	slices.SortFunc(d.left, func(a, b difference) int { return strings.Compare(a.grant.String(), b.grant.String()) })
	return d
}

// nextRevision is newer than what the record and OpenFGA have about an app.
// OpenFGA may be ahead after a restore of the database.
func (p *Publisher) nextRevision(ctx context.Context, tx *sql.Tx, app string, have *access.AppAccess) (int64, error) {
	var last int64
	err := tx.QueryRowContext(ctx, `SELECT access_rev FROM apps WHERE name = $1`, app).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return max(last, have.Revision) + 1, err
}

// errNotCopied is for a change that is in the record and not in OpenFGA.
var errNotCopied = errors.New("the change is saved, but it isn't in force yet. That is tried again every few seconds")

// changeSharing changes the record in one transaction, and copies it. do gets
// the record as it is and the revision of the change, and returns what the audit
// log is to say. The error is errNotCopied if only the copying failed.
func (p *Publisher) changeSharing(ctx context.Context, u User, app string, do func(tx *sql.Tx, s *sharing, rev int64) (detail string, err error)) error {
	return p.changeSharingAnd(ctx, u, app, func(tx *sql.Tx, s *sharing, rev int64) (string, string, error) {
		detail, err := do(tx, s, rev)
		return detail, "", err
	})
}

// changeSharingAnd also sends the message that do returns, or none if it is empty.
func (p *Publisher) changeSharingAnd(ctx context.Context, u User, app string, do func(tx *sql.Tx, s *sharing, rev int64) (detail, message string, err error)) error {
	have, err := p.access.App(ctx, app)
	if err != nil {
		return errors.Join(errCantAsk, err)
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		all, err := getSharing(ctx, tx, app)
		if err != nil {
			return err
		}
		s := all[app]
		if s == nil || s.Deleted {
			return refuse("there is no app called %q", app)
		}
		rev, err := p.nextRevision(ctx, tx, app, have)
		if err != nil {
			return err
		}
		detail, message, err := do(tx, s, rev)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE apps SET access_rev = $1 WHERE name = $2`, rev, app); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, app, accessChanged, detail, message)
	}); err != nil {
		return err
	}
	if _, _, err := p.copyAccess(ctx, app); err != nil {
		p.log.Error("a change of who can open an app isn't in force", "app", app, "err", err)
		return errNotCopied
	}
	return nil
}

// setEveryone opens an app to everyone with a role, or only to its guests. They
// stay on the list either way. Repeating it does no harm, and renews the grant.
func setEveryone(ctx context.Context, tx *sql.Tx, app string, everyone bool, rev int64) (detail string, err error) {
	detail = "invited"
	if everyone {
		detail = "everyone"
	}
	_, err = tx.ExecContext(ctx, `UPDATE apps SET everyone = $1, everyone_rev = $2, access_set = true WHERE name = $3`, everyone, rev, app)
	return detail, err
}

// addGuest doesn't ask whether they have a role. joining says that they hold a
// place, as whoever comes through the link does.
func addGuest(ctx context.Context, tx *sql.Tx, s *sharing, user string, rev int64, joining bool) (detail string, err error) {
	if !access.UserID.MatchString(user) {
		return "", errors.New("not a user's ID")
	}
	if user == s.Owner {
		return "", refuse("%s is theirs already", s.App)
	}
	if !slices.ContainsFunc(s.Guests, func(g guest) bool { return g.ID == user }) {
		if len(s.Guests) >= maxGuests {
			return "", refuse("%s has %d guests, which is the most an app can have. Remove one first", s.App, len(s.Guests))
		}
		if n, err := room(ctx, tx, s.App); err != nil {
			return "", err
		} else if n == 0 && !joining {
			return "", refuse("%s has %d guests, and the last places are held for people who are joining through its link. Try again in ten minutes", s.App, len(s.Guests))
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO guests (app, user_id, rev, added) VALUES ($1, $2, $3, $4)
		ON CONFLICT (app, user_id) DO UPDATE SET rev = excluded.rev`, s.App, user, rev, time.Now().Unix())
	return "add " + user, err
}

func removeGuest(ctx context.Context, tx *sql.Tx, s *sharing, user string) (detail string, err error) {
	r, err := tx.ExecContext(ctx, `DELETE FROM guests WHERE app = $1 AND user_id = $2`, s.App, user)
	if err != nil {
		return "", err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return "", refuse("they aren't a guest of %s", s.App)
	}
	return "remove " + user, nil
}

// inForce returns an error while a change of who can open an app waits to be
// copied. It tries that once more itself.
func (p *Publisher) inForce(ctx context.Context, app string) error {
	if _, _, err := p.copyAccess(ctx, app); err != nil {
		return errors.Join(refuse("the last change of who can open %s isn't in force yet. Try again in a minute", app), err)
	}
	return nil
}

const compareEvery = time.Minute

// KeepAccess copies what waits, and compares everything now and then, until ctx
// ends. It must run on the leader only for its metrics: a second one does no harm.
func (p *Publisher) KeepAccess(ctx context.Context) {
	p.accessWaiting.Store(0)
	p.accessDiffers.Store(-1)
	copied := map[string]int64{} // what OpenFGA was last seen to have
	var next time.Time
	for {
		if !time.Now().Before(next) {
			found, err := p.compareAll(ctx, copied)
			if err == nil {
				next = time.Now().Add(compareEvery)
			} else if ctx.Err() == nil {
				p.log.Warn("comparing who may do what", "err", err)
			}
			if found != nil {
				p.accessDiffers.Store(int64(found.count()))
				if found.count() > 0 {
					p.log.Warn("who may do what isn't the same in OpenFGA as in the record: see `publisher admin access-compare`", "differences", found.count())
				}
			}
		}
		if err := p.copyWaiting(ctx, copied); err != nil && ctx.Err() == nil {
			p.log.Warn("copying who can open apps", "err", err)
		}
		if !pause(ctx, p.accessEvery) {
			return
		}
	}
}

// failedCopy stands in for a revision, for an app that a comparison couldn't put
// right. The record may not even know it.
const failedCopy = -2

func (p *Publisher) copyWaiting(ctx context.Context, copied map[string]int64) error {
	rows, err := p.db.QueryContext(ctx, `SELECT name, access_rev FROM apps`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var waiting []string
	for app, rev := range copied {
		if rev == failedCopy {
			waiting = append(waiting, app)
		}
	}
	for rows.Next() {
		var app string
		var rev int64
		if err := rows.Scan(&app, &rev); err != nil {
			return err
		}
		if had, ok := copied[app]; !ok || had != failedCopy && rev > had {
			waiting = append(waiting, app)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failed error
	n := 0
	for _, app := range waiting {
		_, now, err := p.copyAccess(ctx, app)
		if err != nil {
			failed = err // one stands for all: they are likely the same
			n++
			continue
		}
		copied[app] = now
	}
	p.accessWaiting.Store(int64(n))
	return failed
}

// found is what a comparison leaves for the operator.
type found struct {
	apps      []difference
	roles     []roleDifference
	operators []operatorDifference
}

// roleDifference is a role that isn't the last one in the audit log, "" for none
// at all there.
type roleDifference struct {
	user            string
	openfga, record access.Role
}

// operatorDifference is somebody who is an operator in OpenFGA and not after the
// last change in the audit log, or the other way around.
type operatorDifference struct {
	user            string
	openfga, record bool
}

func (f *found) count() int { return len(f.apps) + len(f.roles) + len(f.operators) }

// compareAll compares every app and role. It puts right what OpenFGA has too
// much and what is newer in the record, and returns the rest. With an error it may
// still have found something.
func (p *Publisher) compareAll(ctx context.Context, copied map[string]int64) (*found, error) {
	records, err := getSharing(ctx, p.db, "")
	if err != nil {
		return nil, err
	}
	people, have, err := p.access.All(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for app := range records {
		names[app] = true
	}
	for app := range have {
		names[app] = true
	}
	f := &found{}
	var failed error
	for _, app := range slices.Sorted(maps.Keys(names)) {
		if h := have[app]; h != nil {
			if d := compareAccess(app, records[app], h); d.same() && d.left == nil {
				copied[app] = h.Revision
				continue
			}
		}
		// The two were read one after the other, so this looks again.
		left, now, err := p.copyAccess(ctx, app)
		if err != nil {
			failed = err
			copied[app] = failedCopy
			continue
		}
		copied[app] = now
		f.apps = append(f.apps, left...)
	}
	if f.roles, f.operators, err = p.comparePeople(ctx, people); err != nil {
		return nil, err
	}
	return f, failed
}

// leftToDecide is what a comparison leaves for the operator, without copying
// anything. waiting are the apps that the leader still has to copy.
func (p *Publisher) leftToDecide(ctx context.Context) (f *found, waiting int, err error) {
	records, err := getSharing(ctx, p.db, "")
	if err != nil {
		return nil, 0, err
	}
	people, have, err := p.access.All(ctx)
	if err != nil {
		return nil, 0, err
	}
	names := map[string]bool{}
	for app := range records {
		names[app] = true
	}
	for app := range have {
		names[app] = true
	}
	f = &found{}
	for _, app := range slices.Sorted(maps.Keys(names)) {
		if s := records[app]; s == nil || s.Deleted {
			// What OpenFGA still has about it isn't the operator's to decide.
			if h := have[app]; h != nil {
				if d := compareAccess(app, s, h); !d.same() {
					waiting++
				}
			}
			continue
		}
		if h := have[app]; h != nil {
			if d := compareAccess(app, records[app], h); d.same() && d.left == nil {
				continue
			}
		}
		// The two were read one after the other, so this looks again.
		s, h, haveErr, err := p.readBoth(ctx, app)
		if told := (*userError)(nil); errors.As(err, &told) {
			continue // deleted meanwhile
		} else if err := errors.Join(err, haveErr); err != nil {
			return nil, 0, err
		}
		d := compareAccess(app, s, h)
		if !d.same() {
			waiting++
		}
		f.apps = append(f.apps, d.left...)
	}
	f.roles, f.operators, err = p.comparePeople(ctx, people)
	return f, waiting, err
}

// lastChanges are the newest ones of this kind in the audit log, by person.
func (p *Publisher) lastChanges(ctx context.Context, event string) (map[string]string, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT DISTINCT ON (split_part(detail, ' ', 1)) split_part(detail, ' ', 1), split_part(detail, ' ', 2)
		FROM audit WHERE event = $1 ORDER BY split_part(detail, ' ', 1), id DESC`, event)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	last := map[string]string{}
	for rows.Next() {
		var user, to string
		if err := rows.Scan(&user, &to); err != nil {
			return nil, err
		}
		last[user] = to
	}
	return last, rows.Err()
}

// comparePeople changes nobody's role, and makes nobody an operator: which side
// is right can't be told.
func (p *Publisher) comparePeople(ctx context.Context, now *access.Standing) (roles []roleDifference, operators []operatorDifference, err error) {
	differ := func() error {
		roles, operators = nil, nil
		paused, err := pauses(ctx, p.db)
		if err != nil {
			return err
		}
		now := withPauses(now, paused) // what they get back must be right too
		last, err := p.lastChanges(ctx, roleChanged)
		if err != nil {
			return err
		}
		users := maps.Clone(now.Roles)
		for user, role := range last {
			users[user] = access.Role(role)
		}
		for _, user := range slices.Sorted(maps.Keys(users)) {
			d := roleDifference{user, now.Roles[user], access.Role(last[user])}
			if d.openfga == "" {
				d.openfga = access.None
			}
			if d.openfga != d.record {
				roles = append(roles, d)
			}
		}
		if last, err = p.lastChanges(ctx, operatorChanged); err != nil {
			return err
		}
		either := maps.Clone(now.Operators)
		for user := range last {
			either[user] = true
		}
		for _, user := range slices.Sorted(maps.Keys(either)) {
			if d := (operatorDifference{user, now.Operators[user], last[user] == "on"}); d.openfga != d.record {
				operators = append(operators, d)
			}
		}
		return nil
	}
	if err := differ(); err != nil || roles == nil && operators == nil {
		return nil, nil, err
	}
	// Perhaps one is being changed.
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	if now, err = p.access.Standing(ctx); err != nil {
		return nil, nil, err
	}
	err = differ()
	return roles, operators, err
}

func (p *Publisher) sharingRoutes(handle func(pattern string, f func(ctx context.Context, rw http.ResponseWriter, r *http.Request) error)) {
	handle("GET /access/{app}", p.adminAccess)
	handle("POST /access/{app}/{what}", p.adminShare)
	handle("POST /access/{app}/{what}/{who}", p.adminShare)
	handle("GET /access-compare", p.adminCompare)
	handle("POST /access-compare/{what}/{app}", p.adminSettle)
	handle("POST /access-compare/{what}/{app}/{who}", p.adminSettle)
	handle("GET /access-ask-all", p.adminAskAll)
	handle("POST /access-close-all", p.adminCloseAll)
}

// adminAccess shows who can open an app.
func (p *Publisher) adminAccess(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	app := r.PathValue("app")
	s, have, haveErr, err := p.readBoth(ctx, app)
	if err != nil {
		return err
	}
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	roles, rolesErr := p.access.Roles(ctx)
	paused, err := pauses(ctx, p.db)
	if err != nil {
		return err
	}
	note := func(g access.Grant, user string) string {
		var notes []string
		if haveErr == nil && !have.Grants[g] {
			notes = append(notes, "not in force")
		}
		if paused[user] != nil {
			notes = append(notes, "paused, so they can't open it")
		} else if user != "" && rolesErr == nil && roles[user] == "" {
			notes = append(notes, "no role, so they can't open it")
		}
		if notes == nil {
			return ""
		}
		return " — " + strings.Join(notes, ", ")
	}
	if s.Everyone {
		fmt.Fprintf(rw, "%s is open to all viewers%s\n", app, note(access.Everyone, ""))
	} else {
		fmt.Fprintf(rw, "%s is invite-only\n", app)
	}
	fmt.Fprintf(rw, "author: %s%s\n", called(names[s.Owner], s.Owner), note(access.Owner(s.Owner), s.Owner))
	for _, g := range s.Guests {
		fmt.Fprintf(rw, "guest: %s%s\n", called(names[g.ID], g.ID), note(access.Guest(g.ID), g.ID))
	}
	if err := errors.Join(haveErr, rolesErr); err != nil {
		fmt.Fprintln(rw, "Whether that is in force isn't known:", err)
		return nil
	}
	switch d := compareAccess(app, s, have); {
	case !d.same():
		fmt.Fprintln(rw, "The last change isn't in force yet. That is tried again every few seconds.")
	case d.left != nil:
		fmt.Fprintln(rw, "OpenFGA doesn't have all of it: see `admin access-compare`.")
	default:
		fmt.Fprintln(rw, "That is in force.")
	}
	return nil
}

func (p *Publisher) names(ctx context.Context) (map[string]string, error) {
	people, err := p.known(ctx)
	names := map[string]string{}
	for _, u := range people {
		names[u.id] = u.name
	}
	return names, err
}

// called names a person so that nobody can be mistaken for them.
func called(name, id string) string {
	if name == "" {
		return id
	}
	return fmt.Sprintf("%s (%s)", name, id)
}

func (p *Publisher) adminShare(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	app, what, who := r.PathValue("app"), r.PathValue("what"), r.PathValue("who")
	var user string
	switch what {
	case "everyone", "invited":
		if who != "" {
			return refuse("%s takes no name", what)
		}
	case "add", "remove":
		if who == "" {
			return refuse("say who: a username or an ID")
		}
		now, err := p.standing(ctx)
		if err != nil {
			return err
		}
		if user, _, err = p.findPerson(ctx, who, now); err != nil {
			return err
		}
		if what == "add" && now.Roles[user] == "" {
			return refuse("%s has no role, so they couldn't open it. Give them one first: `admin role`", who)
		}
	default:
		return refuse("it must be everyone, invited, add or remove")
	}
	if err := p.setSharing(ctx, operator, app, what, user); err != nil {
		return err
	}
	return p.adminAccess(ctx, rw, r)
}

// setSharing is an operator's change: everyone, invited, or to add or remove a
// user. It doesn't ask whether they have a role.
func (p *Publisher) setSharing(ctx context.Context, by User, app, what, user string) error {
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	who := called(names[user], user)
	message := map[string]string{
		"everyone": news(by, "opened %s to everyone here", app),
		"invited":  news(by, "made %s invite-only", app),
		"add":      news(by, "made %s a guest of %s", who, app),
		"remove":   news(by, "removed %s from the guests of %s", who, app),
	}[what]
	return p.changeSharingAnd(ctx, by, app, func(tx *sql.Tx, s *sharing, rev int64) (detail, _ string, err error) {
		switch what {
		case "add":
			detail, err = addGuest(ctx, tx, s, user, rev, false)
		case "remove":
			detail, err = removeGuest(ctx, tx, s, user)
		default:
			detail, err = setEveryone(ctx, tx, app, what == "everyone", rev)
		}
		return detail, message, err
	})
}

func (p *Publisher) adminCompare(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	f, failed := p.compareAll(ctx, map[string]int64{})
	if failed != nil {
		if f == nil || f.count() == 0 {
			return failed
		}
		fmt.Fprintf(rw, "THIS ISN'T ALL, as something failed: %v\n", failed)
	} else if f.count() == 0 {
		fmt.Fprintln(rw, "no differences")
		return nil
	}
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	if f.apps != nil {
		fmt.Fprintln(rw, "In the record, but not in OpenFGA, so they don't get in. To let them in: access-compare give <app> [<who>]. To take them out of the record: access-compare drop <app> [<who>].")
		w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "APP\tWHO\tID")
		for _, d := range f.apps {
			id := d.grant.User()
			fmt.Fprintf(w, "%s\t%s\t%s\n", d.app, kindOf(d.grant)+names[id], id)
		}
		w.Flush()
	}
	if f.roles != nil {
		fmt.Fprintln(rw, "Roles that aren't the last ones in the audit log. The one in OpenFGA counts. Set the right one with `admin role`.")
		w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tID\tOPENFGA\tAUDIT LOG")
		for _, d := range f.roles {
			record := d.record
			if record == "" {
				record = "never set"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", names[d.user], d.user, d.openfga, record)
		}
		w.Flush()
	}
	if f.operators != nil {
		fmt.Fprintln(rw, "Operators who differ from the audit log. OpenFGA counts. Set the right one with `admin operator`.")
		w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tID\tOPENFGA\tAUDIT LOG")
		say := map[bool]string{true: "operator", false: "not one"}
		for _, d := range f.operators {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", names[d.user], d.user, say[d.openfga], say[d.record])
		}
		w.Flush()
	}
	return nil
}

func kindOf(g access.Grant) string {
	switch {
	case g == access.Everyone:
		return "everyone"
	case g == access.Owner(g.User()):
		return "author "
	}
	return "guest "
}

// adminSettle decides what a comparison found: "give" says that the record is
// right, "drop" that OpenFGA is.
func (p *Publisher) adminSettle(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	app, what, who := r.PathValue("app"), r.PathValue("what"), r.PathValue("who")
	if what != "give" && what != "drop" {
		return refuse("it must be give or drop")
	}
	user := ""
	if who != "" && who != "everyone" {
		now, err := p.standing(ctx)
		if err != nil {
			return err
		}
		if user, _, err = p.findPerson(ctx, who, now); err != nil {
			return err
		}
	}
	if err := p.settle(ctx, operator, app, what, who == "", user); err != nil {
		return err
	}
	return p.adminAccess(ctx, rw, r)
}

// settle does so for all differences about an app, or for those about one user,
// who is "" for everyone.
func (p *Publisher) settle(ctx context.Context, by User, app, what string, all bool, user string) error {
	left, _, err := p.copyAccess(ctx, app)
	if err != nil {
		return err
	}
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	var settle []access.Grant
	for _, d := range left {
		if all || d.grant.User() == user {
			settle = append(settle, d.grant)
		}
	}
	if settle == nil {
		return refuse("there is no such difference")
	}
	return p.changeSharingAnd(ctx, by, app, func(tx *sql.Tx, s *sharing, rev int64) (string, string, error) {
		var done, whom []string
		for _, g := range settle {
			if _, there := s.grants()[g]; !there { // changed meanwhile
				continue
			}
			var err error
			switch id := g.User(); {
			case what == "drop" && g == access.Owner(id):
				return "", "", refuse("%s is its author's. Give it back to them, or delete it", app)
			case what == "give" && g == access.Everyone:
				// Not setEveryone: that somebody chose this isn't known.
				_, err = tx.ExecContext(ctx, `UPDATE apps SET everyone_rev = $1 WHERE name = $2`, rev, app)
			case g == access.Everyone:
				_, err = setEveryone(ctx, tx, app, false, rev)
			case g == access.Owner(id):
				_, err = tx.ExecContext(ctx, `UPDATE apps SET owner_rev = $1 WHERE name = $2`, rev, app)
			case what == "give":
				_, err = addGuest(ctx, tx, s, id, rev, false)
			default:
				_, err = removeGuest(ctx, tx, s, id)
			}
			if err != nil {
				return "", "", err
			}
			done = append(done, g.String())
			text := kindOf(g)
			if id := g.User(); id != "" {
				text += called(names[id], id)
			}
			whom = append(whom, text)
		}
		if done == nil {
			return "", "", refuse("there is no such difference any more")
		}
		message := news(by, "let in again what the record of %s says: %s", app, strings.Join(whom, ", "))
		if what == "drop" {
			message = news(by, "took out of the record of %s: %s", app, strings.Join(whom, ", "))
		}
		return what + " " + strings.Join(done, ", "), message, nil
	})
}

// adminAskAll asks what the access check would, about everyone with a role and
// every app. It is for before the check asks it (docs/02-app-access.md,
// "Turning it on"), and changes nothing.
func (p *Publisher) adminAskAll(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	let, all, names, err := p.askAll(ctx)
	refused := 0
	for _, a := range all {
		for _, user := range a.refused {
			refused++
			fmt.Fprintf(rw, "%s: not %s\n", a.app, called(names[user], user))
		}
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(rw, "%d times yes, %d times no\n", let, refused)
	return nil
}

// asked is who with a role doesn't get into an app.
type asked struct {
	app     string
	refused []string // IDs
}

// askAll returns with an error what it has until then.
func (p *Publisher) askAll(ctx context.Context) (let int, asks []asked, names map[string]string, err error) {
	roles, err := p.access.Roles(ctx)
	if err != nil {
		return 0, nil, nil, err
	}
	all, err := getSharing(ctx, p.db, "")
	if err != nil {
		return 0, nil, nil, err
	}
	if names, err = p.names(ctx); err != nil {
		return 0, nil, nil, err
	}
	for _, app := range slices.Sorted(maps.Keys(all)) {
		if all[app].Deleted {
			continue
		}
		asks = append(asks, asked{app: app})
		a := &asks[len(asks)-1]
		for _, user := range slices.Sorted(maps.Keys(roles)) {
			_, ok, err := p.access.MayOpen(ctx, user, app)
			if err != nil {
				return let, asks, names, fmt.Errorf("no answer about %s and %s: %w", app, called(names[user], user), err)
			}
			if ok {
				let++
				continue
			}
			a.refused = append(a.refused, user)
		}
	}
	return let, asks, names, nil
}

// guestOf are the apps on whose lists someone is.
func (p *Publisher) guestOf(ctx context.Context, user string) (apps []string, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT app FROM guests WHERE user_id = $1 ORDER BY app`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var app string
		if err := rows.Scan(&app); err != nil {
			return nil, err
		}
		apps = append(apps, app)
	}
	return apps, rows.Err()
}
