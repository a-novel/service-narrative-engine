package dao

import (
	"context"
	_ "embed"
	"fmt"

	"go.opentelemetry.io/otel/attribute"

	"github.com/a-novel-kit/golib/otel"
	"github.com/a-novel-kit/golib/postgres"
)

//go:embed pg.pluginVersionChecksumsList.sql
var pluginVersionChecksumsListQuery string

// PluginVersionChecksumsListRequest is the input to [PgPluginVersionChecksumsList.Exec].
type PluginVersionChecksumsListRequest struct {
	// Limit caps the versions in the page.
	Limit int
	// Offset is how many versions come before the page, oldest first.
	Offset int
}

// PluginVersionChecksumsListRow is one version of a page.
type PluginVersionChecksumsListRow struct {
	PluginVersionChecksums

	// Total counts every version of the registry, beyond the page.
	Total int `bun:"total"`
}

// PgPluginVersionChecksumsList reads a page of every version of every plugin with its checksums, oldest first,
// prereleases included. Each row carries the total, and a page past the end comes back empty.
type PgPluginVersionChecksumsList struct{}

func NewPgPluginVersionChecksumsList() *PgPluginVersionChecksumsList {
	return &PgPluginVersionChecksumsList{}
}

func (dao *PgPluginVersionChecksumsList) Exec(
	ctx context.Context, request *PluginVersionChecksumsListRequest,
) ([]*PluginVersionChecksumsListRow, error) {
	ctx, span := otel.Tracer().Start(ctx, "dao.PgPluginVersionChecksumsList")
	defer span.End()

	db, err := postgres.GetContext(ctx)
	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("get postgres context: %w", err))
	}

	var entities []*PluginVersionChecksumsListRow

	err = db.NewRaw(pluginVersionChecksumsListQuery, request.Limit, request.Offset).Scan(ctx, &entities)
	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("execute query: %w", err))
	}

	span.SetAttributes(attribute.Int("plugin_versions.count", len(entities)))

	return entities, nil
}
