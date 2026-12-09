// Command syncproof runs a synthetic, in-process two-device demonstration.
// It creates no listener and its fixture credentials are never an auth service.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gorazana/core/kernel/scope"
	"github.com/gorazana/core/kernel/subject"
	"github.com/gorazana/native/syncproof"
)

type fixtureAccess struct{}

func (fixtureAccess) Authenticate(_ context.Context, credential string) (syncproof.Principal, error) {
	switch credential {
	case "synthetic-device-a":
		return syncproof.Principal{TenantID: 7, ActorID: 41}, nil
	case "synthetic-device-b":
		return syncproof.Principal{TenantID: 7, ActorID: 42}, nil
	default:
		return syncproof.Principal{}, syncproof.ErrUnauthenticated
	}
}

// Allows implements security.Permissions from the trusted kernel scope.
func (fixtureAccess) Allows(ctx context.Context, permission string, _ ...subject.Ref) (bool, error) {
	current := scope.From(ctx)
	if current.Tenant != 7 || (current.Actor.ID != 41 && current.Actor.ID != 42) {
		return false, nil
	}
	switch permission {
	case "notes.read", "notes.write", "notes.delete":
		return true, nil
	default:
		return false, nil
	}
}

func (a fixtureAccess) AllowsEach(ctx context.Context, permissions []string) (map[string]bool, error) {
	allowed := make(map[string]bool, len(permissions))
	for _, permission := range permissions {
		allowed[permission], _ = a.Allows(ctx, permission)
	}
	return allowed, nil
}

func (a fixtureAccess) Where(ctx context.Context, permission string) ([]string, bool, error) {
	all, err := a.Allows(ctx, permission)
	return nil, all, err
}

type report struct {
	Directory              string           `json:"directory"`
	RecordID               string           `json:"record_id"`
	OfflineSurvivedRestart bool             `json:"offline_survived_restart"`
	RetryDeduplicated      bool             `json:"retry_deduplicated"`
	SecondDevice           syncproof.Record `json:"second_device"`
	Conflict               syncproof.Result `json:"conflict"`
	PreservedLocalVersion  syncproof.Record `json:"preserved_local_version"`
	PendingConflicts       int              `json:"pending_conflicts"`
}

func run(ctx context.Context, directory string) (report, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return report{}, err
	}
	for _, name := range []string{"device-a.sqlite", "device-b.sqlite", "server.sqlite"} {
		if _, err := os.Stat(filepath.Join(directory, name)); !errors.Is(err, os.ErrNotExist) {
			return report{}, fmt.Errorf("proof needs fresh database paths: %s", name)
		}
	}
	entity, err := syncproof.NotesEntity()
	if err != nil {
		return report{}, err
	}
	a, err := syncproof.OpenDevice(filepath.Join(directory, "device-a.sqlite"), 7, entity)
	if err != nil {
		return report{}, err
	}
	defer func() {
		if a != nil {
			a.Close()
		}
	}()
	record, err := a.Put(ctx, "", "Created offline on device A")
	if err != nil {
		return report{}, err
	}
	if err := a.Close(); err != nil {
		return report{}, err
	}
	a, err = syncproof.OpenDevice(filepath.Join(directory, "device-a.sqlite"), 7, entity)
	if err != nil {
		return report{}, err
	}
	pending, err := a.Pending(ctx)
	if err != nil {
		return report{}, err
	}
	if len(pending) != 1 || pending[0].Change.RecordID != record.ID {
		return report{}, errors.New("offline record did not survive restart")
	}
	s, err := syncproof.OpenServer(filepath.Join(directory, "server.sqlite"), fixtureAccess{}, entity)
	if err != nil {
		return report{}, err
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	first, err := s.Push(ctx, "synthetic-device-a", syncproof.PushRequest{TenantID: 7, Change: pending[0].Change})
	if err != nil {
		return report{}, err
	}
	// Simulate a lost response followed by server restart: the device has not
	// acknowledged its durable entry, and must resend the same operation ID.
	if err := s.Close(); err != nil {
		return report{}, err
	}
	s, err = syncproof.OpenServer(filepath.Join(directory, "server.sqlite"), fixtureAccess{}, entity)
	if err != nil {
		return report{}, err
	}
	retry, err := a.Push(ctx, s, "synthetic-device-a")
	if err != nil {
		return report{}, err
	}
	if len(retry) != 1 || retry[0] != first || first.Record.Revision != 1 {
		return report{}, errors.New("retry duplicated or altered the accepted change")
	}
	b, err := syncproof.OpenDevice(filepath.Join(directory, "device-b.sqlite"), 7, entity)
	if err != nil {
		return report{}, err
	}
	defer b.Close()
	if _, err := b.Pull(ctx, s, "synthetic-device-b"); err != nil {
		return report{}, err
	}
	second, err := b.Get(ctx, record.ID)
	if err != nil {
		return report{}, err
	}
	if second.Text != record.Text || second.Revision != 1 {
		return report{}, errors.New("second device did not receive the record")
	}
	if _, err := a.Put(ctx, record.ID, "Accepted server edit from device A"); err != nil {
		return report{}, err
	}
	if _, err := b.Put(ctx, record.ID, "Competing offline edit on device B"); err != nil {
		return report{}, err
	}
	if _, err := a.Push(ctx, s, "synthetic-device-a"); err != nil {
		return report{}, err
	}
	conflicts, err := b.Push(ctx, s, "synthetic-device-b")
	if err != nil {
		return report{}, err
	}
	if len(conflicts) != 1 || conflicts[0].Status != syncproof.Conflict || conflicts[0].Record.Revision != 2 {
		return report{}, errors.New("expected manual conflict was not returned")
	}
	local, err := b.Get(ctx, record.ID)
	if err != nil {
		return report{}, err
	}
	pending, err = b.Pending(ctx)
	if err != nil {
		return report{}, err
	}
	if len(pending) != 1 || local.Text != "Competing offline edit on device B" {
		return report{}, errors.New("conflicting local version was discarded")
	}
	return report{Directory: directory, RecordID: record.ID, OfflineSurvivedRestart: true, RetryDeduplicated: true, SecondDevice: second, Conflict: conflicts[0], PreservedLocalVersion: local, PendingConflicts: len(pending)}, nil
}

func main() {
	directory := flag.String("dir", "", "fresh directory for the three durable SQLite databases (temporary directory by default)")
	flag.Parse()
	var err error
	if *directory == "" {
		*directory, err = os.MkdirTemp("", "gorazana-syncproof-")
	}
	if err == nil {
		var result report
		result, err = run(context.Background(), *directory)
		if err == nil {
			encoder := json.NewEncoder(os.Stdout)
			encoder.SetIndent("", "  ")
			err = encoder.Encode(result)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
