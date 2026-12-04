package dao

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/samber/lo"
	"github.com/uptrace/bun"

	"github.com/a-novel-kit/golib/otel"
	"github.com/a-novel-kit/golib/postgres"
)

//go:embed pg.pluginVersionChecksumsSelect.sql
var pluginVersionChecksumsSelectQuery string

// PluginVersionChecksumsSelectRequest is the input to [PgPluginVersionChecksumsSelect.Exec].
type PluginVersionChecksumsSelectRequest struct {
	// Versions names the versions to read, each once.
	Versions []PluginVersionKey
}

// PgPluginVersionChecksumsSelect reads the checksums of the versions a request names, in no particular order.
// It returns nothing for a version the registry lacks.
type PgPluginVersionChecksumsSelect struct{}

func NewPgPluginVersionChecksumsSelect() *PgPluginVersionChecksumsSelect {
	return &PgPluginVersionChecksumsSelect{}
}

func (dao *PgPluginVersionChecksumsSelect) Exec(
	ctx context.Context, request *PluginVersionChecksumsSelectRequest,
) ([]*PluginVersionChecksums, error) {
	ctx, span := otel.Tracer().Start(ctx, "dao.PgPluginVersionChecksumsSelect")
	defer span.End()

	db, err := postgres.GetContext(ctx)
	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("get postgres context: %w", err))
	}

	plugins := lo.Map(request.Versions, func(key PluginVersionKey, _ int) string { return key.Plugin })
	majors := lo.Map(request.Versions, func(key PluginVersionKey, _ int) int { return key.Major })
	minors := lo.Map(request.Versions, func(key PluginVersionKey, _ int) int { return key.Minor })
	patches := lo.Map(request.Versions, func(key PluginVersionKey, _ int) int { return key.Patch })
	prereleases := lo.Map(request.Versions, func(key PluginVersionKey, _ int) string { return key.Prerelease })

	var entities []*PluginVersionChecksums

	err = db.NewRaw(
		pluginVersionChecksumsSelectQuery,
		bun.List(plugins), bun.List(majors), bun.List(minors), bun.List(patches), bun.List(prereleases),
		len(request.Versions),
	).Scan(ctx, &entities)
	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("execute query: %w", err))
	}

	return entities, nil
}
