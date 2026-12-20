package playsql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/martin3zra/playsql"
)

var errUnreachable = errors.New("unreachable")

// unreachableDriver never connects, and counts how often a pool made from it is closed: sql.DB.Close closes its
// connector. It takes the name "sqlite3", which playsql has a grammar for and these tests link no driver for.
type unreachableDriver struct{ closed int }

func (d *unreachableDriver) Open(string) (driver.Conn, error) { return nil, errUnreachable }
func (d *unreachableDriver) OpenConnector(string) (driver.Connector, error) {
	return unreachable{d}, nil
}

type unreachable struct{ d *unreachableDriver }

func (c unreachable) Connect(context.Context) (driver.Conn, error) { return nil, errUnreachable }
func (c unreachable) Driver() driver.Driver                        { return c.d }
func (c unreachable) Close() error                                 { c.d.closed++; return nil }

func TestOpenDSNClosesThePoolWhenThePingFails(t *testing.T) {
	d := &unreachableDriver{}
	sql.Register("sqlite3", d)

	db, err := playsql.OpenDSN("sqlite3", "anything")
	if db != nil || !errors.Is(err, errUnreachable) {
		t.Fatalf("OpenDSN = %v, %v; want the ping error", db, err)
	}
	if d.closed != 1 {
		t.Errorf("the pool was closed %d times, want once", d.closed)
	}
}
