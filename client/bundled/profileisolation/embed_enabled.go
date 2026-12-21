//go:build embed_profile_isolation

package profileisolation

import _ "embed"

//go:embed ProfileIsolationPatcher.dll
var embeddedDLL []byte
