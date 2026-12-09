package config

import (
	_ "embed"

	"github.com/a-novel-kit/golib/config"
)

//go:embed permissions.config.yaml
var defaultPermissionsFile []byte

// PermissionsConfigDefault is the built-in permissions file: what each role grants its users, and what each
// purpose grants its API keys.
var PermissionsConfigDefault = config.MustUnmarshal[Permissions](
	unmarshalYAML, defaultPermissionsFile,
)
