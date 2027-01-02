package publisher

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	pointEvery = 10 * time.Minute
	keepPoints = 30 * 24 * time.Hour
	keepHits   = 1000 // of one app
)

// remember adds the report to the history. A report counts once, however many
// copies of the publisher write it down. The apps are those of the record.
func (p *Publisher) remember(ctx context.Context, use *usage, before map[string]int64) (peaks map[string]int64, err error) {
	type sample struct {
		App                              string
		Memory, Highest, CPU, Data       int64
		MemoryLimit, CPULimit, DataLimit int64
	}
	type hit struct {
		App, Kind   string
		Time, Value int64
	}
	at, step := use.At.Unix(), int64(pointEvery.Seconds())
	samples, hits := []sample{}, []hit{}
	peaks = map[string]int64{}
	for name, a := range use.Apps {
		// A peak between two looks shows only in the worker's own highest.
		highest := a.Memory
		if was, ok := before[name]; ok && a.MemoryPeak > was {
			highest = max(highest, a.MemoryPeak)
		}
		peaks[name] = a.MemoryPeak
		samples = append(samples, sample{name, a.Memory, highest, a.MilliCPU, a.Data, a.Limits.MemoryMB, a.Limits.MilliCPU, a.Limits.DataMB})
		for _, e := range a.Events {
			if e.At >= at-int64(keepPoints.Seconds()) {
				hits = append(hits, hit{name, e.Kind, e.At, e.Value})
			}
		}
	}
	newPoints, err := json.Marshal(samples)
	if err != nil {
		return before, err
	}
	newHits, err := json.Marshal(hits)
	if err != nil {
		return before, err
	}
	// Other changes wait meanwhile. What this misses, the next report has.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO points
			SELECT name, $2::bigint, $3::bigint, 1, "Memory", "Highest", "Memory", "CPU", "CPU", "CPU", "Data", "Data", "Data", "MemoryLimit", "CPULimit", "DataLimit"
				FROM json_to_recordset($1::json) AS s("App" text, "Memory" bigint, "Highest" bigint, "CPU" bigint, "Data" bigint, "MemoryLimit" bigint, "CPULimit" bigint, "DataLimit" bigint)
				JOIN apps ON name = "App" WHERE deleted IS NULL AND created <= $3
			ON CONFLICT (app, time) DO UPDATE SET read = excluded.read, samples = points.samples + 1,
				memory = excluded.memory, memory_max = greatest(points.memory_max, excluded.memory_max), memory_sum = points.memory_sum + excluded.memory_sum,
				cpu = excluded.cpu, cpu_max = greatest(points.cpu_max, excluded.cpu_max), cpu_sum = points.cpu_sum + excluded.cpu_sum,
				data = excluded.data, data_max = greatest(points.data_max, excluded.data_max), data_sum = points.data_sum + excluded.data_sum,
				memory_limit = excluded.memory_limit, cpu_limit = excluded.cpu_limit, data_limit = excluded.data_limit
			WHERE points.read < excluded.read`, string(newPoints), at/step*step, at); err != nil {
			return err
		}
		const from = ` FROM json_to_recordset($1::json) AS h("App" text, "Kind" text, "Time" bigint, "Value" bigint) `
		if _, err := tx.ExecContext(ctx, `INSERT INTO hits SELECT name, "Time", "Kind", max("Value")`+from+`
			JOIN apps ON name = "App" WHERE deleted IS NULL AND created <= "Time" GROUP BY name, "Time", "Kind"
			ON CONFLICT (app, time, kind) DO UPDATE SET value = excluded.value WHERE hits.value < excluded.value`, string(newHits)); err != nil {
			return err
		}
		// An app that ran out of memory had that much, if only for an instant.
		_, err := tx.ExecContext(ctx, `UPDATE points SET memory_max = greatest(memory_max, most) FROM
			(SELECT "App", "Time" / $2 * $2 AS point, max("Value") << 20 AS most`+from+`WHERE "Kind" = 'memory' GROUP BY 1, 2) AS h
			WHERE app = "App" AND time = point AND memory_max < most`, string(newHits), step)
		return err
	})
	if err != nil {
		return before, err
	}
	return peaks, nil
}

// forget removes what is too old, and what a release that doesn't know the
// history has left of deleted apps.
func (p *Publisher) forget(ctx context.Context) error {
	for _, table := range []string{"points", "hits"} {
		if _, err := p.db.ExecContext(ctx, `DELETE FROM `+table+` USING apps WHERE app = name AND
			(time < unixepoch() - $1 OR deleted IS NOT NULL OR time < created - $2)`, int64(keepPoints.Seconds()), int64(pointEvery.Seconds())); err != nil {
			return err
		}
	}
	_, err := p.db.ExecContext(ctx, `DELETE FROM hits USING (SELECT app, time, kind, row_number() OVER (PARTITION BY app ORDER BY time DESC, kind) AS n FROM hits) AS old
		WHERE n > $1 AND hits.app = old.app AND hits.time = old.time AND hits.kind = old.kind`, keepHits)
	return err
}

// measured is what was used of one thing during a point's time. The limit is 0
// if there was none.
type measured struct{ Highest, Average, Limit int64 }

type point struct {
	Time              int64 // when it begins
	Memory, CPU, Data measured
}

// history is an app's points since a time, each for step seconds.
func (p *Publisher) history(ctx context.Context, app string, from, step int64) ([]point, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT time / $3 * $3 AS t,
			max(memory_max), (sum(memory_sum) / sum(samples))::bigint, (array_agg(memory_limit ORDER BY time DESC))[1],
			max(cpu_max), (sum(cpu_sum) / sum(samples))::bigint, (array_agg(cpu_limit ORDER BY time DESC))[1],
			max(data_max), (sum(data_sum) / sum(samples))::bigint, (array_agg(data_limit ORDER BY time DESC))[1]
		FROM points JOIN apps ON name = app WHERE app = $1 AND time >= $2 AND time > created - $4 GROUP BY t ORDER BY t`, app, from, step, int64(pointEvery.Seconds()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []point
	for rows.Next() {
		var o point
		if err := rows.Scan(&o.Time, &o.Memory.Highest, &o.Memory.Average, &o.Memory.Limit, &o.CPU.Highest, &o.CPU.Average, &o.CPU.Limit,
			&o.Data.Highest, &o.Data.Average, &o.Data.Limit); err != nil {
			return nil, err
		}
		all = append(all, o)
	}
	return all, rows.Err()
}

// lastUse is the newest that the history has, for when the worker is away.
func (p *Publisher) lastUse(ctx context.Context, app string) (*AppUse, time.Time, error) {
	a, read := &AppUse{Name: app}, int64(0)
	err := p.db.QueryRowContext(ctx, `SELECT read, memory, cpu, data, memory_limit, cpu_limit, data_limit FROM points JOIN apps ON name = app
		WHERE app = $1 AND read >= created ORDER BY time DESC LIMIT 1`, app).Scan(&read, &a.Memory, &a.MilliCPU, &a.Data, &a.Limits.MemoryMB, &a.Limits.MilliCPU, &a.Limits.DataMB)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	return a, time.Unix(read, 0), err
}

// hitsSince are an app's events, the newest first.
func (p *Publisher) hitsSince(ctx context.Context, app string, from int64) ([]Event, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT time, kind, value FROM hits JOIN apps ON name = app WHERE app = $1 AND time >= greatest($2, created) ORDER BY time DESC, kind LIMIT $3`, app, from, keepHits)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.At, &e.Kind, &e.Value); err != nil {
			return nil, err
		}
		if _, known := eventKinds[e.Kind]; known { // to this release
			all = append(all, e)
		}
	}
	return all, rows.Err()
}
