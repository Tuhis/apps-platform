import os
import sqlite3

from flask import Flask, request
from waitress import serve

app = Flask(__name__, static_folder="public", static_url_path="")


def db():
    # Only /data survives a restart. It is copied before each update.
    connection = sqlite3.connect("/data/app.db", autocommit=True)
    connection.row_factory = sqlite3.Row
    return connection


db().execute(
    "CREATE TABLE IF NOT EXISTS notes"
    " (id INTEGER PRIMARY KEY, user_id TEXT NOT NULL, user TEXT NOT NULL, text TEXT NOT NULL)"
)


@app.get("/")
def index():
    return app.send_static_file("index.html")


# Everybody who gets here has logged in. X-Apps-User-Id never changes, so use it
# as the key. X-Apps-User is for showing.
@app.get("/api/notes")
def notes():
    mine = request.headers.get("X-Apps-User-Id", "")
    rows = db().execute("SELECT * FROM notes ORDER BY id DESC LIMIT 100")
    return [
        {"id": r["id"], "user": r["user"], "text": r["text"], "mine": r["user_id"] == mine}
        for r in rows
    ]


@app.post("/api/notes")
def add_note():
    body = request.get_json(silent=True)
    text = str(body.get("text", "") if isinstance(body, dict) else "").strip()[:500]
    if not text:
        return {"error": "Write something first."}, 400
    user_id = request.headers.get("X-Apps-User-Id", "")
    user = request.headers.get("X-Apps-User", "someone")
    db().execute("INSERT INTO notes (user_id, user, text) VALUES (?, ?, ?)", (user_id, user, text))
    return {}, 201


serve(app, host="0.0.0.0", port=int(os.environ.get("PORT", "8080")))
