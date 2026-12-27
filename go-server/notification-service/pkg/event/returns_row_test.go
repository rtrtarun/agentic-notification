package event

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
)

var errLate = errors.New("commit failed")

// lateErrorDriver answers every query with one row and then an error, or then the end.
type lateErrorDriver struct{ after error }

func (d lateErrorDriver) Connect(context.Context) (driver.Conn, error) { return lateConn(d), nil }
func (d lateErrorDriver) Driver() driver.Driver                        { return nil }

type lateConn struct{ after error }

func (lateConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (lateConn) Close() error                        { return nil }
func (lateConn) Begin() (driver.Tx, error)           { return nil, errors.New("not used") }
func (c lateConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &lateRows{after: c.after}, nil
}

type lateRows struct {
	sent  bool
	after error
}

func (*lateRows) Columns() []string { return []string{"id"} }
func (*lateRows) Close() error      { return nil }
func (r *lateRows) Next(dest []driver.Value) error {
	if r.sent {
		return r.after
	}
	r.sent, dest[0] = true, "e"
	return nil
}

func TestReturnsRowReportsAnErrorThatFollowsTheRow(t *testing.T) {
	for _, tc := range []struct {
		after, want error
		written     bool
	}{{after: errLate, want: errLate}, {after: io.EOF, written: true}} {
		conn := sql.OpenDB(lateErrorDriver{after: tc.after})
		written, err := NewPostgresRepository(conn).returnsRow(context.Background(), "INSERT")
		if !errors.Is(err, tc.want) || written != tc.written {
			t.Errorf("after %v: written %v, err %v", tc.after, written, err)
		}
		_ = conn.Close()
	}
}
