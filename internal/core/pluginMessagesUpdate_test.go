package core_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/go-playground/validator/v10"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/a-novel/service-narrative-engine/v2/internal/core"
	coremocks "github.com/a-novel/service-narrative-engine/v2/internal/core/mocks"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

func TestPluginMessagesUpdate(t *testing.T) {
	t.Parallel()

	errFoo := errors.New("foo")

	english := core.PluginTranslation{
		Title: "Scenes Composer", Description: "Lays a story out in beats and scenes.",
		Messages: json.RawMessage(`{"exports": {"scenes": "Scenes"}}`),
	}
	french := core.PluginTranslation{
		Title: "Compositeur de scènes", Description: "Découpe une histoire en temps forts et en scènes.",
		Messages: json.RawMessage(`{"exports": {"scenes": "Scènes"}}`),
	}

	// valid returns a request the registry takes, changed by each of changes.
	valid := func(changes ...func(request *core.PluginMessagesUpdateRequest)) *core.PluginMessagesUpdateRequest {
		request := &core.PluginMessagesUpdateRequest{
			Plugin: "scenes-composer", Version: "1.10.0",
			Languages: map[string]core.PluginTranslation{"fr": french, "en": english},
		}

		for _, change := range changes {
			change(request)
		}

		return request
	}

	withLanguages := func(languages map[string]core.PluginTranslation) func(*core.PluginMessagesUpdateRequest) {
		return func(request *core.PluginMessagesUpdateRequest) { request.Languages = languages }
	}

	// manyLanguages names count languages, a private use tag each: x-a0, x-a1, and so on.
	manyLanguages := func(count int) map[string]core.PluginTranslation {
		languages := make(map[string]core.PluginTranslation, count)
		for i := range count {
			languages["x-a"+strconv.Itoa(i)] = english
		}

		return languages
	}

	daoLanguage := func(language string, translation core.PluginTranslation) dao.PluginVersionInsertLanguage {
		return dao.PluginVersionInsertLanguage{
			Language: language, Title: translation.Title, Description: translation.Description,
			Messages: translation.Messages,
		}
	}

	// stored returns the write a request for version 1.10.0 of the composer asks for.
	stored := func(languages ...dao.PluginVersionInsertLanguage) *dao.PluginMessagesUpsertRequest {
		return &dao.PluginMessagesUpsertRequest{Plugin: "scenes-composer", Major: 1, Minor: 10, Languages: languages}
	}

	// The 100 languages of manyLanguages, as the service stores them: in the order of their tags, which is not
	// the order of their numbers.
	mostLanguages := make([]dao.PluginVersionInsertLanguage, 100)
	for i := range mostLanguages {
		mostLanguages[i] = daoLanguage("x-a"+strconv.Itoa(i), english)
	}

	slices.SortFunc(mostLanguages, func(a, b dao.PluginVersionInsertLanguage) int {
		return strings.Compare(a.Language, b.Language)
	})

	type testCase struct {
		name string

		request *core.PluginMessagesUpdateRequest

		// daoRequest is the write the service asks for. The DAO is not called when it is nil, so nothing is
		// stored.
		daoRequest *dao.PluginMessagesUpsertRequest
		daoErr     error

		expectErr error
		// expectField is the field a refused request breaks, as the validator names it under the request, and
		// expectRule the rule it breaks.
		expectField string
		expectRule  string
		// expectRefused is the document the database would not store as it is, by its path in the body, and
		// the rule it breaks.
		expectRefused *core.FieldError
	}

	// invalid returns a case for a request the validator refuses, naming the field and the rule it breaks.
	invalid := func(name, field, rule string, change func(request *core.PluginMessagesUpdateRequest)) testCase {
		return testCase{
			name: "Error/" + name, request: valid(change),
			expectErr: core.ErrInvalidRequest, expectField: field, expectRule: rule,
		}
	}

	blank := french
	blank.Title = " \t"

	nul := french
	nul.Messages = json.RawMessage(`{"exports": {"scenes": "Sc\u0000nes"}}`)

	loneSurrogate := french
	loneSurrogate.Messages = json.RawMessage(`{"exports": {"scenes": "\ud83d"}}`)

	testCases := []testCase{
		{
			// The languages are stored in the order of their tags.
			name: "Success",

			request: valid(),

			daoRequest: stored(daoLanguage("en", english), daoLanguage("fr", french)),
		},
		{
			// A version is translated in English when it is published, so a later write may leave it out.
			name: "Success/WithoutEnglish",

			request: valid(withLanguages(map[string]core.PluginTranslation{"fr": french})),

			daoRequest: stored(daoLanguage("fr", french)),
		},
		{
			name: "Success/Prerelease",

			request: valid(func(request *core.PluginMessagesUpdateRequest) { request.Version = "2.0.0-dev.1" }),

			daoRequest: &dao.PluginMessagesUpsertRequest{
				Plugin: "scenes-composer", Major: 2, Prerelease: "dev.1",
				Languages: []dao.PluginVersionInsertLanguage{daoLanguage("en", english), daoLanguage("fr", french)},
			},
		},
		{
			name: "Success/MostLanguages",

			request: valid(withLanguages(manyLanguages(100))),

			daoRequest: stored(mostLanguages...),
		},
		{
			name: "Error/VersionNotFound",

			request: valid(),

			daoRequest: stored(daoLanguage("en", english), daoLanguage("fr", french)),
			daoErr:     dao.ErrPluginVersionNotFound,

			expectErr: core.ErrPluginVersionNotFound,
		},
		{
			name: "Error/Internal",

			request: valid(),

			daoRequest: stored(daoLanguage("en", english), daoLanguage("fr", french)),
			daoErr:     errFoo,

			expectErr: errFoo,
		},

		// The name and the version follow the rules of the registry's reads, which their own tests cover.
		invalid("Plugin", "Plugin", "dns_rfc1035_label", func(request *core.PluginMessagesUpdateRequest) {
			request.Plugin = "Scenes_Composer"
		}),
		invalid("Plugin/Missing", "Plugin", "required", func(request *core.PluginMessagesUpdateRequest) {
			request.Plugin = ""
		}),
		invalid("Version", "Version", "pluginversion", func(request *core.PluginMessagesUpdateRequest) {
			request.Version = "1.10.0+build.5"
		}),
		invalid("Version/Missing", "Version", "required", func(request *core.PluginMessagesUpdateRequest) {
			request.Version = ""
		}),

		invalid("Languages/Missing", "Languages", "required", withLanguages(nil)),
		invalid("Languages/None", "Languages", "min", withLanguages(map[string]core.PluginTranslation{})),
		invalid("Languages/TooMany", "Languages", "max", withLanguages(manyLanguages(101))),
		// PluginVersionPublish covers each spelling the rule refuses. This proves the write holds its languages
		// to it.
		invalid("Languages/OtherSpelling", "Languages[fr_fr]", "pluginlanguage", withLanguages(
			map[string]core.PluginTranslation{"fr_fr": french},
		)),
		// PluginVersionPublish covers each rule of a translation. This proves that each language of the request
		// takes them.
		invalid("Languages/BlankTitle", "Languages[fr].Title", "notblank", withLanguages(
			map[string]core.PluginTranslation{"en": english, "fr": blank},
		)),

		{
			// InstanceContentUpdate covers each rule of the document check. This proves that the messages of each
			// language take it, under their path in the body.
			name: "Error/Languages/MessagesUnstorable",

			request: valid(withLanguages(map[string]core.PluginTranslation{"en": english, "fr": nul})),

			expectErr:     core.ErrInvalidRequest,
			expectRefused: &core.FieldError{Path: "languages[fr].messages", Rule: "nonul"},
		},
		{
			// The first refused language, in the order of the tags, is the one reported.
			name: "Error/Languages/FirstUnstorable",

			request: valid(withLanguages(map[string]core.PluginTranslation{"fr": nul, "de": loneSurrogate, "it": nul})),

			expectErr:     core.ErrInvalidRequest,
			expectRefused: &core.FieldError{Path: "languages[de].messages", Rule: "nolonesurrogate"},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			mockDao := coremocks.NewMockPluginMessagesUpdateDao(t)

			if testCase.daoRequest != nil {
				mockDao.EXPECT().Exec(mock.Anything, testCase.daoRequest).Return(testCase.daoErr)
			}

			service := core.NewPluginMessagesUpdate(mockDao)

			err := service.Exec(t.Context(), testCase.request)
			require.ErrorIs(t, err, testCase.expectErr)

			if testCase.expectRefused != nil {
				refused, ok := errors.AsType[*core.FieldError](err)
				require.True(t, ok)
				require.Equal(t, testCase.expectRefused, refused)
			}

			if testCase.expectField == "" {
				return
			}

			fields, ok := errors.AsType[validator.ValidationErrors](err)
			require.True(t, ok)
			require.Len(t, fields, 1)
			require.Equal(t, "PluginMessagesUpdateRequest."+testCase.expectField, fields[0].Namespace())
			require.Equal(t, testCase.expectRule, fields[0].Tag())
		})
	}
}
