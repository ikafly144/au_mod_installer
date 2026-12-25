package updater

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/client/core/ports"
	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

type stubVersionClient struct {
	rest.Client
	info *restcommon.VersionInfo
	err  error
}

func (s *stubVersionClient) GetVersionInfo() (*restcommon.VersionInfo, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.info, nil
}

func TestFindBranchVersion(t *testing.T) {
	info := &restcommon.VersionInfo{
		Branches: []restcommon.BranchInfo{
			{Name: "stable", Version: "v1.2.0"},
			{Name: "preview", Version: "v1.3.0-rc.1"},
			{Name: "dev", Version: "v1.4.0-alpha.1"},
		},
	}
	assert.Equal(t, "v1.2.0", FindBranchVersion(info, "stable"))
	assert.Equal(t, "v1.2.0", FindBranchVersion(info, "STABLE"))
	assert.Equal(t, "v1.3.0-rc.1", FindBranchVersion(info, "preview"))
	assert.Equal(t, "v1.4.0-alpha.1", FindBranchVersion(info, "dev"))
	assert.Equal(t, "", FindBranchVersion(info, "canary"))
	assert.Equal(t, "", FindBranchVersion(nil, "stable"))
}

func TestFormatBytes(t *testing.T) {
	assert.Equal(t, "500 B", FormatBytes(500))
	assert.Equal(t, "1.0 KB", FormatBytes(1024))
	assert.Equal(t, "1.5 MB", FormatBytes(1572864))
	assert.Equal(t, "10.0 MB", FormatBytes(10485760))
}

func TestCheckAvailableAndResolveLatestTag(t *testing.T) {
	client := &stubVersionClient{
		info: &restcommon.VersionInfo{
			Branches: []restcommon.BranchInfo{
				{Name: "stable", Version: "v1.2.0"},
				{Name: "preview", Version: "v1.3.0-rc.1"},
			},
		},
	}

	prefs := ports.NewMemoryPreferencesStore()
	svc := New(client, prefs, "v1.0.0", nil)
	tag, mandatory, err := svc.CheckAvailable()
	require.NoError(t, err)
	assert.Equal(t, "v1.2.0", tag)
	assert.True(t, mandatory)

	// Preview branch with stable newer than current is mandatory, while preview newer than stable is not if stable == current.
	prefs.SetString("core.update_branch", "preview")
	svcPreview := New(client, prefs, "v1.2.0", nil)
	tag, mandatory, err = svcPreview.CheckAvailable()
	require.NoError(t, err)
	assert.Equal(t, "v1.3.0-rc.1", tag)
	assert.False(t, mandatory)

	prefs.SetString("core.update_branch", "stable")
	assert.Equal(t, "v1.2.0", svc.ResolveLatestTag("v1.1.0"))
	assert.Equal(t, "v1.3.0", svc.ResolveLatestTag("v1.3.0"))
	assert.Equal(t, "v1.2.0", svc.ResolveLatestTag(""))

	offline := New(nil, prefs, "v1.0.0", nil)
	_, _, err = offline.CheckAvailable()
	assert.Error(t, err)
	assert.Equal(t, "v1.1.0", offline.ResolveLatestTag("v1.1.0"))
}

func TestResolveDeprecatedClientTag(t *testing.T) {
	t.Run("accepts newer tag", func(t *testing.T) {
		client := &stubVersionClient{
			info: &restcommon.VersionInfo{
				Branches: []restcommon.BranchInfo{{Name: "stable", Version: "v2.0.0"}},
			},
		}
		tag, err := New(client, nil, "v1.5.0", nil).ResolveDeprecatedClientTag()
		require.NoError(t, err)
		assert.Equal(t, "v2.0.0", tag)
	})

	t.Run("rejects same or older tag", func(t *testing.T) {
		client := &stubVersionClient{
			info: &restcommon.VersionInfo{
				Branches: []restcommon.BranchInfo{{Name: "stable", Version: "v1.5.0"}},
			},
		}
		for _, cur := range []string{"v1.5.0", "v1.6.0"} {
			tag, err := New(client, nil, cur, nil).ResolveDeprecatedClientTag()
			assert.Empty(t, tag, cur)
			assert.ErrorIs(t, err, ErrNoNewerVersionAvailable, cur)
		}
	})
}
