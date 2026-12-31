import { DatabaseSync } from 'node:sqlite'
import express from 'express'

// Only /data survives a restart. It is copied before each update.
const db = new DatabaseSync('/data/app.db')
db.exec(`
  CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, name TEXT NOT NULL);
  CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id), text TEXT NOT NULL);
`)

const app = express()
app.use(express.json())
app.use(express.static('public'))

// Headers are UTF-8, and Node reads them as Latin-1.
const header = (req, name) => Buffer.from(req.get(name) ?? '', 'latin1').toString()

// First and last name, which people choose themselves and which can be missing.
// Then it is the username.
const nameOf = (req) =>
  `${header(req, 'X-Apps-First-Name')} ${header(req, 'X-Apps-Last-Name')}`.trim() || header(req, 'X-Apps-User') || 'someone'

// Everybody who gets here has logged in. X-Apps-User-Id never changes, so use it
// as the key. The names are for showing, and can change. A request has only the
// caller's own, so keep the latest one here to show it to others.
app.use('/api', (req, res, next) => {
  req.userId = req.get('X-Apps-User-Id') ?? ''
  db.prepare('INSERT INTO users (id, name) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET name = excluded.name WHERE name <> excluded.name')
    .run(req.userId, nameOf(req))
  next()
})

app.get('/api/notes', (req, res) => {
  const notes = db.prepare('SELECT notes.id, user_id, name AS user, text FROM notes JOIN users ON users.id = user_id ORDER BY notes.id DESC LIMIT 100').all()
  res.json(notes.map(({ user_id, ...note }) => ({ ...note, mine: user_id === req.userId })))
})

app.post('/api/notes', (req, res) => {
  const text = String(req.body?.text ?? '').trim().slice(0, 500)
  if (!text) return res.status(400).json({ error: 'Write something first.' })
  db.prepare('INSERT INTO notes (user_id, text) VALUES (?, ?)').run(req.userId, text)
  res.status(201).json({})
})

app.listen(process.env.PORT ?? 8080, '0.0.0.0')
