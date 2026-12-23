package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"

	"github.com/stretchr/testify/require"
)

// pausingConnector opens connections to the database at the path. Each
// connection calls beforeSessions before it reads the sessions.
type pausingConnector struct {
	driver         driver.Driver
	path           string
	beforeSessions func()
}

func (c pausingConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(dataSourceName(c.path))
	return pausingConnection{Conn: conn, beforeSessions: c.beforeSessions}, err
}

func (c pausingConnector) Driver() driver.Driver {
	return c.driver
}

type pausingConnection struct {
	driver.Conn
	beforeSessions func()
}

func (c pausingConnection) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if query == selectSessions {
		c.beforeSessions()
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func TestLoadReadsBothTablesOfOneCommit(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	before := loadModel(t, store)
	var updateErr error
	db := sql.OpenDB(pausingConnector{
		driver:         openRaw(t, store).Driver(),
		path:           store.path,
		beforeSessions: func() { updateErr = store.UpdateModel(context.Background(), addTicketAndTwoSessions) },
	})
	conn, err := db.Conn(context.Background())
	require.NoError(t, err)
	pausing := &Store{path: store.path, db: db, conn: conn}
	defer func() { _ = pausing.Close() }()

	loaded, err := pausing.Load(context.Background())
	require.NoError(t, updateErr)
	require.NoError(t, err)
	require.Equal(t, before, loaded)
	require.Len(t, loadModel(t, store).Sessions(), 2)
}
