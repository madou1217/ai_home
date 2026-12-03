package sqlitefile

import (
	"context"
	"database/sql"
	"errors"
)

// Transaction is the narrow internal SQL transaction boundary shared by
// identity and mailbox storage. SQL is supplied only by trusted adapters.
type Initialization interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type Transaction interface {
	Initialization
	Commit() error
	Rollback() error
}

// TransactionDB exposes no raw writable connection. Query consumes and
// closes its rows before returning; the caller supplies a SELECT only.
type TransactionDB interface {
	Initialize(context.Context, func(Initialization) error) error
	BeginTx(context.Context) (Transaction, error)
	Query(context.Context, string, []any, func(*sql.Rows) error) error
}

type PoolTransactions struct{ DB *sql.DB }

func (p PoolTransactions) BeginTx(ctx context.Context) (Transaction, error) {
	return p.DB.BeginTx(ctx, nil)
}
func (p PoolTransactions) Query(ctx context.Context, q string, args []any, consume func(*sql.Rows) error) (err error) {
	rows, e := p.DB.QueryContext(ctx, q, args...)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	return consume(rows)
}

func (p PoolTransactions) Initialize(ctx context.Context, initialize func(Initialization) error) error {
	tx, e := p.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = initialize(tx); e != nil {
		return e
	}
	return tx.Commit()
}
