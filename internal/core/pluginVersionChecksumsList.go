package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"

	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

// PluginVersionChecksumsListDao reads a page of the versions of every plugin, with their checksums.
type PluginVersionChecksumsListDao interface {
	Exec(
		ctx context.Context, request *dao.PluginVersionChecksumsListRequest,
	) ([]*dao.PluginVersionChecksumsListRow, error)
}

// PluginVersionChecksumsListLimitDefault is the page size of a [PluginVersionChecksumsListRequest] whose Limit
// is zero.
const PluginVersionChecksumsListLimitDefault = 100

// PluginVersionChecksumsListRequest selects a page of the versions of every plugin.
type PluginVersionChecksumsListRequest struct {
	// Limit caps the page at 500 versions. It defaults to [PluginVersionChecksumsListLimitDefault] when zero.
	Limit int `validate:"min=0,max=500"`
	// Offset is how many versions come before the page, oldest first.
	Offset int `validate:"min=0"`
}

// PluginVersionChecksumsList reads every version of every plugin, page by page and oldest first, each with
// the checksums of its modules: what a publisher needs to sign its versions again. Prereleases are listed
// too, and the caller chooses among the versions. Each page carries the total, so a client knows when it
// holds every version.
type PluginVersionChecksumsList struct {
	dao PluginVersionChecksumsListDao
}

func NewPluginVersionChecksumsList(dao PluginVersionChecksumsListDao) *PluginVersionChecksumsList {
	return &PluginVersionChecksumsList{dao: dao}
}

func (service *PluginVersionChecksumsList) Exec(
	ctx context.Context, request *PluginVersionChecksumsListRequest,
) (*PluginVersionChecksumsPage, error) {
	ctx, span := otel.Tracer().Start(ctx, "core.PluginVersionChecksumsList")
	defer span.End()

	span.SetAttributes(
		attribute.Int("plugin_versions.limit", request.Limit),
		attribute.Int("plugin_versions.offset", request.Offset),
	)

	err := validate.Struct(request)
	if err != nil {
		return nil, otel.ReportError(span, errors.Join(err, ErrInvalidRequest))
	}

	if request.Limit == 0 {
		request.Limit = PluginVersionChecksumsListLimitDefault
	}

	rows, err := service.dao.Exec(ctx, &dao.PluginVersionChecksumsListRequest{
		Limit:  request.Limit,
		Offset: request.Offset,
	})
	if err != nil {
		return nil, otel.ReportError(span, fmt.Errorf("list plugin version checksums: %w", err))
	}

	page := &PluginVersionChecksumsPage{
		Versions: lo.Map(rows, func(row *dao.PluginVersionChecksumsListRow, _ int) *PluginVersionChecksums {
			return &PluginVersionChecksums{
				Plugin:            row.Plugin,
				Version:           formatPluginVersion(row.PluginVersionKey),
				UIChecksum:        row.UIChecksum,
				MigrationChecksum: row.MigrationChecksum,
				APIKeyID:          row.APIKeyID,
				PublishedAt:       row.PublishedAt,
			}
		}),
	}

	// Every row carries the total, and a page past the end carries none.
	if len(rows) > 0 {
		page.Total = rows[0].Total
	}

	return page, nil
}
