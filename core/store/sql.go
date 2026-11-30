package store

import (
	"database/sql"
	"strconv"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// OpenPostgres connects to a shared production database. Apply the SQL migrations
// before starting any replicas.
func OpenPostgres(dsn string) (*Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: &storeDB{DB: db, postgres: true}}, nil
}

type storeDB struct {
	*sql.DB
	postgres bool
}

func (db *storeDB) Begin() (*storeTx, error) {
	tx, err := db.DB.Begin()
	if err != nil {
		return nil, err
	}
	return &storeTx{Tx: tx, postgres: db.postgres}, nil
}

func (db *storeDB) Exec(query string, args ...any) (sql.Result, error) {
	return db.DB.Exec(bind(query, db.postgres), args...)
}

func (db *storeDB) Query(query string, args ...any) (*sql.Rows, error) {
	return db.DB.Query(bind(query, db.postgres), args...)
}

func (db *storeDB) QueryRow(query string, args ...any) *sql.Row {
	return db.DB.QueryRow(bind(query, db.postgres), args...)
}

type storeTx struct {
	*sql.Tx
	postgres         bool
	annotationQueued bool
}

func (tx *storeTx) Exec(query string, args ...any) (sql.Result, error) {
	return tx.Tx.Exec(bind(query, tx.postgres), args...)
}

func (tx *storeTx) Query(query string, args ...any) (*sql.Rows, error) {
	return tx.Tx.Query(bind(query, tx.postgres), args...)
}

func (tx *storeTx) QueryRow(query string, args ...any) *sql.Row {
	return tx.Tx.QueryRow(bind(query, tx.postgres), args...)
}

// Store queries are fixed SQL that use '?' only for positional parameters.
func bind(query string, postgres bool) string {
	if !postgres || !strings.Contains(query, "?") {
		return query
	}
	var b strings.Builder
	b.Grow(len(query))
	for i, chunk := range strings.Split(query, "?") {
		if i > 0 {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(i))
		}
		b.WriteString(chunk)
	}
	return b.String()
}
