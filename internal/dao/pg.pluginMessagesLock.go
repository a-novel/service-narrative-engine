package dao

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/a-novel-kit/golib/otel"
	"github.com/a-novel-kit/golib/postgres"
)

//go:embed pg.pluginMessagesLock.sql
var pluginMessagesLockQuery string

// PluginMessagesWrite is the last write of the translations of one version of a plugin.
type PluginMessagesWrite struct {
	// IssuedAt is the "iat" of the request token that made the write. Nil when no API key signed it.
	IssuedAt *time.Time `bun:"messages_issued_at"`
}

// PluginMessagesLockRequest is the input to [PgPluginMessagesLock.Exec].
type PluginMessagesLockRequest struct {
	PluginVersionKey
}

// PgPluginMessagesLock locks one version of a plugin until the transaction ends, so the writes of its
// translations run one at a time, and returns the last of them. A version the registry lacks returns
// [ErrPluginVersionNotFound].
type PgPluginMessagesLock struct{}

func NewPgPluginMessagesLock() *PgPluginMessagesLock {
	return &PgPluginMessagesLock{}
}

func (dao *PgPluginMessagesLock) Exec(
	ctx context.Context, request *PluginMessagesLockRequest,
) (*PluginMessagesWrite, error) {
	ctx, span := otel.Tracer().Start(ctx, "dao.PgPluginMessagesLock")
	defer span.End()

	db, err := postgres.GetContext(ctx)
	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("get postgres context: %w", err))
	}

	entity := &PluginMessagesWrite{}

	err = db.NewRaw(
		pluginMessagesLockQuery,
		request.Plugin, request.Major, request.Minor, request.Patch, request.Prerelease,
	).Scan(ctx, entity)
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.Join(err, ErrPluginVersionNotFound)
	}

	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("execute query: %w", err))
	}

	return entity, nil
}
