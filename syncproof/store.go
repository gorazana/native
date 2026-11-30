package syncproof

import (
	"context"
	"database/sql"
	"errors"

	"github.com/gorazana/core/contracts"
	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
)

func openDatabase(path string) (*sql.DB, error) {
	if path == "" {
		return nil, ErrInvalid
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, statement := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=FULL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
		`CREATE TABLE IF NOT EXISTS notes_records (
			tenant_id INTEGER NOT NULL, id TEXT NOT NULL, revision INTEGER NOT NULL CHECK (revision>=0),
			text TEXT NOT NULL, deleted INTEGER NOT NULL CHECK (deleted IN (0,1)), PRIMARY KEY(tenant_id,id)
		)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readRecord(ctx context.Context, db reader, tenant uint, id string) (Record, error) {
	r := Record{ID: id}
	err := db.QueryRowContext(ctx, "SELECT revision,text,deleted FROM notes_records WHERE tenant_id=? AND id=?", tenant, id).Scan(&r.Revision, &r.Text, &r.Deleted)
	return r, err
}

func saveRecord(ctx context.Context, tx *sql.Tx, tenant uint, r Record) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO notes_records (tenant_id,id,revision,text,deleted) VALUES (?,?,?,?,?)
		ON CONFLICT(tenant_id,id) DO UPDATE SET revision=excluded.revision,text=excluded.text,deleted=excluded.deleted
		WHERE excluded.revision>=notes_records.revision`, tenant, r.ID, r.Revision, r.Text, r.Deleted)
	return err
}

func scope(ctx context.Context, tenant uint) context.Context {
	return contracts.WithTenantScope(ctx, contracts.TenantScope{TenantID: tenant, Connection: "syncproof"})
}

func recordOrNew(ctx context.Context, db reader, tenant uint, id string) (Record, error) {
	r, err := readRecord(ctx, db, tenant, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{ID: id}, nil
	}
	return r, err
}
