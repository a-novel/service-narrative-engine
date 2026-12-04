package dao_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/a-novel-kit/golib/postgres/postgrestest"

	"github.com/a-novel/service-narrative-engine/v2/internal/config/configtest"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
	"github.com/a-novel/service-narrative-engine/v2/internal/models/migrations"
)

func TestPgPluginVersionProofsUpdate(t *testing.T) {
	t.Parallel()

	// The ID of the API key that signs the versions again.
	const newAPIKeyID = "new-publisher-key"

	// signedAgain returns a request of that key, with a proof of its own for each version.
	signedAgain := func(keys ...dao.PluginVersionKey) *dao.PluginVersionProofsUpdateRequest {
		request := &dao.PluginVersionProofsUpdateRequest{
			APIKeyID: newAPIKeyID, Proofs: make([]dao.PluginVersionProofsUpdateItem, len(keys)),
		}

		for i, key := range keys {
			request.Proofs[i] = dao.PluginVersionProofsUpdateItem{
				PluginVersionKey: key, Proof: "header.claims" + strconv.Itoa(i) + ".signature",
			}
		}

		return request
	}

	absent := dao.PluginVersionKey{Plugin: "scenes-composer", Major: 1, Minor: 1}

	testCases := []struct {
		name string

		request *dao.PluginVersionProofsUpdateRequest

		// expect lists the versions the statement updates, in no particular order. A request that names a
		// version the registry lacks updates none.
		expect []*dao.PluginVersionKey
	}{
		{
			// The first version was published without a key, and the second with another key.
			name: "Success",

			request: signedAgain(composer100, composer1100),

			expect: []*dao.PluginVersionKey{&composer100, &composer1100},
		},
		{
			name: "Success/SeveralPlugins",

			request: signedAgain(glossary010, composer200Dev, characters010),

			expect: []*dao.PluginVersionKey{&glossary010, &composer200Dev, &characters010},
		},
		{
			name: "Success/AbsentVersion",

			request: signedAgain(composer100, absent, composer1100),
		},
		{
			// The release exists, and no prerelease of it does: the release keeps its proof.
			name: "Success/AbsentPrerelease",

			request: signedAgain(dao.PluginVersionKey{Plugin: "scenes-composer", Major: 1, Prerelease: "dev.1"}),
		},
	}

	daoPluginVersionProofsUpdate := dao.NewPgPluginVersionProofsUpdate()

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			postgrestest.RunDBTest(t, configtest.PostgresPreset, migrations.Migrations, func(ctx context.Context, t *testing.T) {
				t.Helper()

				data := pluginFixtures()
				insertFixtures(ctx, t, data)

				updated, err := daoPluginVersionProofsUpdate.Exec(ctx, testCase.request)
				require.NoError(t, err)
				require.ElementsMatch(t, testCase.expect, updated)

				if len(testCase.expect) > 0 {
					for _, item := range testCase.request.Proofs {
						version := data.version(item.PluginVersionKey)
						version.Proof, version.APIKeyID = new(item.Proof), new(newAPIKeyID)
					}
				}

				// A write of the proofs changes nothing else of a version, and leaves the translations.
				versions, messages := listRegistry(ctx, t)
				require.ElementsMatch(t, data.pluginVersions, versions)
				require.ElementsMatch(t, data.pluginMessages, messages)
			})
		})
	}
}
