package dao

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/samber/lo"
	"github.com/uptrace/bun"

	"github.com/a-novel-kit/golib/otel"
	"github.com/a-novel-kit/golib/postgres"
)

//go:embed pg.pluginMessagesUpsert.sql
var pluginMessagesUpsertQuery string

// PluginMessagesUpsertRequest is the input to [PgPluginMessagesUpsert.Exec].
type PluginMessagesUpsertRequest struct {
	PluginVersionKey

	// Languages holds the translations to store, each language once.
	Languages []PluginVersionInsertLanguage

	// IssuedAt is the "iat" of the request token of the write, which the version keeps as the last one. Nil
	// when no API key signed the write.
	IssuedAt *time.Time
}

// PgPluginMessagesUpsert stores translations of one version of a plugin, in one statement: all of them or
// none, with the "iat" of the write. Each language replaces the one the version held, and the version keeps its
// other languages. A version the registry lacks fails the write with [ErrPluginVersionNotFound].
type PgPluginMessagesUpsert struct{}

func NewPgPluginMessagesUpsert() *PgPluginMessagesUpsert {
	return &PgPluginMessagesUpsert{}
}

func (dao *PgPluginMessagesUpsert) Exec(ctx context.Context, request *PluginMessagesUpsertRequest) error {
	ctx, span := otel.Tracer().Start(ctx, "dao.PgPluginMessagesUpsert")
	defer span.End()

	db, err := postgres.GetContext(ctx)
	if err != nil {
		return otel.ReportError(span, fmt.Errorf("get postgres context: %w", err))
	}

	languages := lo.Map(request.Languages, func(item PluginVersionInsertLanguage, _ int) string { return item.Language })
	titles := lo.Map(request.Languages, func(item PluginVersionInsertLanguage, _ int) string { return item.Title })
	descriptions := lo.Map(
		request.Languages, func(item PluginVersionInsertLanguage, _ int) string { return item.Description },
	)
	messages := lo.Map(
		request.Languages, func(item PluginVersionInsertLanguage, _ int) string { return string(item.Messages) },
	)

	_, err = db.NewRaw(
		pluginMessagesUpsertQuery,
		request.Plugin, request.Major, request.Minor, request.Patch, request.Prerelease, request.IssuedAt,
		bun.List(languages), bun.List(titles), bun.List(descriptions), bun.List(messages),
	).Exec(ctx)

	code, constraint := postgres.SQLState(err)
	if code == pgForeignKeyViolation && constraint == "plugin_messages_version_fkey" {
		err = errors.Join(err, ErrPluginVersionNotFound)
	}

	if err != nil {
		return otel.ReportError(span, fmt.Errorf("execute query: %w", err))
	}

	return nil
}
