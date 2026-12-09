package config

import (
	serviceauthentication "github.com/a-novel/service-authentication/v2/pkg/go"
	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"
)

// The permissions of users, which their roles grant.
const (
	// PermissionProjectRead grants reading the caller's own projects.
	PermissionProjectRead = "narrative:project:read"
	// PermissionProjectWrite grants creating, changing and deleting the caller's own projects.
	PermissionProjectWrite = "narrative:project:write"
	// PermissionPluginRead grants reading the plugin registry: its plugins, and the manifest, the modules and the
	// translations of each version.
	PermissionPluginRead = "narrative:plugin:read"
)

// The permissions of API keys, which the purpose of a key grants. The request token of a key names the one its
// route requires in its "scope".
const (
	// PermissionPluginPublish grants publishing a version of a plugin to the registry.
	PermissionPluginPublish = "narrative:plugin:publish"
	// PermissionPluginMessagesWrite grants replacing the translations of a version the registry holds.
	PermissionPluginMessagesWrite = "narrative:plugin:messages:write"
	// PermissionPluginProofsWrite grants signing again the versions the registry holds.
	PermissionPluginProofsWrite = "narrative:plugin:proofs:write"
	// PermissionPluginChecksumsRead grants listing the checksums of the versions the registry holds.
	PermissionPluginChecksumsRead = "narrative:plugin:checksums:read"
)

// Permissions is the permissions file: what each role grants its users, and what each purpose grants its API
// keys.
type Permissions struct {
	serviceauthentication.Permissions `yaml:",inline"`
	servicejsonkeys.APIKeyPermissions `yaml:",inline"`
}
