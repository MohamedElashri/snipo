package repository

import (
	"context"
	"database/sql"
	"errors"
)

// DBTX is the SQL operations shared by a connection pool and a transaction.
type DBTX interface {
	rowQuerier
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	PrepareContext(context.Context, string) (*sql.Stmt, error)
}

type transaction struct {
	*sql.Tx
	owned bool
}

// beginTx lets repository methods participate in a caller-owned transaction.
func beginTx(ctx context.Context, db DBTX, opts *sql.TxOptions) (transaction, error) {
	switch db := db.(type) {
	case *sql.Tx:
		return transaction{Tx: db}, nil
	case *sql.DB:
		tx, err := db.BeginTx(ctx, opts)
		return transaction{Tx: tx, owned: true}, err
	default:
		return transaction{}, errors.New("database cannot begin a transaction")
	}
}

func (tx transaction) Commit() error {
	if tx.owned {
		return tx.Tx.Commit()
	}
	return nil
}

func (tx transaction) Rollback() error {
	if tx.owned {
		return tx.Tx.Rollback()
	}
	return nil
}
