package main

import (
	"sync"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/windows"
)

// Use Windows' SQLite in read-only mode. This handles the editor's live WAL
// without copying its database, starting helper processes or requiring CGO.
type sqliteAPI struct {
	open        func(string, *uintptr, int32, uintptr) int32
	close       func(uintptr) int32
	prepare     func(uintptr, string, int32, *uintptr, uintptr) int32
	bindText    func(uintptr, int32, string, int32, uintptr) int32
	step        func(uintptr) int32
	columnCount func(uintptr) int32
	columnText  func(uintptr, int32) string
	finalize    func(uintptr) int32
	busyTimeout func(uintptr, int32) int32
}

var systemSQLite = sync.OnceValue(func() *sqliteAPI {
	dll := windows.NewLazySystemDLL("winsqlite3.dll")
	var api sqliteAPI
	for name, fn := range map[string]any{
		"sqlite3_open_v2":      &api.open,
		"sqlite3_close":        &api.close,
		"sqlite3_prepare_v2":   &api.prepare,
		"sqlite3_step":         &api.step,
		"sqlite3_column_count": &api.columnCount,
		"sqlite3_column_text":  &api.columnText,
		"sqlite3_finalize":     &api.finalize,
		"sqlite3_bind_text":    &api.bindText,
	} {
		proc := dll.NewProc(name)
		if proc.Find() != nil {
			return nil
		}
		purego.RegisterFunc(fn, proc.Addr())
	}
	if proc := dll.NewProc("sqlite3_busy_timeout"); proc.Find() == nil {
		purego.RegisterFunc(&api.busyTimeout, proc.Addr())
	}
	return &api
})

func sqliteQuery(path, query string, maxRows int, args ...string) [][]string {
	api := systemSQLite()
	if api == nil || maxRows <= 0 {
		return nil
	}
	const readOnly = 1
	const row = 100
	var db, stmt uintptr
	rc := api.open(path, &db, readOnly, 0)
	if db != 0 {
		defer api.close(db)
	}
	if rc != 0 {
		return nil
	}
	if api.busyTimeout != nil {
		api.busyTimeout(db, 120)
	}
	if api.prepare(db, query, -1, &stmt, 0) != 0 {
		return nil
	}
	defer api.finalize(stmt)
	for i, arg := range args {
		// SQLITE_TRANSIENT copies the string before the Go call returns.
		if api.bindText(stmt, int32(i+1), arg, -1, ^uintptr(0)) != 0 {
			return nil
		}
	}
	cols := int(api.columnCount(stmt))
	if cols <= 0 {
		return nil
	}
	var out [][]string
	for len(out) < maxRows && api.step(stmt) == row {
		r := make([]string, cols)
		for i := 0; i < cols; i++ {
			r[i] = api.columnText(stmt, int32(i))
		}
		out = append(out, r)
	}
	return out
}

func sqliteText(path, query string, args ...string) string {
	rows := sqliteQuery(path, query, 1, args...)
	if len(rows) == 0 || len(rows[0]) == 0 {
		return ""
	}
	return rows[0][0]
}
