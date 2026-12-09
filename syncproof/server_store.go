package syncproof

import (
	"context"
	"database/sql"
	"errors"
	"sync"

	contractsconfig "github.com/goravel/framework/contracts/config"
	contractsdatabase "github.com/goravel/framework/contracts/database"
	contractsorm "github.com/goravel/framework/contracts/database/orm"
	"github.com/goravel/framework/contracts/foundation"
	goravelgorm "github.com/goravel/framework/database/gorm"
	frameworkfoundation "github.com/goravel/framework/foundation"
	"github.com/goravel/sqlite"
	gormio "gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/gorazana/core/contracts/tenancy"
	"github.com/gorazana/core/kernel/errs"
	"github.com/gorazana/core/kernel/scope"
)

// serverConnection is the connection name of the server's store.
const serverConnection = "syncproof"

// ErrServerOpen refuses a second Server while one is open in the process:
// the server's store is the in-process application's only store.
var ErrServerOpen = errors.New("syncproof: a server is already open in this process")

var installed struct {
	sync.Mutex
	server   *Server
	previous foundation.Application
}

// install makes the server's SQLite file the store of an in-process
// application, so the server reads and writes tenant rows through core
// database.Scoped (ADR-23 R47) like a module of a running application:
// tenancy.stores places every tenant on that one connection. The
// application answers nothing else.
func install(s *Server) error {
	installed.Lock()
	defer installed.Unlock()
	if installed.server != nil {
		return ErrServerOpen
	}
	orm, err := gormio.Open(sqlite.OpenDB(s.db), &gormio.Config{Logger: logger.Discard})
	if err != nil {
		return err
	}
	installed.server, installed.previous = s, frameworkfoundation.App
	frameworkfoundation.App = serverApp{orm: serverORM{db: orm}, stores: serverStores{db: s.db}}
	return nil
}

// uninstall restores the application that was installed before s.
func uninstall(s *Server) {
	installed.Lock()
	defer installed.Unlock()
	if installed.server != s {
		return
	}
	frameworkfoundation.App, installed.server, installed.previous = installed.previous, nil, nil
}

type serverApp struct {
	foundation.Application
	orm    serverORM
	stores serverStores
}

func (a serverApp) MakeOrm() contractsorm.Orm        { return a.orm }
func (serverApp) MakeConfig() contractsconfig.Config { return serverConfig{} }
func (a serverApp) Make(key any) (any, error) {
	if key == tenancy.StoresBinding {
		return a.stores, nil
	}
	return nil, frameworkfoundation.NewBindingNotFoundError(key)
}

// serverConfig registers the store's connection, without a prefix.
type serverConfig struct{ contractsconfig.Config }

func (serverConfig) Get(path string, _ ...any) any {
	if path == "database.connections."+serverConnection {
		return map[string]any{"driver": "sqlite"}
	}
	return nil
}
func (serverConfig) GetString(string, ...string) string { return "" }

// serverStores places every tenant on the server's store.
type serverStores struct{ db *sql.DB }

var _ tenancy.Stores = serverStores{}

func (serverStores) Locate(ctx context.Context, id scope.TenantID) (tenancy.Store, error) {
	if err := ctx.Err(); err != nil {
		return tenancy.Store{}, err
	}
	if id == 0 {
		return tenancy.Store{}, ErrInvalid
	}
	return tenancy.Store{Connection: serverConnection}, nil
}

// After walks the tenants the server's store holds: every tenant with a
// committed change in its feed (each accepted push appends one in the same
// transaction as its receipt and record), ids ascending after the given id
// (ADR-23 R61.5). A limit outside 1…1000 is errs.Invalid.
func (s serverStores) After(ctx context.Context, after scope.TenantID, limit int) ([]scope.TenantID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 1000 {
		return nil, errs.New(errs.Invalid, "syncproof.tenant.page_limit", "core.errors.invalid")
	}
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT tenant_id FROM syncproof_changes WHERE tenant_id>? ORDER BY tenant_id LIMIT ?", uint64(after), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []scope.TenantID
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, scope.TenantID(id))
	}
	return ids, rows.Err()
}

// serverGrammar is SQLite's grammar without the application JSON service.
type serverGrammar struct{ *sqlite.Grammar }

func (serverGrammar) CompileJsonColumnsUpdate(values map[string]any) (map[string]any, error) {
	return values, nil
}

// serverORM is Goravel's ORM on the server's SQLite connection.
type serverORM struct {
	contractsorm.Orm
	db  *gormio.DB
	ctx context.Context
}

func (o serverORM) WithContext(ctx context.Context) contractsorm.Orm { o.ctx = ctx; return o }
func (o serverORM) Connection(string) contractsorm.Orm               { return o }
func (serverORM) Config() contractsdatabase.Config {
	return contractsdatabase.Config{Driver: "sqlite", Connection: serverConnection}
}

func (o serverORM) Query() contractsorm.Query {
	ctx := o.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return goravelgorm.NewQuery(ctx, nil, o.Config(), o.db, serverGrammar{sqlite.NewGrammar(nil, "")}, nil, nil, nil, nil)
}

func (o serverORM) Transaction(fn func(contractsorm.Query) error) error {
	tx, err := o.Query().BeginTransaction()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
