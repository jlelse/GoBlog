package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	sqlite "github.com/mattn/go-sqlite3"
	"github.com/samber/go-singleflightx"
	"github.com/samber/lo"
	"github.com/schollz/sqlite3dump"
	"go.goblog.app/app/pkgs/utils"
)

type database struct {
	a                       *goBlog
	writeDb, readDb, dumpDb *sql.DB
	routeGeneration         atomic.Uint64
	// Other things
	pc         singleflightx.Group[string, []byte] // persistant cache
	pcm        sync.RWMutex                        // post creation
	sp         singleflightx.Group[string, string] // short path creation
	shortPaths *pathLookup[shortPath]              // short path lookup cache, mappings are immutable
	debug      bool
}

func (a *goBlog) initDatabase(logging bool) error {
	if a.db != nil && a.db.writeDb != nil && a.db.readDb != nil {
		return nil
	}
	if logging {
		a.info("Initialize database")
	}
	// Setup db
	dumpEnabled := a.cfg.Db.DumpFile != ""
	db, err := a.openDatabase(a.cfg.Db.File, logging, dumpEnabled)
	if err != nil {
		return err
	}
	// Create appDB
	a.db = db
	a.shutdown.Add(func() {
		if err := db.close(); err != nil {
			a.error("Failed to close database", "err", err)
		} else {
			a.info("Closed database")
		}
	})

	if dumpEnabled {
		dumpFunc := func() {
			if err := db.dump(a.cfg.Db.DumpFile); err != nil {
				a.error("Error while dump db", "err", err)
			}
		}
		a.hourlyHooks = append(a.hourlyHooks, func() {
			dumpFunc()
		})
		dumpFunc()
	}

	if logging {
		a.info("Initialized database")
	}
	return nil
}

func (a *goBlog) openDatabase(file string, logging, dump bool) (*database, error) {
	file = lo.If(strings.Contains(file, "?"), file+"&").Else(file + "?")
	// Register driver
	dbDriverName := "goblog_db_" + uuid.New().String()
	sql.Register(dbDriverName, &sqlite.SQLiteDriver{
		ConnectHook: func(c *sqlite.SQLiteConn) error {
			funcs := map[string]any{
				"mdtext":         a.renderTextSafe,
				"tolocal":        toLocalSafe,
				"toutc":          toUTCSafe,
				"wordcount":      wordCount,
				"charcount":      charCount,
				"urlize":         urlize,
				"lowerx":         strings.ToLower,
				"lowerunescaped": lowerUnescapedPath,
			}
			for n, f := range funcs {
				if err := c.RegisterFunc(n, f, true); err != nil {
					return err
				}
			}
			// These read mutable config, so they must not be marked deterministic.
			configFuncs := map[string]any{
				"reaction_allowed":  a.reactionAllowed,
				"reactions_enabled": a.reactionsEnabled,
			}
			for n, f := range configFuncs {
				if err := c.RegisterFunc(n, f, false); err != nil {
					return err
				}
			}
			return nil
		},
	})
	// Open write connection
	writeParams := make(url.Values)
	writeParams.Add("mode", "rwc")
	writeParams.Add("_txlock", "immediate")
	writeParams.Add("_journal_mode", "WAL")
	writeParams.Add("_busy_timeout", "1000")
	writeParams.Add("_synchronous", "NORMAL")
	writeParams.Add("_foreign_keys", "true")
	writeParams.Add("_stmt_cache_size", "32") // Reuse prepared statements on the single write connection
	writeDb, err := sql.Open(dbDriverName, file+writeParams.Encode())
	if err != nil {
		return nil, err
	}
	writeDb.SetMaxOpenConns(1)
	writeDb.SetMaxIdleConns(1)
	if err := writeDb.PingContext(context.Background()); err != nil {
		return nil, err
	}
	// Check available SQLite features
	if err := checkSQLiteFeatures(writeDb); err != nil {
		return nil, err
	}
	// Migrate DB
	if err := a.migrateDb(writeDb, logging); err != nil {
		return nil, err
	}
	// Open read connections
	readParams := make(url.Values)
	readParams.Add("mode", "ro") // read-only
	readParams.Add("_txlock", "deferred")
	readParams.Add("_journal_mode", "WAL")
	readParams.Add("_busy_timeout", "1000")
	readParams.Add("_synchronous", "NORMAL")
	readParams.Add("_foreign_keys", "true")
	readParams.Add("_stmt_cache_size", "8")
	readDb, err := sql.Open(dbDriverName, file+readParams.Encode())
	if err != nil {
		return nil, err
	}
	readDb.SetMaxOpenConns(readPoolLimit())
	readDb.SetMaxIdleConns(readPoolLimit())
	readDb.SetConnMaxIdleTime(time.Minute)
	if err := readDb.PingContext(context.Background()); err != nil {
		return nil, err
	}
	// Dump db
	var dumpDb *sql.DB
	if dump {
		dumpDb, err = sql.Open("sqlite3", file+readParams.Encode())
		if err != nil {
			return nil, err
		}
		dumpDb.SetMaxIdleConns(0)
		if err := dumpDb.PingContext(context.Background()); err != nil {
			return nil, err
		}
	}
	// Create custom database struct
	db := &database{
		a:       a,
		writeDb: writeDb,
		readDb:  readDb,
		dumpDb:  dumpDb,
		debug:   a.cfg.Db != nil && a.cfg.Db.Debug,
	}
	// Short paths never change once created, so the cache is not invalidated by
	// generation bumps; invalidate the path explicitly if a delete path is added.
	db.shortPaths = newPathLookup(4096, time.Hour, nil, db.queryShortPath)
	return db, nil
}

// readPoolLimit bounds read connections: enough to serve a burst on small
// machines, capped so connections and file descriptors stay bounded.
func readPoolLimit() int {
	return min(64, max(8, 2*runtime.GOMAXPROCS(0)))
}

func checkSQLiteFeatures(db *sql.DB) error {
	rows, err := db.QueryContext(context.Background(), "pragma compile_options")
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var option string
		if err := rows.Scan(&option); err != nil {
			return err
		}
		if option == "ENABLE_FTS5" {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return errors.New("sqlite not compiled with FTS5")
}

func (db *database) Exec(query string, args ...any) (sql.Result, error) {
	return db.ExecContext(context.Background(), query, args...)
}

type sqlConnection interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (db *database) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if db == nil || db.writeDb == nil {
		return nil, errors.New("database not initialized")
	}
	return db.execOn(ctx, db.writeDb, query, args...)
}

func (db *database) execOn(ctx context.Context, conn sqlConnection, query string, args ...any) (sql.Result, error) {
	ctx = db.dbBefore(ctx, query, args...)
	defer db.dbAfter(ctx, query, args...)
	return conn.ExecContext(ctx, query, args...)
}

func (db *database) execTransaction(ctx context.Context, query string, args ...any) error {
	if db == nil || db.writeDb == nil {
		return errors.New("database not initialized")
	}
	ctx = db.dbBefore(ctx, query, args...)
	defer db.dbAfter(ctx, query, args...)
	tx, err := db.writeDb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *database) Query(query string, args ...any) (*sql.Rows, error) {
	return db.QueryContext(context.Background(), query, args...)
}

func (db *database) QueryContext(ctx context.Context, query string, args ...any) (rows *sql.Rows, err error) {
	if db == nil || db.readDb == nil {
		return nil, errors.New("database not initialized")
	}
	ctx = db.dbBefore(ctx, query, args...)
	defer db.dbAfter(ctx, query, args...)
	return db.readDb.QueryContext(ctx, query, args...) //nolint:sqlclosecheck
}

func (db *database) queryStrings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	var value string
	for rows.Next() {
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

func (db *database) QueryRow(query string, args ...any) (*sql.Row, error) {
	return db.QueryRowContext(context.Background(), query, args...)
}

func (db *database) QueryRowContext(ctx context.Context, query string, args ...any) (row *sql.Row, err error) {
	if db == nil || db.readDb == nil {
		return nil, errors.New("database not initialized")
	}
	return db.queryRowOn(ctx, db.readDb, query, args...), nil
}

func (db *database) queryRowOn(ctx context.Context, conn sqlConnection, query string, args ...any) *sql.Row {
	ctx = db.dbBefore(ctx, query, args...)
	defer db.dbAfter(ctx, query, args...)
	return conn.QueryRowContext(ctx, query, args...)
}

func (db *database) dump(file string) error {
	if db == nil || db.dumpDb == nil {
		return errors.New("database not initialised")
	}
	pr, pw := io.Pipe()
	go func() {
		_ = pw.CloseWithError(sqlite3dump.DumpDB(db.dumpDb, pw, sqlite3dump.WithTransaction(false)))
	}()
	err := utils.SaveToFile(pr, file)
	_ = pr.Close()
	return err
}

func (db *database) close() error {
	if db == nil {
		return nil
	}
	var errs []error
	for _, db := range []*sql.DB{db.writeDb, db.readDb, db.dumpDb} {
		if db != nil {
			errs = append(errs, db.Close())
		}
	}
	return errors.Join(errs...)
}

func (db *database) rebuildFTSIndex() {
	_, _ = db.Exec("insert into posts_fts(posts_fts) values ('rebuild')")
}
