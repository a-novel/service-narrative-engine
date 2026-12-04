package dao_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/a-novel-kit/golib/postgres/postgrestest"

	"github.com/a-novel/service-narrative-engine/v2/internal/config/configtest"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
	"github.com/a-novel/service-narrative-engine/v2/internal/models/migrations"
)

func TestPgPluginVersionChecksumsSelect(t *testing.T) {
	t.Parallel()

	absent := dao.PluginVersionKey{Plugin: "scenes-composer", Major: 1, Minor: 1}
	// The release exists, and no prerelease of it does.
	absentPrerelease := dao.PluginVersionKey{Plugin: "scenes-composer", Major: 1, Prerelease: "dev.1"}

	testCases := []struct {
		name string

		request *dao.PluginVersionChecksumsSelectRequest

		// expect lists the versions read, in no particular order.
		expect []dao.PluginVersionKey
	}{
		{
			// The first version ships no migration and was published without a key. The second ships a
			// migration, and the third was also published with a key.
			name: "Success",

			request: &dao.PluginVersionChecksumsSelectRequest{
				Versions: []dao.PluginVersionKey{composer100, composer120, composer1100},
			},

			expect: []dao.PluginVersionKey{composer100, composer120, composer1100},
		},
		{
			name: "Success/SeveralPlugins",

			request: &dao.PluginVersionChecksumsSelectRequest{
				Versions: []dao.PluginVersionKey{glossary010, composer200Dev, characters010},
			},

			expect: []dao.PluginVersionKey{glossary010, composer200Dev, characters010},
		},
		{
			// The registry returns the versions it holds, and nothing for the others.
			name: "Success/SomeAbsent",

			request: &dao.PluginVersionChecksumsSelectRequest{
				Versions: []dao.PluginVersionKey{absent, composer120, absentPrerelease},
			},

			expect: []dao.PluginVersionKey{composer120},
		},
		{
			name: "Success/AllAbsent",

			request: &dao.PluginVersionChecksumsSelectRequest{
				Versions: []dao.PluginVersionKey{absent, absentPrerelease, {Plugin: "absent", Major: 1}},
			},
		},
	}

	daoPluginVersionChecksumsSelect := dao.NewPgPluginVersionChecksumsSelect()

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			postgrestest.RunDBTest(t, configtest.PostgresPreset, migrations.Migrations, func(ctx context.Context, t *testing.T) {
				t.Helper()

				data := pluginFixtures()
				insertFixtures(ctx, t, data)

				result, err := daoPluginVersionChecksumsSelect.Exec(ctx, testCase.request)
				require.NoError(t, err)
				require.ElementsMatch(t, data.checksums(testCase.expect...), result)
			})
		})
	}
}
