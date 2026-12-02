package dao_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/a-novel-kit/golib/postgres/postgrestest"

	"github.com/a-novel/service-narrative-engine/v2/internal/config/configtest"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
	"github.com/a-novel/service-narrative-engine/v2/internal/models/migrations"
)

func TestPgPluginVersionChecksumsList(t *testing.T) {
	t.Parallel()

	// Every version of the fixtures, prereleases included, in the order of the list. The glossary comes first:
	// the test publishes it before the others. The others share their date, so they follow by name, then by
	// number: 1.10.0 comes after 1.2.0.
	listed := []dao.PluginVersionKey{
		glossary010, characters010, drafts010Dev, composer100, composer120, composer1100, composer200Dev,
	}

	testCases := []struct {
		name string

		request *dao.PluginVersionChecksumsListRequest

		// expect lists the versions of the page, in its order.
		expect []dao.PluginVersionKey
	}{
		{
			name: "Success",

			request: &dao.PluginVersionChecksumsListRequest{Limit: 10},

			expect: listed,
		},
		{
			name: "Success/Page",

			request: &dao.PluginVersionChecksumsListRequest{Limit: 3, Offset: 2},

			expect: listed[2:5],
		},
		{
			name: "Success/LastPage",

			request: &dao.PluginVersionChecksumsListRequest{Limit: 3, Offset: 6},

			expect: listed[6:],
		},
		{
			name: "Success/PastEnd",

			request: &dao.PluginVersionChecksumsListRequest{Limit: 10, Offset: 7},
		},
	}

	daoPluginVersionChecksumsList := dao.NewPgPluginVersionChecksumsList()

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			postgrestest.RunDBTest(t, configtest.PostgresPreset, migrations.Migrations, func(ctx context.Context, t *testing.T) {
				t.Helper()

				data := pluginFixtures()
				data.version(glossary010).PublishedAt = createdAt.Add(-time.Hour)
				insertFixtures(ctx, t, data)

				// Each row carries the total, and a page past the end comes back empty.
				var expect []*dao.PluginVersionChecksumsListRow
				for _, checksums := range data.checksums(testCase.expect...) {
					expect = append(expect, &dao.PluginVersionChecksumsListRow{
						PluginVersionChecksums: *checksums, Total: len(listed),
					})
				}

				result, err := daoPluginVersionChecksumsList.Exec(ctx, testCase.request)
				require.NoError(t, err)
				require.Equal(t, expect, result)
			})
		})
	}
}
