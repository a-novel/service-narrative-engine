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

//go:embed pg.pluginVersionProofsUpdate.sql
var pluginVersionProofsUpdateQuery string

// PluginVersionProofsUpdateItem is one version of a [PluginVersionProofsUpdateRequest], with the proof it
// takes.
type PluginVersionProofsUpdateItem struct {
	PluginVersionKey

	// Proof is the token the API key of the request signed for the version, a compact JWT.
	Proof string
}

// PluginVersionProofsUpdateRequest is the input to [PgPluginVersionProofsUpdate.Exec].
type PluginVersionProofsUpdateRequest struct {
	// APIKeyID is the ID of the API key that signed every proof of the request.
	APIKeyID string

	// Proofs lists the versions to sign again, each once.
	Proofs []PluginVersionProofsUpdateItem
}

// PgPluginVersionProofsUpdate replaces the proof of each version a request names, and the ID of the key that
// signed it, in one statement. It returns the versions it updated: all of them, or none when the registry
// lacks one, which leaves every version as it is.
type PgPluginVersionProofsUpdate struct{}

func NewPgPluginVersionProofsUpdate() *PgPluginVersionProofsUpdate {
	return &PgPluginVersionProofsUpdate{}
}

func (dao *PgPluginVersionProofsUpdate) Exec(
	ctx context.Context, request *PluginVersionProofsUpdateRequest,
) ([]*PluginVersionKey, error) {
	ctx, span := otel.Tracer().Start(ctx, "dao.PgPluginVersionProofsUpdate")
	defer span.End()

	db, err := postgres.GetContext(ctx)
	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("get postgres context: %w", err))
	}

	plugins := lo.Map(request.Proofs, func(item PluginVersionProofsUpdateItem, _ int) string { return item.Plugin })
	majors := lo.Map(request.Proofs, func(item PluginVersionProofsUpdateItem, _ int) int { return item.Major })
	minors := lo.Map(request.Proofs, func(item PluginVersionProofsUpdateItem, _ int) int { return item.Minor })
	patches := lo.Map(request.Proofs, func(item PluginVersionProofsUpdateItem, _ int) int { return item.Patch })
	prereleases := lo.Map(
		request.Proofs, func(item PluginVersionProofsUpdateItem, _ int) string { return item.Prerelease },
	)
	proofs := lo.Map(request.Proofs, func(item PluginVersionProofsUpdateItem, _ int) string { return item.Proof })

	var entities []*PluginVersionKey

	err = db.NewRaw(
		pluginVersionProofsUpdateQuery,
		request.APIKeyID,
		bun.List(plugins), bun.List(majors), bun.List(minors), bun.List(patches), bun.List(prereleases),
		bun.List(proofs),
	).Scan(ctx, &entities)
	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("execute query: %w", err))
	}

	return entities, nil
}
