import { DatabaseSync } from 'node:sqlite'
import express from 'express'

// Only /data survives a restart. It is copied before each update.
const db = new DatabaseSync('/data/app.db')
db.exec('CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY, user_id TEXT NOT NULL, user TEXT NOT NULL, text TEXT NOT NULL)')

const app = express()
app.use(express.json())
app.use(express.static('public'))

// Everybody who gets here has logged in. X-Apps-User-Id never changes, so use it
// as the key. X-Apps-User is for showing.
app.get('/api/notes', (req, res) => {
  const mine = req.get('X-Apps-User-Id') ?? ''
  const notes = db.prepare('SELECT id, user_id, user, text FROM notes ORDER BY id DESC LIMIT 100').all()
  res.json(notes.map(({ user_id, ...note }) => ({ ...note, mine: user_id === mine })))
})

app.post('/api/notes', (req, res) => {
  const text = String(req.body?.text ?? '').trim().slice(0, 500)
  if (!text) return res.status(400).json({ error: 'Write something first.' })
  db.prepare('INSERT INTO notes (user_id, user, text) VALUES (?, ?, ?)')
    .run(req.get('X-Apps-User-Id') ?? '', req.get('X-Apps-User') ?? 'someone', text)
  res.status(201).json({})
})

app.listen(process.env.PORT ?? 8080, '0.0.0.0')
