package core_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/a-novel/service-narrative-engine/v2/internal/core"
	coremocks "github.com/a-novel/service-narrative-engine/v2/internal/core/mocks"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

func TestPluginVersionChecksumsList(t *testing.T) {
	t.Parallel()

	errFoo := errors.New("foo")

	// A prerelease published without a key and without a migration, then a release that has both.
	rows := []*dao.PluginVersionChecksumsListRow{
		{
			Plugin: "timeline", Major: 2, Prerelease: "dev.1",
			UIChecksum: "timeline ui", PublishedAt: createdAt, Total: 2,
		},
		{
			Plugin: "scenes-composer", Major: 1, Minor: 10,
			UIChecksum: "composer ui", MigrationChecksum: new("composer migration"),
			APIKeyID: new("publisher-key"), PublishedAt: updatedAt, Total: 2,
		},
	}

	page := &core.PluginVersionChecksumsPage{
		Versions: []*core.PluginVersionChecksums{
			{Plugin: "timeline", Version: "2.0.0-dev.1", UIChecksum: "timeline ui", PublishedAt: createdAt},
			{
				Plugin: "scenes-composer", Version: "1.10.0",
				UIChecksum: "composer ui", MigrationChecksum: new("composer migration"),
				APIKeyID: new("publisher-key"), PublishedAt: updatedAt,
			},
		},
		Total: 2,
	}

	testCases := []struct {
		name string

		request *core.PluginVersionChecksumsListRequest

		// daoRequest is the read the service asks for. The DAO is not called when it is nil.
		daoRequest *dao.PluginVersionChecksumsListRequest
		daoMock    daoMock[[]*dao.PluginVersionChecksumsListRow]

		expect    *core.PluginVersionChecksumsPage
		expectErr error
	}{
		{
			name: "Success",

			request: &core.PluginVersionChecksumsListRequest{Limit: 10, Offset: 5},

			daoRequest: &dao.PluginVersionChecksumsListRequest{Limit: 10, Offset: 5},
			daoMock:    daoMock[[]*dao.PluginVersionChecksumsListRow]{resp: rows},

			expect: page,
		},
		{
			// No limit takes the default page size.
			name: "Success/DefaultLimit",

			request: &core.PluginVersionChecksumsListRequest{},

			daoRequest: &dao.PluginVersionChecksumsListRequest{Limit: core.PluginVersionChecksumsListLimitDefault},
			daoMock:    daoMock[[]*dao.PluginVersionChecksumsListRow]{resp: rows},

			expect: page,
		},
		{
			name: "Success/Empty",

			request: &core.PluginVersionChecksumsListRequest{Limit: 500, Offset: 2},

			daoRequest: &dao.PluginVersionChecksumsListRequest{Limit: 500, Offset: 2},

			expect: &core.PluginVersionChecksumsPage{Versions: []*core.PluginVersionChecksums{}},
		},
		{
			name: "Error/NegativeLimit",

			request: &core.PluginVersionChecksumsListRequest{Limit: -1},

			expectErr: core.ErrInvalidRequest,
		},
		{
			name: "Error/LimitTooLarge",

			request: &core.PluginVersionChecksumsListRequest{Limit: 501},

			expectErr: core.ErrInvalidRequest,
		},
		{
			name: "Error/NegativeOffset",

			request: &core.PluginVersionChecksumsListRequest{Offset: -1},

			expectErr: core.ErrInvalidRequest,
		},
		{
			name: "Error/List",

			request: &core.PluginVersionChecksumsListRequest{Limit: 10},

			daoRequest: &dao.PluginVersionChecksumsListRequest{Limit: 10},
			daoMock:    daoMock[[]*dao.PluginVersionChecksumsListRow]{err: errFoo},

			expectErr: errFoo,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			mockDao := coremocks.NewMockPluginVersionChecksumsListDao(t)

			if testCase.daoRequest != nil {
				mockDao.EXPECT().
					Exec(mock.Anything, testCase.daoRequest).
					Return(testCase.daoMock.resp, testCase.daoMock.err)
			}

			service := core.NewPluginVersionChecksumsList(mockDao)

			result, err := service.Exec(t.Context(), testCase.request)
			require.ErrorIs(t, err, testCase.expectErr)
			require.Equal(t, testCase.expect, result)
		})
	}
}
