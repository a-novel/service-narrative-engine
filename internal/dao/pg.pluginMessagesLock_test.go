package dao_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/a-novel-kit/golib/postgres"
	"github.com/a-novel-kit/golib/postgres/postgrestest"

	"github.com/a-novel/service-narrative-engine/v2/internal/config/configtest"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
	"github.com/a-novel/service-narrative-engine/v2/internal/models/migrations"
)

func TestPgPluginMessagesLock(t *testing.T) {
	t.Parallel()

	// pgLockNotAvailable is the SQLSTATE of a lock wait past lock_timeout.
	const pgLockNotAvailable = "55P03"

	testCases := []struct {
		name string

		// held is the version another transaction locked first. None when its plugin is empty.
		held    dao.PluginVersionKey
		request *dao.PluginMessagesLockRequest

		expect        *dao.PluginMessagesWrite
		expectBlocked bool
		expectErr     error
	}{
		{
			// The latest release of the composer holds the iat of its last translations write.
			name: "Success",

			request: &dao.PluginMessagesLockRequest{PluginVersionKey: composer1100},

			expect: &dao.PluginMessagesWrite{IssuedAt: new(pluginMessagesIssuedAt)},
		},
		{
			// No API key signed a write of these translations.
			name: "Success/Unsigned",

			request: &dao.PluginMessagesLockRequest{PluginVersionKey: composer100},

			expect: &dao.PluginMessagesWrite{},
		},
		{
			// A lock on one version leaves the other versions of the plugin free.
			name: "Success/OtherVersion",

			held:    composer100,
			request: &dao.PluginMessagesLockRequest{PluginVersionKey: composer1100},

			expect: &dao.PluginMessagesWrite{IssuedAt: new(pluginMessagesIssuedAt)},
		},
		{
			name: "Success/SameVersionWaits",

			held:    composer1100,
			request: &dao.PluginMessagesLockRequest{PluginVersionKey: composer1100},

			expectBlocked: true,
		},
		{
			name: "Error/AbsentVersion",

			request: &dao.PluginMessagesLockRequest{Plugin: "scenes-composer", Major: 1, Minor: 1},

			expectErr: dao.ErrPluginVersionNotFound,
		},
		{
			// The release exists, and no prerelease of it does.
			name: "Error/AbsentPrerelease",

			request: &dao.PluginMessagesLockRequest{Plugin: "scenes-composer", Major: 1, Prerelease: "dev.1"},

			expectErr: dao.ErrPluginVersionNotFound,
		},
	}

	daoPluginMessagesLock := dao.NewPgPluginMessagesLock()

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			postgrestest.RunDBTest(t, configtest.PostgresPreset, migrations.Migrations, func(ctx context.Context, t *testing.T) {
				t.Helper()

				insertFixtures(ctx, t, pluginFixtures())

				db, err := postgres.GetContext(ctx)
				require.NoError(t, err)

				if testCase.held.Plugin != "" {
					holder, err := db.BeginTx(ctx, nil)
					require.NoError(t, err)
					t.Cleanup(func() { _ = holder.Rollback() })

					_, err = daoPluginMessagesLock.Exec(
						postgres.WithTx(ctx, holder), &dao.PluginMessagesLockRequest{PluginVersionKey: testCase.held},
					)
					require.NoError(t, err)
				}

				waiter, err := db.BeginTx(ctx, nil)
				require.NoError(t, err)
				t.Cleanup(func() { _ = waiter.Rollback() })

				// The waiter gives up after a short wait instead of waiting for the holder to end.
				_, err = waiter.NewRaw("SET LOCAL lock_timeout = '100ms'").Exec(ctx)
				require.NoError(t, err)

				write, err := daoPluginMessagesLock.Exec(postgres.WithTx(ctx, waiter), testCase.request)
				if testCase.expectBlocked {
					code, _ := postgres.SQLState(err)
					require.Equal(t, pgLockNotAvailable, code)

					return
				}

				require.ErrorIs(t, err, testCase.expectErr)
				require.Equal(t, testCase.expect, write)
			})
		})
	}
}
