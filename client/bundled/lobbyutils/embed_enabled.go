//go:build embed_lobby_utils

package lobbyutils

import _ "embed"

//go:embed LobbyUtils.dll
var embeddedDLL []byte
