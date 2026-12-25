package rest

import (
	"encoding/json/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
)

func TestAdminUpdateRequests_PreserveExplicitEmptyValues(t *testing.T) {
	emptyStr := ""
	modRaw, err := json.Marshal(AdminUpdateModRequest{
		Description:  &emptyStr,
		ThumbnailURI: &emptyStr,
		SourceRepo:   &emptyStr,
	})
	require.NoError(t, err)
	assert.Contains(t, string(modRaw), `"description":""`)
	assert.Contains(t, string(modRaw), `"thumbnail_uri":""`)
	assert.Contains(t, string(modRaw), `"source_repo":""`)
	assert.NotContains(t, string(modRaw), `"name"`)

	emptyDeps := []restmodel.ModVersionDependency{}
	emptyFeatures := map[string]any{}
	verRaw, err := json.Marshal(AdminUpdateModVersionRequest{
		Dependencies: &emptyDeps,
		Features:     &emptyFeatures,
	})
	require.NoError(t, err)
	assert.Contains(t, string(verRaw), `"dependencies":[]`)
	assert.Contains(t, string(verRaw), `"features":{}`)
}
