package syncproof

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"sync"

	"github.com/gorazana/core/kernel/scope"
	"github.com/gorazana/core/outbox"
)

// Device owns one pinned tenant and serializes its local writes and sync runs.
// This slice permits one pending mutation per record; other records can still
// be edited offline. A production engine needs explicit causal edit chains.
type Device struct {
	db     *sql.DB
	outbox *outbox.SQLite
	tenant uint
	entity Entity
	mu     sync.Mutex
}

func OpenDevice(path string, tenant uint, entity Entity) (*Device, error) {
	if tenant == 0 || !entity.valid() {
		return nil, ErrInvalid
	}
	db, err := openDatabase(path)
	if err != nil {
		return nil, err
	}
	queue, err := outbox.NewSQLite(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := queue.Migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS syncproof_cursors (tenant_id INTEGER PRIMARY KEY, sequence INTEGER NOT NULL CHECK(sequence>=0))"); err != nil {
		db.Close()
		return nil, err
	}
	return &Device{db: db, outbox: queue, tenant: tenant, entity: entity}, nil
}

func (d *Device) Close() error { return d.db.Close() }
func (d *Device) Get(ctx context.Context, id string) (Record, error) {
	return readRecord(ctx, d.db, d.tenant, id)
}
func (d *Device) Pending(ctx context.Context) ([]outbox.Entry, error) {
	return d.outbox.Pending(scope.WithTenant(ctx, scope.TenantID(d.tenant)), 100)
}

func (d *Device) pendingRecord(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var count int
	err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM core_sync_outbox WHERE tenant_id=? AND module_key=? AND entity_key=? AND record_id=?", d.tenant, d.entity.module, d.entity.key, id).Scan(&count)
	return count != 0, err
}

// Put is the trusted module write boundary for the proof. The real application
// still checks local permissions before calling its own module use case.
func (d *Device) Put(ctx context.Context, id, text string) (Record, error) {
	return d.edit(ctx, id, text, outbox.Upsert)
}
func (d *Device) Delete(ctx context.Context, id string) (Record, error) {
	return d.edit(ctx, id, "", outbox.Delete)
}

func (d *Device) edit(ctx context.Context, id, text string, operation outbox.Operation) (Record, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx = scope.WithTenant(ctx, scope.TenantID(d.tenant))
	if id == "" {
		if operation == outbox.Delete {
			return Record{}, ErrInvalid
		}
		id = rand.Text()
	}
	payload := json.RawMessage("{}")
	if operation == outbox.Upsert {
		var err error
		payload, err = json.Marshal(struct {
			Text string `json:"text"`
		}{text})
		if err != nil {
			return Record{}, err
		}
	}
	change := outbox.Change{ID: rand.Text(), Module: d.entity.module, Entity: d.entity.key, RecordID: id, Operation: operation, Payload: payload}
	if _, err := payloadText(change); err != nil {
		return Record{}, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback()
	pending, err := d.pendingRecord(ctx, tx, id)
	if err != nil {
		return Record{}, err
	}
	if pending {
		return Record{}, ErrPending
	}
	r, err := recordOrNew(ctx, tx, d.tenant, id)
	if err != nil {
		return Record{}, err
	}
	if operation == outbox.Delete && r.Revision == 0 {
		return Record{}, ErrConflict
	}
	change.BaseRevision = r.Revision
	r.Text = text
	r.Deleted = operation == outbox.Delete
	if err := saveRecord(ctx, tx, d.tenant, r); err != nil {
		return Record{}, err
	}
	if err := d.outbox.Append(ctx, tx, change); err != nil {
		return Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return Record{}, err
	}
	return r, nil
}

// Push delivers one bounded page. A conflict remains durable in the outbox and
// its local version is untouched. Successful receipt application and queue
// acknowledgement share a local transaction; a lost response is safe to retry.
func (d *Device) Push(ctx context.Context, server *Server, credential string) ([]Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx = scope.WithTenant(ctx, scope.TenantID(d.tenant))
	entries, err := d.outbox.Pending(ctx, 100)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(entries))
	for _, item := range entries {
		result, err := server.Push(ctx, credential, PushRequest{TenantID: d.tenant, Change: item.Change})
		if err != nil {
			return results, err
		}
		if result.ChangeID != item.Change.ID || result.Record.ID != item.Change.RecordID {
			return results, ErrInvalid
		}
		results = append(results, result)
		if result.Status == Conflict {
			continue
		}
		if result.Status != Applied && result.Status != ServerWins {
			return results, ErrInvalid
		}
		tx, err := d.db.BeginTx(ctx, nil)
		if err != nil {
			return results, err
		}
		if err := saveRecord(ctx, tx, d.tenant, result.Record); err != nil {
			tx.Rollback()
			return results, err
		}
		if err := d.outbox.Acknowledge(ctx, tx, item.Change.ID); err != nil {
			tx.Rollback()
			return results, err
		}
		if err := tx.Commit(); err != nil {
			return results, err
		}
	}
	return results, nil
}

// Pull applies records and advances the cursor in one transaction, without
// creating upload entries. If an incoming record has a pending local edit, the
// whole page and cursor roll back so that edit cannot be silently overwritten.
func (d *Device) Pull(ctx context.Context, server *Server, credential string) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx = scope.WithTenant(ctx, scope.TenantID(d.tenant))
	var cursor int64
	err := d.db.QueryRowContext(ctx, "SELECT sequence FROM syncproof_cursors WHERE tenant_id=?", d.tenant).Scan(&cursor)
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	page, err := server.Pull(ctx, credential, PullRequest{TenantID: d.tenant, After: cursor})
	if err != nil {
		return 0, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, r := range page.Records {
		pending, err := d.pendingRecord(ctx, tx, r.ID)
		if err != nil {
			return 0, err
		}
		if pending {
			return 0, ErrPending
		}
		if err := saveRecord(ctx, tx, d.tenant, r); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO syncproof_cursors (tenant_id,sequence) VALUES (?,?) ON CONFLICT(tenant_id) DO UPDATE SET sequence=excluded.sequence", d.tenant, page.Cursor); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(page.Records), nil
}
