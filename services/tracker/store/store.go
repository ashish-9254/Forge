package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DBTX is what both a connection pool and a transaction can do, so the same
// queries run either way.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store runs the service's queries against a pool or a transaction.
type Store struct {
	q DBTX
}

func New(q DBTX) *Store {
	return &Store{q: q}
}

// DB wraps the connection pool and can group queries into one transaction.
type DB struct {
	pool *pgxpool.Pool
}

func NewDB(pool *pgxpool.Pool) *DB {
	return &DB{pool: pool}
}

// Store returns a Store that runs each query on its own, outside a transaction.
func (d *DB) Store() *Store {
	return New(d.pool)
}

// InTx runs fn inside one transaction: everything it does is saved together, or
// none of it is (when fn returns an error).
func (d *DB) InTx(ctx context.Context, fn func(*Store) error) error {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // does nothing once committed

	if err := fn(New(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}
