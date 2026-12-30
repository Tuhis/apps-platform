-- What a publisher from before Postgres had, for TestImport.

CREATE TABLE users (
	id         TEXT PRIMARY KEY, -- the login's stable ID
	name       TEXT NOT NULL,
	first_seen INTEGER NOT NULL
) STRICT;

-- A deleted app's row stays, so that nobody else gets its address (visitors'
-- browsers still hold what the old app stored there) and its version numbers
-- keep growing.
CREATE TABLE apps (
	name       TEXT PRIMARY KEY,
	owner      TEXT NOT NULL REFERENCES users(id),
	created    INTEGER NOT NULL,
	deleted    INTEGER,
	stopped    INTEGER NOT NULL DEFAULT 0, -- by the operator: the author can't change it
	announced  INTEGER NOT NULL DEFAULT 0, -- app.published was sent
	live       INTEGER NOT NULL DEFAULT 0, -- a version, 0 for none
	last       INTEGER NOT NULL DEFAULT 0  -- the newest version
) STRICT;

CREATE TABLE versions (
	app     TEXT NOT NULL REFERENCES apps(name),
	version INTEGER NOT NULL,
	upload  TEXT NOT NULL UNIQUE, -- the upload it was made from
	created INTEGER NOT NULL,
	state   TEXT NOT NULL,        -- queued, building, starting, live, failed
	error   TEXT NOT NULL DEFAULT '',
	log     TEXT NOT NULL DEFAULT '',
	output  TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (app, version)
) STRICT;

CREATE TABLE uploads (
	id      TEXT PRIMARY KEY,
	app     TEXT NOT NULL REFERENCES apps(name),
	token   BLOB,             -- SHA-256; NULL once used
	expires INTEGER NOT NULL,
	ready   INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE downloads (
	id      TEXT PRIMARY KEY,
	app     TEXT NOT NULL REFERENCES apps(name),
	version INTEGER NOT NULL,
	token   BLOB NOT NULL,
	expires INTEGER NOT NULL
) STRICT;

CREATE TABLE audit (
	id     INTEGER PRIMARY KEY,
	time   INTEGER NOT NULL,
	user   TEXT NOT NULL,
	app    TEXT NOT NULL,
	event  TEXT NOT NULL,
	detail TEXT NOT NULL
) STRICT;
CREATE INDEX audit_app ON audit(app, event, time);

-- Written in the same transaction as the change it tells about.
CREATE TABLE outbox (
	id        INTEGER PRIMARY KEY,
	time      INTEGER NOT NULL,
	recipient TEXT NOT NULL, -- only 'owner' so far
	event     TEXT NOT NULL,
	message   TEXT NOT NULL,
	url       TEXT NOT NULL,
	sent      INTEGER
) STRICT;
CREATE INDEX outbox_unsent ON outbox(id) WHERE sent IS NULL;


-- How far the log collector has what an app wrote.
CREATE TABLE log_positions (
	app      TEXT PRIMARY KEY, -- '' for the VM's own services
	position INTEGER NOT NULL  -- in nanoseconds
) STRICT;

INSERT INTO users VALUES ('id-anna', 'anna', 1), ('id-bob', 'bob', 2);
INSERT INTO apps (name, owner, created, deleted, stopped, announced, live, last) VALUES
	('todo', 'id-anna', 1, NULL, 0, 1, 2, 2), ('gone', 'id-anna', 1, 5, 0, 0, 0, 1), ('halted', 'id-anna', 1, NULL, 1, 0, 0, 0);
INSERT INTO versions VALUES ('todo', 1, 'u1', 1, 'live', '', 'log' || char(0), ''), ('todo', 2, 'u2', 2, 'live', '', '', '');
INSERT INTO uploads VALUES ('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'todo', NULL, 99999999999, 1), ('bb', 'todo', x'00ff', 5, 0);
INSERT INTO downloads VALUES ('cc', 'todo', 1, x'00ff', 99999999999);
INSERT INTO audit VALUES (7, 1, 'id-anna', 'todo', 'app.created', '');
INSERT INTO outbox VALUES (9, 1, 'owner', 'app.published', 'anna published todo', 'https://todo.apps.example.com', 3);
INSERT INTO log_positions VALUES ('', 12345678901234567);
