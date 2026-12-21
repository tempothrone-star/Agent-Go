//go:build !sqlite_cgo || !cgo || !sqlite_fts5

package storage

import _ "modernc.org/sqlite"

const sqliteDriver = "sqlite"
const sqliteOptions = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)"
