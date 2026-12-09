// Package syncproof is a deliberately limited, headless notes replication
// experiment. It is not the future gorazana/sync product or a public endpoint.
package syncproof

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io"

	"github.com/gorazana/core/contracts/security"
	"github.com/gorazana/core/module/manifest"
	"github.com/gorazana/core/outbox"
)

var (
	ErrUnauthenticated = errors.New("sync authentication required")
	ErrForbidden       = errors.New("sync permission denied")
	ErrInvalid         = errors.New("invalid sync request")
	ErrNotOptedIn      = errors.New("entity has not opted into sync")
	ErrReplay          = errors.New("operation ID was reused with different content")
	ErrConflict        = errors.New("base revision is not available")
	ErrPending         = errors.New("record has a pending local change")
)

// Entity requires a validated module manifest and native-owned sync declaration.
// This proof understands the notes/note adapter and its id/revision fields only.
type Entity struct{ module, key, policy string }

func LoadEntity(moduleReader, syncReader io.Reader, key string) (Entity, error) {
	metadata, err := manifest.Decode(moduleReader)
	if err != nil {
		return Entity{}, err
	}
	if syncReader == nil {
		return Entity{}, ErrNotOptedIn
	}
	entities, err := readSyncDeclaration(syncReader)
	if err != nil {
		return Entity{}, err
	}
	for _, item := range entities {
		if item.Key != key {
			continue
		}
		if metadata.Key != "notes" || key != "note" || item.IDField != "id" || item.RevisionField != "revision" {
			return Entity{}, ErrNotOptedIn
		}
		return Entity{module: metadata.Key, key: item.Key, policy: item.ConflictPolicy}, nil
	}
	return Entity{}, ErrNotOptedIn
}

func (e Entity) valid() bool {
	return e.module == "notes" && e.key == "note" && (e.policy == "manual" || e.policy == "server_wins" || e.policy == "last_write_wins")
}

//go:embed testdata/notes/module.json
var notesManifest []byte

//go:embed testdata/notes/sync.json
var notesSync []byte

// NotesEntity reads the real, explicitly opted-in synthetic module fixture.
func NotesEntity() (Entity, error) {
	return LoadEntity(bytes.NewReader(notesManifest), bytes.NewReader(notesSync), "note")
}

// Principal comes from server-owned authentication and active tenant membership,
// never from an entity payload or a client-provided context value.
type Principal struct{ TenantID, ActorID uint }

// Access is a trusted server adapter. Authenticate must validate credential
// expiry, revocation, active membership and tenant availability on EVERY call.
// Permissions is Core's neutral security.Permissions port, with no provider
// import; it reads the tenant and actor from the trusted kernel scope.
type Access interface {
	Authenticate(context.Context, string) (Principal, error)
	security.Permissions
}

type Record struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Text     string `json:"text"`
	Deleted  bool   `json:"deleted"`
}

type Status string

const (
	Applied    Status = "applied"
	Conflict   Status = "conflict"
	ServerWins Status = "server_wins"
)

type Result struct {
	ChangeID string `json:"change_id"`
	Status   Status `json:"status"`
	Record   Record `json:"record"`
}

// TenantID is an expected-scope assertion, checked against the authenticated
// session. It never selects the SQL scope by itself. Actor IDs are not accepted.
type PushRequest struct {
	TenantID uint
	Change   outbox.Change
}
type PullRequest struct {
	TenantID uint
	After    int64
}
type Page struct {
	Records []Record
	Cursor  int64
}
