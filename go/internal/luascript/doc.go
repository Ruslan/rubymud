package luascript

import _ "embed"

// APIReference is API.md: the script API reference returned by mud_lua_help.
//
//go:embed API.md
var APIReference string
