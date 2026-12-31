import os
import sqlite3

from flask import Flask, g, request
from waitress import serve

app = Flask(__name__, static_folder="public", static_url_path="")


def db():
    # Only /data survives a restart. It is copied before each update.
    connection = sqlite3.connect("/data/app.db", autocommit=True)
    connection.row_factory = sqlite3.Row
    return connection


db().executescript(
    "CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, name TEXT NOT NULL);"
    "CREATE TABLE IF NOT EXISTS notes"
    " (id INTEGER PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id), text TEXT NOT NULL);"
)


@app.get("/")
def index():
    return app.send_static_file("index.html")


# Headers are UTF-8, and Flask reads them as Latin-1.
def header(name):
    return request.headers.get(name, "").encode("latin-1").decode("utf-8", "replace")


# First and last name, which people choose themselves and which can be missing.
# Then it is the username.
def name_of_caller():
    full = f"{header('X-Apps-First-Name')} {header('X-Apps-Last-Name')}".strip()
    return full or header("X-Apps-User") or "someone"


# Everybody who gets here has logged in. X-Apps-User-Id never changes, so use it
# as the key. The names are for showing, and can change. A request has only the
# caller's own, so keep the latest one here to show it to others.
@app.before_request
def remember_user():
    if not request.path.startswith("/api/"):
        return
    g.user_id = request.headers.get("X-Apps-User-Id", "")
    db().execute(
        "INSERT INTO users (id, name) VALUES (?, ?)"
        " ON CONFLICT (id) DO UPDATE SET name = excluded.name WHERE name <> excluded.name",
        (g.user_id, name_of_caller()),
    )


@app.get("/api/notes")
def notes():
    rows = db().execute(
        "SELECT notes.id, user_id, name, text FROM notes JOIN users ON users.id = user_id"
        " ORDER BY notes.id DESC LIMIT 100"
    )
    return [
        {"id": r["id"], "user": r["name"], "text": r["text"], "mine": r["user_id"] == g.user_id}
        for r in rows
    ]


@app.post("/api/notes")
def add_note():
    body = request.get_json(silent=True)
    text = str(body.get("text", "") if isinstance(body, dict) else "").strip()[:500]
    if not text:
        return {"error": "Write something first."}, 400
    db().execute("INSERT INTO notes (user_id, text) VALUES (?, ?)", (g.user_id, text))
    return {}, 201


serve(app, host="0.0.0.0", port=int(os.environ.get("PORT", "8080")))
