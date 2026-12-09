package syncproof

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/gorazana/core/database"
	"github.com/gorazana/core/kernel/errs"
	"github.com/gorazana/core/kernel/scope"
	"github.com/gorazana/core/kernel/subject"
	"github.com/gorazana/core/outbox"
)

type grant struct {
	tenant, actor uint
	permission    string
}
type testAccess struct {
	mu       sync.RWMutex
	sessions map[string]Principal
	grants   map[grant]bool
	failure  error
}

func newAccess() *testAccess {
	a := &testAccess{sessions: map[string]Principal{"device-a": {TenantID: 7, ActorID: 41}, "device-b": {TenantID: 7, ActorID: 42}, "other-tenant": {TenantID: 8, ActorID: 51}}, grants: map[grant]bool{}}
	for _, p := range a.sessions {
		for _, permission := range []string{"notes.read", "notes.write", "notes.delete"} {
			a.grants[grant{p.TenantID, p.ActorID, permission}] = true
		}
	}
	return a
}

func (a *testAccess) Authenticate(_ context.Context, credential string) (Principal, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if p, ok := a.sessions[credential]; ok {
		return p, nil
	}
	return Principal{}, ErrUnauthenticated
}

func (a *testAccess) Allows(ctx context.Context, permission string, _ ...subject.Ref) (bool, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.failure != nil {
		return false, a.failure
	}
	current := scope.From(ctx)
	return current.Tenant != 0 && current.Actor.ID != 0 && a.grants[grant{uint(current.Tenant), uint(current.Actor.ID), permission}], nil
}

func (a *testAccess) AllowsEach(ctx context.Context, permissions []string) (map[string]bool, error) {
	allowed := make(map[string]bool, len(permissions))
	for _, permission := range permissions {
		ok, err := a.Allows(ctx, permission)
		if err != nil {
			return nil, err
		}
		allowed[permission] = ok
	}
	return allowed, nil
}

func (a *testAccess) Where(ctx context.Context, permission string) ([]string, bool, error) {
	all, err := a.Allows(ctx, permission)
	return nil, all, err
}

func (a *testAccess) allow(tenant, actor uint, permission string, allowed bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.grants[grant{tenant, actor, permission}] = allowed
}

func entityFor(t *testing.T, policy string) Entity {
	t.Helper()
	entity, err := LoadEntity(bytes.NewReader(notesManifest), bytes.NewReader(bytes.ReplaceAll(notesSync, []byte(`"manual"`), []byte(`"`+policy+`"`))), "note")
	if err != nil {
		t.Fatal(err)
	}
	return entity
}

func openDevice(t *testing.T, path string, tenant uint, entity Entity) *Device {
	t.Helper()
	d, err := OpenDevice(path, tenant, entity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func openServer(t *testing.T, path string, access Access, entity Entity) *Server {
	t.Helper()
	s, err := OpenServer(path, access, entity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func mustPut(t *testing.T, d *Device, id, text string) Record {
	t.Helper()
	r, err := d.Put(t.Context(), id, text)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mustPush(t *testing.T, d *Device, s *Server, token string) []Result {
	t.Helper()
	results, err := d.Push(t.Context(), s, token)
	if err != nil {
		t.Fatal(err)
	}
	return results
}

func TestOfflineRecordSurvivesLostAcknowledgementAndReachesSecondDevice(t *testing.T) {
	dir := t.TempDir()
	entity, access := entityFor(t, "manual"), newAccess()
	a := openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	s := openServer(t, filepath.Join(dir, "server.sqlite"), access, entity)
	record := mustPut(t, a, "", "created offline")
	if record.ID == "" || record.Revision != 0 {
		t.Fatalf("offline stable ID/revision: %#v", record)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	pending, err := a.Pending(t.Context())
	if err != nil || len(pending) != 1 {
		t.Fatalf("reopened outbox: %#v, %v", pending, err)
	}
	request := PushRequest{TenantID: 7, Change: pending[0].Change}
	first, err := s.Push(t.Context(), "device-a", request)
	if err != nil || first.Status != Applied || first.Record.Revision != 1 {
		t.Fatalf("first push: %#v, %v", first, err)
	}
	// The server committed but its response was lost. The local durable entry
	// remains, and both sides restart before retrying it.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openServer(t, filepath.Join(dir, "server.sqlite"), access, entity)
	results := mustPush(t, a, s, "device-a")
	if len(results) != 1 || results[0] != first {
		t.Fatalf("retry changed durable receipt: %#v vs %#v", results, first)
	}
	pending, err = a.Pending(t.Context())
	if err != nil || len(pending) != 0 {
		t.Fatalf("acknowledgement not committed: %#v, %v", pending, err)
	}
	b := openDevice(t, filepath.Join(dir, "b.sqlite"), 7, entity)
	if count, err := b.Pull(t.Context(), s, "device-b"); err != nil || count != 1 {
		t.Fatalf("second-device pull: %d, %v", count, err)
	}
	got, err := b.Get(t.Context(), record.ID)
	if err != nil || got.Text != "created offline" || got.Revision != 1 {
		t.Fatalf("second-device record: %#v, %v", got, err)
	}
	if count, err := b.Pull(t.Context(), s, "device-b"); err != nil || count != 0 {
		t.Fatalf("cursor replayed records: %d, %v", count, err)
	}
	queued, err := b.Pending(t.Context())
	if err != nil || len(queued) != 0 {
		t.Fatalf("pull echoed into upload queue: %#v, %v", queued, err)
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM syncproof_changes").Scan(&count); err != nil || count != 1 {
		t.Fatalf("retry duplicated server mutation: %d, %v", count, err)
	}
}

func TestManualConflictPreservesBothVersionsAndPendingLocalEdit(t *testing.T) {
	dir := t.TempDir()
	entity, access := entityFor(t, "manual"), newAccess()
	a := openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	b := openDevice(t, filepath.Join(dir, "b.sqlite"), 7, entity)
	s := openServer(t, filepath.Join(dir, "server.sqlite"), access, entity)
	r := mustPut(t, a, "", "initial")
	mustPush(t, a, s, "device-a")
	if _, err := b.Pull(t.Context(), s, "device-b"); err != nil {
		t.Fatal(err)
	}
	mustPut(t, a, r.ID, "server edit")
	mustPut(t, b, r.ID, "offline competing edit")
	mustPush(t, a, s, "device-a")
	if _, err := b.Pull(t.Context(), s, "device-b"); !errors.Is(err, ErrPending) {
		t.Fatalf("pull overwrote pending edit: %v", err)
	}
	results := mustPush(t, b, s, "device-b")
	if len(results) != 1 || results[0].Status != Conflict || results[0].Record.Text != "server edit" || results[0].Record.Revision != 2 {
		t.Fatalf("manual conflict: %#v", results)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b = openDevice(t, filepath.Join(dir, "b.sqlite"), 7, entity)
	local, err := b.Get(t.Context(), r.ID)
	if err != nil || local.Text != "offline competing edit" || local.Revision != 1 {
		t.Fatalf("local conflict version lost: %#v, %v", local, err)
	}
	pending, err := b.Pending(t.Context())
	if err != nil || len(pending) != 1 {
		t.Fatalf("conflict removed from outbox: %#v, %v", pending, err)
	}
}

func TestEveryPushRechecksPermissionIncludingReceiptRetries(t *testing.T) {
	dir := t.TempDir()
	entity, access := entityFor(t, "manual"), newAccess()
	a := openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	s := openServer(t, filepath.Join(dir, "server.sqlite"), access, entity)
	mustPut(t, a, "", "queued while authorized")
	pending, err := a.Pending(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request := PushRequest{TenantID: 7, Change: pending[0].Change}
	access.allow(7, 41, "notes.write", false)
	if _, err := a.Push(t.Context(), s, "device-a"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("offline permission became server authority: %v", err)
	}
	pending, err = a.Pending(t.Context())
	if err != nil || len(pending) != 1 {
		t.Fatalf("denied edit discarded: %#v, %v", pending, err)
	}
	access.allow(7, 41, "notes.write", true)
	mustPush(t, a, s, "device-a")
	access.allow(7, 41, "notes.write", false)
	if _, err := s.Push(t.Context(), "device-a", request); !errors.Is(err, ErrForbidden) {
		t.Fatalf("receipt bypassed revoked permission: %v", err)
	}
	access.allow(7, 41, "notes.write", true)
	request.Change.Payload = []byte(`{"text":"altered replay"}`)
	if _, err := s.Push(t.Context(), "device-a", request); !errors.Is(err, ErrReplay) {
		t.Fatalf("reused ID changed payload: %v", err)
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM syncproof_changes").Scan(&count); err != nil || count != 1 {
		t.Fatalf("denied/replayed write changed server: %d, %v", count, err)
	}
}

func TestAuthenticatedTenantOverridesClientClaimsAndContext(t *testing.T) {
	dir := t.TempDir()
	entity, access := entityFor(t, "manual"), newAccess()
	s := openServer(t, filepath.Join(dir, "server.sqlite"), access, entity)
	change := outbox.Change{ID: "operation-1", Module: "notes", Entity: "note", RecordID: "stable-id", Operation: outbox.Upsert, Payload: []byte(`{"text":"tenant seven"}`)}
	if _, err := s.Push(t.Context(), "device-a", PushRequest{TenantID: 8, Change: change}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("forged tenant accepted: %v", err)
	}
	forged := scope.WithTenant(t.Context(), 8)
	if _, err := s.Push(forged, "device-a", PushRequest{TenantID: 7, Change: change}); err != nil {
		t.Fatal(err)
	}
	page, err := s.Pull(t.Context(), "other-tenant", PullRequest{TenantID: 8})
	if err != nil || len(page.Records) != 0 {
		t.Fatalf("cross-tenant pull leaked records: %#v, %v", page, err)
	}
	if _, err := s.Pull(t.Context(), "other-tenant", PullRequest{TenantID: 7}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("forged pull scope: %v", err)
	}
	change.ID = "operation-2"
	change.BaseRevision = 1
	if _, err := s.Push(t.Context(), "other-tenant", PushRequest{TenantID: 8, Change: change}); !errors.Is(err, ErrConflict) {
		t.Fatalf("cross-tenant update accepted: %v", err)
	}
	change.ID = "operation-3"
	change.BaseRevision = 0
	change.Payload = []byte(`{"text":"forged owner","tenant_id":8}`)
	if _, err := s.Push(t.Context(), "device-a", PushRequest{TenantID: 7, Change: change}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("identity fields in entity payload accepted: %v", err)
	}
}

func TestConflictPoliciesUseAuthoritativeRevisions(t *testing.T) {
	for _, tc := range []struct {
		policy   string
		status   Status
		revision int64
		text     string
	}{
		{"manual", Conflict, 1, "first accepted"},
		{"server_wins", ServerWins, 1, "first accepted"},
		{"last_write_wins", Applied, 2, "later accepted"},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			s := openServer(t, filepath.Join(t.TempDir(), "server.sqlite"), newAccess(), entityFor(t, tc.policy))
			change := outbox.Change{ID: "first", Module: "notes", Entity: "note", RecordID: "note-id", Operation: outbox.Upsert, Payload: []byte(`{"text":"first accepted"}`)}
			if _, err := s.Push(t.Context(), "device-a", PushRequest{TenantID: 7, Change: change}); err != nil {
				t.Fatal(err)
			}
			change.ID = "second"
			change.Payload = []byte(`{"text":"later accepted"}`)
			result, err := s.Push(t.Context(), "device-b", PushRequest{TenantID: 7, Change: change})
			if err != nil || result.Status != tc.status || result.Record.Revision != tc.revision || result.Record.Text != tc.text {
				t.Fatalf("conflict decision: %#v, %v", result, err)
			}
			stored, err := readRecord(t.Context(), s.db, 7, "note-id")
			if err != nil || stored.Revision != tc.revision || stored.Text != tc.text {
				t.Fatalf("authoritative record: %#v, %v", stored, err)
			}
		})
	}
}

func TestServerTransactionRollsBackRecordFeedAndReceiptTogether(t *testing.T) {
	dir := t.TempDir()
	entity := entityFor(t, "manual")
	a := openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	s := openServer(t, filepath.Join(dir, "server.sqlite"), newAccess(), entity)
	r := mustPut(t, a, "", "atomic write")
	if _, err := s.db.Exec("CREATE TRIGGER fail_feed BEFORE INSERT ON syncproof_changes BEGIN SELECT RAISE(ABORT,'injected feed failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Push(t.Context(), s, "device-a"); err == nil {
		t.Fatal("feed failure accepted")
	}
	for _, table := range []string{"notes_records", "syncproof_changes", "syncproof_receipts"} {
		var count int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("partial server transaction in %s: %d, %v", table, count, err)
		}
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_feed"); err != nil {
		t.Fatal(err)
	}
	results := mustPush(t, a, s, "device-a")
	if len(results) != 1 || results[0].Record.ID != r.ID || results[0].Record.Revision != 1 {
		t.Fatalf("retry after rollback: %#v", results)
	}
}

func TestLocalOutboxFailureCannotCommitAnUntrackedRecord(t *testing.T) {
	d := openDevice(t, filepath.Join(t.TempDir(), "local.sqlite"), 7, entityFor(t, "manual"))
	if _, err := d.db.Exec("CREATE TRIGGER fail_outbox BEFORE INSERT ON core_sync_outbox BEGIN SELECT RAISE(ABORT,'injected outbox failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Put(t.Context(), "stable-id", "must roll back"); err == nil {
		t.Fatal("outbox failure ignored")
	}
	var count int
	if err := d.db.QueryRow("SELECT COUNT(*) FROM notes_records").Scan(&count); err != nil || count != 0 {
		t.Fatalf("record committed without outbox: %d, %v", count, err)
	}
}

func TestPullCommitsRecordsAndCursorTogether(t *testing.T) {
	dir := t.TempDir()
	entity := entityFor(t, "manual")
	a := openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	b := openDevice(t, filepath.Join(dir, "b.sqlite"), 7, entity)
	s := openServer(t, filepath.Join(dir, "server.sqlite"), newAccess(), entity)
	mustPut(t, a, "first-id", "first")
	mustPut(t, a, "second-id", "second")
	mustPush(t, a, s, "device-a")
	if _, err := b.db.Exec("CREATE TRIGGER fail_second BEFORE INSERT ON notes_records WHEN NEW.text='second' BEGIN SELECT RAISE(ABORT,'injected record failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Pull(t.Context(), s, "device-b"); err == nil {
		t.Fatal("partial pull accepted")
	}
	for _, table := range []string{"notes_records", "syncproof_cursors"} {
		var count int
		if err := b.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("partial pull in %s: %d, %v", table, count, err)
		}
	}
	if _, err := b.db.Exec("DROP TRIGGER fail_second"); err != nil {
		t.Fatal(err)
	}
	if count, err := b.Pull(t.Context(), s, "device-b"); err != nil || count != 2 {
		t.Fatalf("retry lost page: %d, %v", count, err)
	}
}

func TestDeletionTravelsAsARevisionedTombstone(t *testing.T) {
	dir := t.TempDir()
	entity := entityFor(t, "manual")
	a := openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	b := openDevice(t, filepath.Join(dir, "b.sqlite"), 7, entity)
	s := openServer(t, filepath.Join(dir, "server.sqlite"), newAccess(), entity)
	r := mustPut(t, a, "", "will be deleted")
	mustPush(t, a, s, "device-a")
	if _, err := b.Pull(t.Context(), s, "device-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Delete(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	mustPush(t, a, s, "device-a")
	if _, err := b.Pull(t.Context(), s, "device-b"); err != nil {
		t.Fatal(err)
	}
	tombstone, err := b.Get(t.Context(), r.ID)
	if err != nil || !tombstone.Deleted || tombstone.Revision != 2 || tombstone.Text != "" {
		t.Fatalf("deletion not replicated: %#v, %v", tombstone, err)
	}
	stale := outbox.Change{ID: "stale-edit", Module: "notes", Entity: "note", RecordID: r.ID, BaseRevision: 1, Operation: outbox.Upsert, Payload: []byte(`{"text":"stale resurrection"}`)}
	result, err := s.Push(t.Context(), "device-b", PushRequest{TenantID: 7, Change: stale})
	if err != nil || result.Status != Conflict || !result.Record.Deleted {
		t.Fatalf("stale edit resurrected deleted note: %#v, %v", result, err)
	}
}

func TestSyncOptOutAndUndeclaredEntitiesFailClosed(t *testing.T) {
	if _, err := LoadEntity(bytes.NewReader(notesManifest), nil, "note"); !errors.Is(err, ErrNotOptedIn) {
		t.Fatalf("missing opt-in accepted: %v", err)
	}
	s := openServer(t, filepath.Join(t.TempDir(), "server.sqlite"), newAccess(), entityFor(t, "manual"))
	change := outbox.Change{ID: "unregistered", Module: "billing", Entity: "invoice", RecordID: "stable-id", Operation: outbox.Upsert, Payload: []byte(`{"text":"not opted in"}`)}
	if _, err := s.Push(t.Context(), "device-a", PushRequest{TenantID: 7, Change: change}); !errors.Is(err, ErrNotOptedIn) {
		t.Fatalf("undeclared entity accepted: %v", err)
	}
	change.Module = "notes"
	change.Entity = "note"
	change.Payload = []byte(`{"text":"attachment","file_bytes":"unapproved-content"}`)
	if _, err := s.Push(t.Context(), "device-a", PushRequest{TenantID: 7, Change: change}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("file content accepted into record sync: %v", err)
	}
}

func TestRevokedReadAccessCannotReceiveConflictContents(t *testing.T) {
	access := newAccess()
	s := openServer(t, filepath.Join(t.TempDir(), "server.sqlite"), access, entityFor(t, "manual"))
	change := outbox.Change{ID: "initial", Module: "notes", Entity: "note", RecordID: "note-id", Operation: outbox.Upsert, Payload: []byte(`{"text":"protected server text"}`)}
	if _, err := s.Push(t.Context(), "device-a", PushRequest{TenantID: 7, Change: change}); err != nil {
		t.Fatal(err)
	}
	access.allow(7, 42, "notes.read", false)
	change.ID = "stale"
	change.Payload = []byte(`{"text":"write-only edit"}`)
	if result, err := s.Push(t.Context(), "device-b", PushRequest{TenantID: 7, Change: change}); !errors.Is(err, ErrForbidden) || result.Record.Text != "" {
		t.Fatalf("conflict exposed content without read access: %#v, %v", result, err)
	}
}

func TestPermissionProviderFailureLeavesPendingChangeRetryable(t *testing.T) {
	dir := t.TempDir()
	entity, access := entityFor(t, "manual"), newAccess()
	a := openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	s := openServer(t, filepath.Join(dir, "server.sqlite"), access, entity)
	mustPut(t, a, "", "retry after permission store recovers")
	unavailable := errors.New("permission provider unavailable")
	access.failure = unavailable
	if _, err := a.Push(t.Context(), s, "device-a"); !errors.Is(err, unavailable) {
		t.Fatalf("permission failure replaced or ignored: %v", err)
	}
	pending, err := a.Pending(t.Context())
	if err != nil || len(pending) != 1 {
		t.Fatalf("unavailable permission store lost write: %#v, %v", pending, err)
	}
	access.failure = nil
	if result := mustPush(t, a, s, "device-a"); len(result) != 1 || result[0].Record.Revision != 1 {
		t.Fatalf("recovered push: %#v", result)
	}
}

func TestRevokedSessionCannotPushOrPull(t *testing.T) {
	dir := t.TempDir()
	entity, access := entityFor(t, "manual"), newAccess()
	a := openDevice(t, filepath.Join(dir, "a.sqlite"), 7, entity)
	s := openServer(t, filepath.Join(dir, "server.sqlite"), access, entity)
	mustPut(t, a, "", "queued before session revocation")
	access.mu.Lock()
	delete(access.sessions, "device-a")
	access.mu.Unlock()
	if _, err := a.Push(t.Context(), s, "device-a"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("revoked session pushed: %v", err)
	}
	if _, err := a.Pull(t.Context(), s, "device-a"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("revoked session pulled: %v", err)
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM notes_records").Scan(&count); err != nil || count != 0 {
		t.Fatalf("revoked session mutated server: %d, %v", count, err)
	}
}

func TestOperationCannotBeReattributedAndAppliedAgainAfterAccountSwitch(t *testing.T) {
	s := openServer(t, filepath.Join(t.TempDir(), "server.sqlite"), newAccess(), entityFor(t, "last_write_wins"))
	change := outbox.Change{ID: "immutable-operation", Module: "notes", Entity: "note", RecordID: "note-id", Operation: outbox.Upsert, Payload: []byte(`{"text":"one operation"}`)}
	request := PushRequest{TenantID: 7, Change: change}
	if _, err := s.Push(t.Context(), "device-a", request); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(t.Context(), "device-b", request); !errors.Is(err, ErrReplay) {
		t.Fatalf("account-switch retry changed attribution or applied twice: %v", err)
	}
	r, err := readRecord(t.Context(), s.db, 7, "note-id")
	if err != nil || r.Revision != 1 {
		t.Fatalf("account-switch retry changed revision: %#v, %v", r, err)
	}
}

func TestConcurrentRetriesCommitOneServerMutation(t *testing.T) {
	s := openServer(t, filepath.Join(t.TempDir(), "server.sqlite"), newAccess(), entityFor(t, "last_write_wins"))
	request := PushRequest{TenantID: 7, Change: outbox.Change{ID: "concurrent-operation", Module: "notes", Entity: "note", RecordID: "note-id", Operation: outbox.Upsert, Payload: []byte(`{"text":"accepted once"}`)}}
	type outcome struct {
		result Result
		err    error
	}
	start := make(chan struct{})
	outcomes := make(chan outcome, 8)
	for range 8 {
		go func() {
			<-start
			result, err := s.Push(t.Context(), "device-a", request)
			outcomes <- outcome{result, err}
		}()
	}
	close(start)
	for range 8 {
		got := <-outcomes
		if got.err != nil || got.result.Record.Revision != 1 || got.result.Status != Applied {
			t.Fatalf("concurrent retry: %#v, %v", got.result, got.err)
		}
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM syncproof_changes").Scan(&count); err != nil || count != 1 {
		t.Fatalf("concurrent deliveries duplicated feed: %d, %v", count, err)
	}
}

// The server's store is the in-process application's store, reached through
// core database.Scoped: one server per process, and closing it releases the
// store for the next.
func TestServerStoreIsTheApplicationsScopedStore(t *testing.T) {
	dir := t.TempDir()
	s := openServer(t, filepath.Join(dir, "server.sqlite"), newAccess(), entityFor(t, "manual"))
	if _, err := OpenServer(filepath.Join(dir, "second.sqlite"), newAccess(), entityFor(t, "manual")); !errors.Is(err, ErrServerOpen) {
		t.Fatalf("second server opened beside the first: %v", err)
	}
	ctx := scope.WithTenant(t.Context(), 7)
	db, err := database.Scoped(ctx)
	if err != nil {
		t.Fatalf("database.Scoped on the server store: %v", err)
	}
	if db.Name("notes_records") != "notes_records" || db.Tenant() != 7 {
		t.Fatalf("scoped handle = %q, %d", db.Name("notes_records"), db.Tenant())
	}
	// Stores.After walks the tenants the store holds, ascending, once each
	// (ADR-23 R61.5).
	for _, tenant := range []int{9, 7, 9} {
		if _, err := s.db.Exec("INSERT INTO syncproof_changes (tenant_id,record_id,revision,text,deleted) VALUES (?,?,1,'',0)", tenant, "r"); err != nil {
			t.Fatal(err)
		}
	}
	stores := serverStores{db: s.db}
	if ids, err := stores.After(t.Context(), 0, 10); err != nil || !slices.Equal(ids, []scope.TenantID{7, 9}) {
		t.Fatalf("After(0) = %v, %v", ids, err)
	}
	if ids, err := stores.After(t.Context(), 0, 1); err != nil || !slices.Equal(ids, []scope.TenantID{7}) {
		t.Fatalf("After(0, 1) = %v, %v", ids, err)
	}
	if ids, err := stores.After(t.Context(), 7, 10); err != nil || !slices.Equal(ids, []scope.TenantID{9}) {
		t.Fatalf("After(7) = %v, %v", ids, err)
	}
	for _, limit := range []int{0, 1001} {
		if _, err := stores.After(t.Context(), 0, limit); errs.KindOf(err) != errs.Invalid {
			t.Fatalf("After limit %d: %v", limit, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	reopened := openServer(t, filepath.Join(dir, "server.sqlite"), newAccess(), entityFor(t, "manual"))
	if reopened == nil {
		t.Fatal("store was not released")
	}
}
