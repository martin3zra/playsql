package playsql

import (
	"errors"
	"reflect"
)

// ErrNotFound is returned by First and Find when no row matches.
var ErrNotFound = errors.New("playsql: no rows found")

// ErrNotSoftDeletable is returned by Restore on a model without a soft-delete column.
var ErrNotSoftDeletable = errors.New("playsql: model is not soft-deletable")

// ErrLockOutsideTx is returned when LockForUpdate or SharedLock is called on a
// query that is not running inside a transaction. Under autocommit the lock is
// released before the rows are scanned, so the call would silently do nothing.
var ErrLockOutsideTx = errors.New("playsql: pessimistic lock requires a transaction")

// IsUniqueViolation reports whether err (or any error it wraps) is a unique or
// primary-key constraint violation, on any supported driver:
//
//	if err := db.Insert(ctx, &user); playsql.IsUniqueViolation(err) {
//		return errEmailTaken
//	}
//
// It recognizes the drivers' own error types without importing them:
// PostgreSQL SQLSTATE 23505 (lib/pq, pgx), MySQL error 1062, SQL Server errors
// 2627/2601 (go-mssqldb) and SQLite's extended codes 2067/1555 (modernc,
// mattn).
func IsUniqueViolation(err error) bool {
	return anyInChain(err, isUniqueViolation)
}

func isUniqueViolation(err error) bool {
	if e, ok := err.(interface{ SQLState() string }); ok { // lib/pq, pgx
		return e.SQLState() == "23505"
	}
	if e, ok := err.(interface{ SQLErrorNumber() int32 }); ok { // go-mssqldb
		n := e.SQLErrorNumber()
		return n == 2627 || n == 2601
	}
	if e, ok := err.(interface{ Code() int }); ok { // modernc sqlite
		return sqliteUniqueCode(int64(e.Code()))
	}
	// Drivers that expose the code only as a struct field.
	v := reflect.ValueOf(err)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return false
	}
	if n, ok := intField(v, "Number"); ok && v.Type().Name() == "MySQLError" { // go-sql-driver/mysql
		return n == 1062
	}
	if n, ok := intField(v, "ExtendedCode"); ok { // mattn/go-sqlite3
		return sqliteUniqueCode(n)
	}
	return false
}

// sqliteUniqueCode: SQLITE_CONSTRAINT_UNIQUE and SQLITE_CONSTRAINT_PRIMARYKEY.
func sqliteUniqueCode(n int64) bool { return n == 2067 || n == 1555 }

func intField(v reflect.Value, name string) (int64, bool) {
	f := v.FieldByName(name)
	if !f.IsValid() {
		return 0, false
	}
	switch f.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return f.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return int64(f.Uint()), true
	}
	return 0, false
}

// anyInChain reports whether match holds for err or anything it wraps,
// following both Unwrap() error and Unwrap() []error.
func anyInChain(err error, match func(error) bool) bool {
	for err != nil {
		if match(err) {
			return true
		}
		switch u := err.(type) {
		case interface{ Unwrap() []error }:
			for _, e := range u.Unwrap() {
				if anyInChain(e, match) {
					return true
				}
			}
			return false
		case interface{ Unwrap() error }:
			err = u.Unwrap()
		default:
			return false
		}
	}
	return false
}
