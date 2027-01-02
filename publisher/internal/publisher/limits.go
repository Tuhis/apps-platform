package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// atMost is how often one person may do something. It counts the audit log's
// rows of an event, so it holds across copies of the publisher, and deleting
// an app doesn't reset it.
type atMost struct {
	n     int
	in    time.Duration
	event string // recorded by the caller, in the same transaction or before the work
	what  string // for the operator and for the person: plural, and never text from outside
}

// Far above what an agent needs that fixes and deploys all evening.
var (
	maxCreated    = atMost{10, 24 * time.Hour, "app.created", "new apps"}
	maxDeployed   = atMost{200, 24 * time.Hour, "deploy.started", "deployments"}
	maxRolledBack = atMost{50, 24 * time.Hour, "rollback.started", "rollbacks"}
	maxStarted    = atMost{50, 24 * time.Hour, "start.started", "starts"}
	maxDownloaded = atMost{20, 24 * time.Hour, "data.downloaded", "data downloads"}
	maxUploaded   = atMost{100, time.Hour, "upload.started", "uploads"}
)

// maxUnderWay is how many deployments one person can have at the same time.
// They take turns with those of others: see turn. Each place counts for itself, or
// those that wait for a computer would hold up the cloud.
const maxUnderWay = 2

func mayDeploy(ctx context.Context, tx *sql.Tx, u User, app string) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM versions JOIN apps ON apps.name = app WHERE owner = $1 AND state NOT IN ('live', 'failed')
		AND computer IS NOT DISTINCT FROM (SELECT computer FROM apps WHERE name = $2)`, u.ID, app).Scan(&n); err != nil {
		return err
	} else if n >= maxUnderWay {
		return refuse("you have %d deployments under way, which is the most at the same time. Follow them with get_deployment, then call deploy again with the same upload_id", n)
	}
	return maxDeployed.allow(ctx, tx, u)
}

// allow refuses if the user has done it too often. The refusal says when to go
// on, or an agent would keep trying. Pass it to noted, outside the transaction.
func (m atMost) allow(ctx context.Context, tx *sql.Tx, u User) error {
	var n int
	var oldest int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(min(time), 0) FROM
		(SELECT time FROM audit WHERE user_id = $1 AND event = $2 AND time > $3 ORDER BY time DESC LIMIT $4) AS newest`,
		u.ID, m.event, time.Now().Add(-m.in).Unix(), m.n).Scan(&n, &oldest); err != nil || n < m.n {
		return err
	}
	next := time.Unix(oldest, 0).Add(m.in + time.Minute).UTC() // shown without seconds
	in := "an hour"
	if m.in != time.Hour {
		in = fmt.Sprintf("%d hours", int(m.in.Hours()))
	}
	return overLimit(m.what, "that is %d %s in %s, which is the most for one person. Don't try again now: the next is possible at %s UTC",
		m.n, m.what, in, next.Format("2006-01-02 15:04"))
}

// overLimit is a refusal that the operator should hear of.
func overLimit(what, format string, args ...any) error {
	return &userError{text: fmt.Sprintf(format, args...), limit: what}
}

// noted returns err. If it is a limit, that is recorded once a day for each
// person and limit, and the operator is told once a day for each person.
func (p *Publisher) noted(ctx context.Context, u User, app string, err error) error {
	var told *userError
	if !errors.As(err, &told) || told.limit == "" {
		return err
	}
	if e := inTx(ctx, p.db, func(tx *sql.Tx) error {
		var today, same int
		if err := tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE detail = $1) FROM audit WHERE user_id = $2 AND event = 'limit.reached' AND time > $3`,
			told.limit, u.ID, time.Now().Add(-24*time.Hour).Unix()).Scan(&today, &same); err != nil || same > 0 {
			return err
		}
		message := ""
		if today == 0 {
			message = u.Name + " reached a limit: " + told.limit
		}
		return p.audit(ctx, tx, u, app, "limit.reached", told.limit, message)
	}); e != nil {
		p.log.Error("recording a limit", "err", e)
	}
	return err
}
