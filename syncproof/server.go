package syncproof

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"

	"github.com/gorazana/core/database"
	"github.com/gorazana/core/kernel/scope"
	"github.com/gorazana/core/outbox"
)

// Server owns authoritative revisions, receipts and its tenant change feed.
// Calls are in-process; this experiment creates no network listener. Tenant
// rows are read and written through core database.Scoped on the tenant that
// authenticate placed in scope (ADR-23 R47).
type Server struct {
	db        *sql.DB // the store; its schema is created by OpenServer
	access    Access
	entity    Entity
	closeOnce sync.Once
	closeErr  error
}

func OpenServer(path string, access Access, entity Entity) (*Server, error) {
	if access == nil || !entity.valid() {
		return nil, ErrInvalid
	}
	db, err := openDatabase(path)
	if err != nil {
		return nil, err
	}
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS syncproof_receipts (tenant_id INTEGER NOT NULL, actor_id INTEGER NOT NULL, change_id TEXT NOT NULL, fingerprint TEXT NOT NULL, result BLOB NOT NULL, PRIMARY KEY(tenant_id,change_id))`,
		`CREATE TABLE IF NOT EXISTS syncproof_changes (sequence INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, record_id TEXT NOT NULL, revision INTEGER NOT NULL, text TEXT NOT NULL, deleted INTEGER NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS syncproof_changes_tenant ON syncproof_changes(tenant_id,sequence)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			return nil, err
		}
	}
	s := &Server{db: db, access: access, entity: entity}
	if err := install(s); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close uninstalls the server's store and closes it. It is idempotent.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		uninstall(s)
		s.closeErr = s.db.Close()
	})
	return s.closeErr
}

func (s *Server) authenticate(ctx context.Context, credential string, expectedTenant uint) (context.Context, Principal, error) {
	p, err := s.access.Authenticate(ctx, credential)
	if err != nil {
		return nil, Principal{}, err
	}
	if p.ActorID == 0 || p.TenantID == 0 {
		return nil, Principal{}, ErrUnauthenticated
	}
	if expectedTenant != p.TenantID {
		return nil, Principal{}, ErrForbidden
	}
	ctx = scope.WithTenant(ctx, scope.TenantID(p.TenantID))
	return scope.WithActor(ctx, scope.Actor{ID: scope.ActorID(p.ActorID), Kind: scope.User}), p, nil
}

// authorize asks security.Permissions about the tenant and actor that
// authenticate placed in the trusted kernel scope.
func (s *Server) authorize(ctx context.Context, permission string) error {
	allowed, err := s.access.Allows(ctx, permission)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}

func payloadText(change outbox.Change) (string, error) {
	if change.Operation == outbox.Delete {
		if len(change.Payload) == 0 || string(change.Payload) == "null" || string(change.Payload) == "{}" {
			return "", nil
		}
		return "", ErrInvalid
	}
	var body struct {
		Text string `json:"text"`
	}
	d := json.NewDecoder(bytes.NewReader(change.Payload))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return "", ErrInvalid
	}
	if strings.TrimSpace(body.Text) == "" || len(body.Text) > 4096 {
		return "", ErrInvalid
	}
	return body.Text, nil
}

func fingerprint(change outbox.Change) (string, error) {
	raw, err := json.Marshal(change)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), nil
}

// Push reauthenticates, checks the tenant assertion and rechecks permissions
// before returning even an existing receipt. Record, change feed and receipt
// commit atomically. The client clock never controls revision order.
func (s *Server) Push(ctx context.Context, credential string, request PushRequest) (Result, error) {
	ctx, p, err := s.authenticate(ctx, credential, request.TenantID)
	if err != nil {
		return Result{}, err
	}
	change := request.Change
	if change.Module != s.entity.module || change.Entity != s.entity.key {
		return Result{}, ErrNotOptedIn
	}
	if err := outbox.Validate(change); err != nil {
		return Result{}, err
	}
	text, err := payloadText(change)
	if err != nil {
		return Result{}, err
	}
	permission := "notes.write"
	if change.Operation == outbox.Delete {
		permission = "notes.delete"
	}
	if err := s.authorize(ctx, permission); err != nil {
		return Result{}, err
	}
	// Every result contains an authoritative snapshot, including conflicts
	// and old receipts. Write permission alone must not disclose that data.
	if err := s.authorize(ctx, "notes.read"); err != nil {
		return Result{}, err
	}
	hash, err := fingerprint(change)
	if err != nil {
		return Result{}, err
	}
	db, err := database.Scoped(ctx)
	if err != nil {
		return Result{}, err
	}
	var result Result
	err = db.Transaction(func(tx database.Tx) error {
		var err error
		result, err = s.apply(tx, p, change, text, hash)
		return err
	})
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

// apply records one change in tx: an existing receipt answers again, else
// the record, change feed and receipt are written together.
func (s *Server) apply(tx database.Tx, p Principal, change outbox.Change, text, hash string) (Result, error) {
	tenant := tx.Tenant()
	var receipts []struct {
		ActorID     uint
		Fingerprint string
		Result      []byte
	}
	if err := tx.Raw("SELECT actor_id,fingerprint,result FROM "+tx.Name("syncproof_receipts")+" WHERE tenant_id=? AND change_id=?", tenant, change.ID).Scan(&receipts); err != nil {
		return Result{}, err
	}
	if len(receipts) > 0 {
		if receipts[0].ActorID != p.ActorID || receipts[0].Fingerprint != hash {
			return Result{}, ErrReplay
		}
		var result Result
		if err := json.Unmarshal(receipts[0].Result, &result); err != nil {
			return Result{}, err
		}
		return result, nil
	}
	current, err := serverRecord(tx, change.RecordID)
	if err != nil {
		return Result{}, err
	}
	if change.BaseRevision > current.Revision || (change.Operation == outbox.Delete && current.Revision == 0) {
		return Result{}, ErrConflict
	}
	result := Result{ChangeID: change.ID, Status: Applied, Record: current}
	if change.BaseRevision != current.Revision {
		switch s.entity.policy {
		case "manual":
			result.Status = Conflict
		case "server_wins":
			result.Status = ServerWins
		case "last_write_wins": // Later authorized server acceptance wins.
		default:
			return Result{}, ErrNotOptedIn
		}
	}
	if result.Status == Applied {
		if current.Revision == math.MaxInt64 {
			return Result{}, ErrInvalid
		}
		result.Record = Record{ID: change.RecordID, Revision: current.Revision + 1, Text: text, Deleted: change.Operation == outbox.Delete}
		r := result.Record
		if _, err := tx.Exec(`INSERT INTO `+tx.Name("notes_records")+` (tenant_id,id,revision,text,deleted) VALUES (?,?,?,?,?)
			ON CONFLICT(tenant_id,id) DO UPDATE SET revision=excluded.revision,text=excluded.text,deleted=excluded.deleted
			WHERE excluded.revision>=`+tx.Name("notes_records")+`.revision`, tenant, r.ID, r.Revision, r.Text, r.Deleted); err != nil {
			return Result{}, err
		}
		if _, err := tx.Exec("INSERT INTO "+tx.Name("syncproof_changes")+" (tenant_id,record_id,revision,text,deleted) VALUES (?,?,?,?,?)", tenant, r.ID, r.Revision, r.Text, r.Deleted); err != nil {
			return Result{}, err
		}
	}
	receipt, err := json.Marshal(result)
	if err != nil {
		return Result{}, err
	}
	if _, err := tx.Exec("INSERT INTO "+tx.Name("syncproof_receipts")+" (tenant_id,actor_id,change_id,fingerprint,result) VALUES (?,?,?,?,?)", tenant, p.ActorID, change.ID, hash, receipt); err != nil {
		return Result{}, err
	}
	return result, nil
}

// serverRecord reads the tenant's record id, or a new one at revision 0.
func serverRecord(tx database.Tx, id string) (Record, error) {
	var rows []Record
	if err := tx.Raw("SELECT id,revision,text,deleted FROM "+tx.Name("notes_records")+" WHERE tenant_id=? AND id=?", tx.Tenant(), id).Scan(&rows); err != nil {
		return Record{}, err
	}
	if len(rows) == 0 {
		return Record{ID: id}, nil
	}
	return rows[0], nil
}

// Pull returns a bounded page of committed changes in the authenticated tenant.
// A cursor is only a feed offset: it does not confer identity or permissions.
func (s *Server) Pull(ctx context.Context, credential string, request PullRequest) (Page, error) {
	ctx, _, err := s.authenticate(ctx, credential, request.TenantID)
	if err != nil {
		return Page{}, err
	}
	if request.After < 0 {
		return Page{}, ErrInvalid
	}
	if err := s.authorize(ctx, "notes.read"); err != nil {
		return Page{}, err
	}
	db, err := database.Scoped(ctx)
	if err != nil {
		return Page{}, err
	}
	var rows []struct {
		Sequence int64
		Record
	}
	if err := db.Raw("SELECT sequence,record_id AS id,revision,text,deleted FROM "+db.Name("syncproof_changes")+" WHERE tenant_id=? AND sequence>? ORDER BY sequence LIMIT 100", db.Tenant(), request.After).Scan(&rows); err != nil {
		return Page{}, err
	}
	page := Page{Cursor: request.After, Records: make([]Record, 0, len(rows))}
	for _, row := range rows {
		page.Cursor = row.Sequence
		page.Records = append(page.Records, row.Record)
	}
	for range page.Records {
		if err := s.authorize(ctx, "notes.read"); err != nil {
			return Page{}, err
		}
	}
	return page, nil
}
