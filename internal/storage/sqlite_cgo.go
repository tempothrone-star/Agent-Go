//go:build sqlite_cgo && cgo && sqlite_fts5

package storage

import _ "github.com/mattn/go-sqlite3"

const sqliteDriver = "sqlite3"
const sqliteOptions = "_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL&_foreign_keys=on"
