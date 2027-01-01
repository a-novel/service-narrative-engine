package core_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/a-novel-kit/golib/transaction"
	"github.com/a-novel-kit/golib/transaction/transactiontest"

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

	// The iat of the request tokens of the cases, and of the last write of the version they find.
	signedAt := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	lastSignedAt := signedAt.Add(-time.Hour)

	// valid returns a request the registry takes, signed at signedAt, changed by each of changes.
	valid := func(changes ...func(request *core.PluginMessagesUpdateRequest)) *core.PluginMessagesUpdateRequest {
		request := &core.PluginMessagesUpdateRequest{
			Plugin: "scenes-composer", Version: "1.10.0",
			Languages: map[string]core.PluginTranslation{"fr": french, "en": english},
			IssuedAt:  signedAt,
		}

		for _, change := range changes {
			change(request)
		}

		return request
	}

	withLanguages := func(languages map[string]core.PluginTranslation) func(*core.PluginMessagesUpdateRequest) {
		return func(request *core.PluginMessagesUpdateRequest) { request.Languages = languages }
	}

	signed := func(issuedAt time.Time) func(*core.PluginMessagesUpdateRequest) {
		return func(request *core.PluginMessagesUpdateRequest) { request.IssuedAt = issuedAt }
	}

	// composer1100 is the version the cases write, as the lock names it.
	composer1100 := &dao.PluginMessagesLockRequest{Plugin: "scenes-composer", Major: 1, Minor: 10}

	// lastWrite returns the lock's answer for a version whose translations a token signed at issuedAt last
	// wrote, or no key when issuedAt is nil.
	lastWrite := func(issuedAt *time.Time) *daoMock[*dao.PluginMessagesWrite] {
		return &daoMock[*dao.PluginMessagesWrite]{resp: &dao.PluginMessagesWrite{IssuedAt: issuedAt}}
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

	// stored returns the write a request for version 1.10.0 of the composer, signed at signedAt, asks for.
	stored := func(languages ...dao.PluginVersionInsertLanguage) *dao.PluginMessagesUpsertRequest {
		return &dao.PluginMessagesUpsertRequest{
			PluginVersionKey: composer1100.PluginVersionKey, Languages: languages, IssuedAt: new(signedAt),
		}
	}

	both := stored(daoLanguage("en", english), daoLanguage("fr", french))

	unsigned := stored(daoLanguage("en", english), daoLanguage("fr", french))
	unsigned.IssuedAt = nil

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

		// lockMock is the lock's answer for the version of the request. The lock is not called when it is nil.
		lockMock *daoMock[*dao.PluginMessagesWrite]
		// daoRequest is the write the service asks for. The DAO is not called when it is nil, so nothing is
		// stored.
		daoRequest *dao.PluginMessagesUpsertRequest
		daoErr     error
		// transactor runs the write. A transactor that runs it as it is when nil.
		transactor transaction.Transactor

		expectErr error
		// expectField is the field a refused request breaks, as the validator names it under the request, and
		// expectRule the rule it breaks.
		expectField string
		expectRule  string
		// expectRefused is what the registry does not store, as a document the database would change, by its path
		// in the body, and the rule it breaks.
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

	repeated := french
	repeated.Messages = json.RawMessage(`{"exports": {"scenes": "Scènes", "scenes": "Scène"}}`)

	testCases := []testCase{
		{
			// The languages are stored in the order of their tags, with the iat of the write, which is newer
			// than the last one.
			name: "Success",

			request: valid(),

			lockMock:   lastWrite(new(lastSignedAt)),
			daoRequest: both,
		},
		{
			// A version is translated in English when it is published, so a later write may leave it out.
			name: "Success/WithoutEnglish",

			request: valid(withLanguages(map[string]core.PluginTranslation{"fr": french})),

			lockMock:   lastWrite(new(lastSignedAt)),
			daoRequest: stored(daoLanguage("fr", french)),
		},
		{
			name: "Success/Prerelease",

			request: valid(func(request *core.PluginMessagesUpdateRequest) { request.Version = "2.0.0-dev.1" }),

			lockMock: lastWrite(new(lastSignedAt)),
			daoRequest: &dao.PluginMessagesUpsertRequest{
				Plugin: "scenes-composer", Major: 2, Prerelease: "dev.1",
				Languages: []dao.PluginVersionInsertLanguage{daoLanguage("en", english), daoLanguage("fr", french)},
				IssuedAt:  new(signedAt),
			},
		},
		{
			name: "Success/MostLanguages",

			request: valid(withLanguages(manyLanguages(100))),

			lockMock:   lastWrite(new(lastSignedAt)),
			daoRequest: stored(mostLanguages...),
		},
		{
			// No key signed the last write, so any signed write comes after it.
			name: "Success/LastUnsigned",

			request: valid(),

			lockMock:   lastWrite(nil),
			daoRequest: both,
		},
		{
			// A write no key signed, as a local stack takes, is not ordered, and stores no iat.
			name: "Success/Unsigned",

			request: valid(signed(time.Time{})),

			lockMock:   lastWrite(new(signedAt)),
			daoRequest: unsigned,
		},
		{
			// The iat counts whole seconds, so a token of the same second as the last write is no newer.
			name: "Error/Stale",

			request: valid(signed(lastSignedAt)),

			lockMock: lastWrite(new(lastSignedAt)),

			expectErr: core.ErrPluginMessagesStale,
		},
		{
			// A token signed before the last write, as a replayed one is, puts no older translations back.
			name: "Error/Stale/Older",

			request: valid(signed(lastSignedAt.Add(-time.Second))),

			lockMock: lastWrite(new(lastSignedAt)),

			expectErr: core.ErrPluginMessagesStale,
		},
		{
			name: "Error/VersionNotFound",

			request: valid(),

			lockMock: &daoMock[*dao.PluginMessagesWrite]{err: dao.ErrPluginVersionNotFound},

			expectErr: core.ErrPluginVersionNotFound,
		},
		{
			name: "Error/Lock",

			request: valid(),

			lockMock: &daoMock[*dao.PluginMessagesWrite]{err: errFoo},

			expectErr: errFoo,
		},
		{
			name: "Error/Internal",

			request: valid(),

			lockMock:   lastWrite(new(lastSignedAt)),
			daoRequest: both,
			daoErr:     errFoo,

			expectErr: errFoo,
		},
		{
			name: "Error/Transaction",

			request: valid(),

			transactor: transactiontest.NewFailingTransactor(errFoo),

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
		// PluginVersionPublish covers each rule of a translation. This proves that each language of the request
		// takes them.
		invalid("Languages/BlankTitle", "Languages[fr].Title", "notblank", withLanguages(
			map[string]core.PluginTranslation{"en": english, "fr": blank},
		)),

		{
			// PluginVersionPublish covers each spelling the rule refuses. This proves the write holds its languages
			// to it.
			name: "Error/Languages/OtherSpelling",

			request: valid(withLanguages(map[string]core.PluginTranslation{"fr_fr": french})),

			expectErr:     core.ErrInvalidRequest,
			expectRefused: &core.FieldError{Path: "languages[fr_fr]", Rule: "pluginlanguage"},
		},
		{
			// InstanceContentUpdate covers each rule of the document check. This proves that the messages of each
			// language take it, under their path in the body.
			name: "Error/Languages/MessagesUnstorable",

			request: valid(withLanguages(map[string]core.PluginTranslation{"en": english, "fr": nul})),

			expectErr:     core.ErrInvalidRequest,
			expectRefused: &core.FieldError{Path: "languages[fr].messages", Rule: "nonul"},
		},
		{
			name: "Error/Languages/MessagesRepeatedName",

			request: valid(withLanguages(map[string]core.PluginTranslation{"en": english, "fr": repeated})),

			expectErr:     core.ErrInvalidRequest,
			expectRefused: &core.FieldError{Path: "languages[fr].messages", Rule: "uniquenames"},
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

			mockLock := coremocks.NewMockPluginMessagesLockDao(t)
			mockDao := coremocks.NewMockPluginMessagesUpdateDao(t)

			if testCase.lockMock != nil {
				lockRequest := composer1100
				if testCase.daoRequest != nil {
					lockRequest = &dao.PluginMessagesLockRequest{PluginVersionKey: testCase.daoRequest.PluginVersionKey}
				}

				mockLock.EXPECT().Exec(mock.Anything, lockRequest).Return(testCase.lockMock.resp, testCase.lockMock.err)
			}

			if testCase.daoRequest != nil {
				mockDao.EXPECT().Exec(mock.Anything, testCase.daoRequest).Return(testCase.daoErr)
			}

			transactor := testCase.transactor
			if transactor == nil {
				transactor = transactiontest.NewTransactor()
			}

			service := core.NewPluginMessagesUpdate(mockLock, mockDao, transactor)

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
