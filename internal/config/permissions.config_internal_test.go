package config

import (
	"testing"

	"github.com/stretchr/testify/require"

	serviceauthentication "github.com/a-novel/service-authentication/v2/pkg/go"
	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"
)

func TestPermissions(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string

		data string

		expect    Permissions
		expectErr bool
	}{
		{
			// The roles and the purposes of API keys read from one file.
			name: "Success",

			data: "roles:\n  auth:user:\n    permissions: [narrative:plugin:read]\n" +
				"apiKeys:\n  publish-narrative-engine-plugin:\n    permissions: [narrative:plugin:publish]\n",

			expect: Permissions{
				Permissions: serviceauthentication.Permissions{
					Roles: map[string]serviceauthentication.Role{
						"auth:user": {Permissions: []string{"narrative:plugin:read"}},
					},
				},
				APIKeyPermissions: servicejsonkeys.APIKeyPermissions{
					APIKeys: map[string]servicejsonkeys.APIKeyGrant{
						"publish-narrative-engine-plugin": {Permissions: []string{"narrative:plugin:publish"}},
					},
				},
			},
		},
		{
			// Each section reads inline, and the decode still refuses a key neither section knows: a
			// misspelled section would grant no key anything.
			name: "Error/UnknownSection",

			data: "roles: {}\napiKey: {}\n",

			expectErr: true,
		},
		{
			// A misspelled list would grant the purpose nothing.
			name: "Error/UnknownGrantKey",

			data: "apiKeys:\n  publish-narrative-engine-plugin:\n    permission: [narrative:plugin:publish]\n",

			expectErr: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var decoded Permissions

			err := unmarshalYAML([]byte(testCase.data), &decoded)
			if testCase.expectErr {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			require.Equal(t, testCase.expect, decoded)
		})
	}
}
