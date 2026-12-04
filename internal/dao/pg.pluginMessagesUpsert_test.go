package dao_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/a-novel-kit/golib/postgres/postgrestest"

	"github.com/a-novel/service-narrative-engine/v2/internal/config/configtest"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
	"github.com/a-novel/service-narrative-engine/v2/internal/models/migrations"
)

func TestPgPluginMessagesUpsert(t *testing.T) {
	t.Parallel()

	// language returns the translations a request stores in a language, which the fixtures spell as
	// pluginMessages does.
	language := func(tag, title string) dao.PluginVersionInsertLanguage {
		return dao.PluginVersionInsertLanguage{
			Language: tag, Title: title, Description: "About " + title,
			Messages: json.RawMessage(`{"title": "` + title + `"}`),
		}
	}

	request := func(
		key dao.PluginVersionKey, languages ...dao.PluginVersionInsertLanguage,
	) *dao.PluginMessagesUpsertRequest {
		return &dao.PluginMessagesUpsertRequest{PluginVersionKey: key, Languages: languages}
	}

	// upserted returns the translations the registry holds once it applied a request to held: each language of
	// the request in place of the row its version held for it, or beside the rows it held.
	upserted := func(held []*dao.PluginMessages, request *dao.PluginMessagesUpsertRequest) []*dao.PluginMessages {
		for _, language := range request.Languages {
			row := pluginMessages(request.PluginVersionKey, language.Language, language.Title)

			index := slices.IndexFunc(held, func(other *dao.PluginMessages) bool {
				return other.PluginVersionKey == row.PluginVersionKey && other.Language == row.Language
			})
			if index < 0 {
				held = append(held, row)
			} else {
				held[index] = row
			}
		}

		return held
	}

	untitled := language("de", "Szenenkomponist")
	untitled.Title = ""

	testCases := []struct {
		name string

		request *dao.PluginMessagesUpsertRequest

		expectErr error
	}{
		{
			// The version keeps its English, which the request leaves out.
			name: "Success/Replace",

			request: request(composer1100, language("fr", "Compositeur")),
		},
		{
			name: "Success/Add",

			request: request(composer100, language("fr", "Compositeur de scènes")),
		},
		{
			// The version keeps its French.
			name: "Success/ReplaceAndAdd",

			request: request(composer1100, language("de", "Szenenkomponist"), language("en", "Composer")),
		},
		{
			name: "Success/Prerelease",

			request: request(composer200Dev, language("en", "Composer"), language("fr", "Compositeur")),
		},
		{
			name: "Error/AbsentVersion",

			request: request(dao.PluginVersionKey{Plugin: "scenes-composer", Major: 1, Minor: 1}, language("en", "Composer")),

			expectErr: dao.ErrPluginVersionNotFound,
		},
		{
			// The release exists, and no prerelease of it does.
			name: "Error/AbsentPrerelease",

			request: request(
				dao.PluginVersionKey{Plugin: "scenes-composer", Major: 1, Prerelease: "dev.1"}, language("en", "Composer"),
			),

			expectErr: dao.ErrPluginVersionNotFound,
		},
		{
			name: "Error/AbsentPlugin",

			request: request(dao.PluginVersionKey{Plugin: "absent", Major: 1}, language("en", "Absent")),

			expectErr: dao.ErrPluginVersionNotFound,
		},
	}

	daoPluginMessagesUpsert := dao.NewPgPluginMessagesUpsert()

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			postgrestest.RunDBTest(t, configtest.PostgresPreset, migrations.Migrations, func(ctx context.Context, t *testing.T) {
				t.Helper()

				data := pluginFixtures()
				insertFixtures(ctx, t, data)

				err := daoPluginMessagesUpsert.Exec(ctx, testCase.request)
				require.ErrorIs(t, err, testCase.expectErr)

				expectMessages := data.pluginMessages
				if testCase.expectErr == nil {
					expectMessages = upserted(expectMessages, testCase.request)
				}

				// A write of the translations leaves every version as it is.
				versions, messages := listRegistry(ctx, t)
				require.ElementsMatch(t, data.pluginVersions, versions)
				require.ElementsMatch(t, expectMessages, messages)
			})
		})
	}

	// A translation the schema refuses stores neither itself nor the others.
	t.Run("Error/StoresNothing", func(t *testing.T) {
		t.Parallel()

		postgrestest.RunDBTest(t, configtest.PostgresPreset, migrations.Migrations, func(ctx context.Context, t *testing.T) {
			t.Helper()

			data := pluginFixtures()
			insertFixtures(ctx, t, data)

			err := daoPluginMessagesUpsert.Exec(ctx, request(composer1100, language("en", "Composer"), untitled))
			require.Error(t, err)
			require.NotErrorIs(t, err, dao.ErrPluginVersionNotFound)

			_, messages := listRegistry(ctx, t)
			require.ElementsMatch(t, data.pluginMessages, messages)
		})
	})
}
