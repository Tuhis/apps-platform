package publisher

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"time"
)

// Several copies of the publisher share the database and the files. Any of them
// answers requests. What must happen once is behind a lock in the database,
// which is gone when the copy that holds it is, or its connection.

var errLocked = errors.New("locked")

// tryLock takes a lock, or returns errLocked if any copy has it.
func (p *Publisher) tryLock(ctx context.Context, name string) (unlock func(), err error) {
	return p.tryLockIn(ctx, p.locks, name)
}

func (p *Publisher) tryLockIn(ctx context.Context, pool *sql.DB, name string) (unlock func(), err error) {
	conn, err := hold(ctx, pool, name)
	if err != nil {
		return nil, err
	}
	return func() { release(conn, name) }, nil
}

// hold takes a lock and returns the connection it lives in.
func hold(ctx context.Context, pool *sql.DB, name string) (*sql.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := pool.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var got bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, name).Scan(&got); err != nil {
		drop(conn) // it may have the lock
		return nil, err
	}
	if !got {
		conn.Close()
		return nil, errLocked
	}
	return conn, nil
}

func release(conn *sql.Conn, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var had bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, name).Scan(&had); err != nil || !had {
		drop(conn)
		return
	}
	conn.Close()
}

// held says whether anyone has a lock, or if holder isn't 0, whether that process
// of the database has it.
func (p *Publisher) held(ctx context.Context, name string, holder int) (yes bool, err error) {
	err = p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 1 AND granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		AND (classid::bigint << 32) | objid::bigint = hashtextextended($1, 0) AND $2 IN (0, pid))`, name, holder).Scan(&yes)
	return yes, err
}

// drop ends the connection instead of giving it back to the pool, and with it
// what it has locked.
func drop(conn *sql.Conn) {
	conn.Raw(func(any) error { return driver.ErrBadConn })
	conn.Close()
}

// lock keeps other changes off an app while it changes on the worker, so that
// two changes can't leave the record saying something else than what runs. It
// doesn't wait: the caller is an agent that can try again. Should the database
// fail over meanwhile, the lock is lost, and the worker's own remains: it does
// one thing at a time to an app.
func (p *Publisher) lock(ctx context.Context, app string) (unlock func(), err error) {
	unlock, err = p.tryLock(ctx, "app "+app)
	if errors.Is(err, errLocked) {
		return nil, refuse("another change to %s is under way. Try again in a minute", app)
	}
	return unlock, err
}

const leadTimeout = 5 * time.Second

// Lead runs jobs while this copy is the leader, until ctx ends. It stops them
// within leadEvery + leadTimeout of losing the database, which is before the
// server gives the lock of a silent connection to someone else (openDB). A job
// must still bear to run twice for a moment.
func (p *Publisher) Lead(ctx context.Context, jobs ...func(context.Context)) {
	const name = "leader"
	for {
		conn, err := hold(ctx, p.locks, name)
		if err == nil {
			p.lead(ctx, conn, jobs)
			release(conn, name)
		} else if !errors.Is(err, errLocked) && ctx.Err() == nil {
			p.log.Warn("trying to lead", "err", err)
		}
		if !pause(ctx, p.leadEvery) {
			return
		}
	}
}

func (p *Publisher) lead(ctx context.Context, conn *sql.Conn, jobs []func(context.Context)) {
	p.log.Info("leading")
	p.logsAt.Store(time.Now().Unix()) // what came before is another's to tell
	p.alarmsAlive.Store(time.Now().Unix())
	p.workerUp.Store(-1)
	p.secretsDiffer.Store(-1)
	p.leading.Store(true)
	ctx, stop := context.WithCancel(ctx)
	var running sync.WaitGroup
	for _, job := range jobs {
		running.Go(func() { job(ctx) })
	}
	for pause(ctx, p.leadEvery) {
		check, cancel := context.WithTimeout(ctx, leadTimeout)
		_, err := conn.ExecContext(check, `SELECT 1`)
		cancel()
		if err != nil && ctx.Err() == nil {
			p.log.Warn("no longer leading", "err", err)
			break
		}
	}
	p.leading.Store(false)
	stop()
	running.Wait()
}
