package rest

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"os"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

func NewFileClient(file string) (*FileClient, error) {
	return &FileClient{
		file: file,
	}, nil
}

type FileClient struct {
	file         string
	modStore     map[string]modmgr.Mod
	versionStore map[string]map[string][]modmgr.ModVersion
}

func (f *FileClient) LoadData() error {
	source, err := os.Open(f.file)
	if err != nil {
		return err
	}
	defer source.Close()

	type fileMod struct {
		modmgr.Mod
		Versions []modmgr.ModVersion `json:"versions"`
	}
	var fileMods []fileMod
	if err = json.UnmarshalRead(source, &fileMods); err != nil {
		return err
	}
	f.modStore = make(map[string]modmgr.Mod)
	f.versionStore = make(map[string]map[string][]modmgr.ModVersion)
	for _, m := range fileMods {
		f.modStore[m.ID] = m.Mod
		if _, ok := f.versionStore[m.ID]; !ok {
			f.versionStore[m.ID] = make(map[string][]modmgr.ModVersion)
		}
		f.versionStore[m.ID]["all"] = m.Versions
		for _, v := range m.Versions {
			f.versionStore[m.ID][v.VersionID] = []modmgr.ModVersion{v}
		}
	}

	slog.Info("mods loaded from file", "file", f.file, "count", len(f.modStore))

	return nil
}

var _ Client = (*FileClient)(nil)

func (f *FileClient) ServerBaseURL() string {
	return ""
}

func (f *FileClient) EnsureAccount(context.Context) (string, error) {
	return "", nil
}

func (f *FileClient) AccountID() string {
	return ""
}

func (f *FileClient) GetAuthMe(context.Context) (*rest.AuthMeResponse, error) {
	return nil, fmt.Errorf("local mode: auth not available")
}

func (f *FileClient) IssueDiscordProvisionalToken(context.Context) (*rest.AuthDiscordProvisionalTokenResponse, error) {
	return nil, ErrDiscordNotConfigured
}

func (f *FileClient) ExchangeDiscordCode(context.Context, rest.AuthDiscordTokenRequest) (*rest.AuthDiscordTokenResponse, error) {
	return nil, ErrDiscordNotConfigured
}

func (f *FileClient) RefreshDiscordToken(context.Context, string) (*rest.AuthDiscordTokenResponse, error) {
	return nil, ErrDiscordNotConfigured
}

func (f *FileClient) RevokeDiscordToken(context.Context, string) error {
	return ErrDiscordNotConfigured
}

func (f *FileClient) GetFlags(context.Context, string) (*rest.FlagsResponse, string, bool, error) {
	return nil, "", false, fmt.Errorf("local mode: flags not available")
}

func (f *FileClient) GetHealthStatus() (*rest.HealthStatus, error) {
	return &rest.HealthStatus{
		Status: "OK",
	}, nil
}

func (f *FileClient) GetVersionInfo() (*rest.VersionInfo, error) {
	return nil, fmt.Errorf("local mode: version info not available")
}

func (f *FileClient) GetModIDs(limit int, after string, before string) ([]string, error) {
	var modIDs []string
	for _, m := range f.modStore {
		modIDs = append(modIDs, m.ID)
	}
	return modIDs, nil
}

func (f *FileClient) GetMod(modID string) (*modmgr.Mod, error) {
	m, ok := f.modStore[modID]
	if !ok {
		return nil, nil
	}
	return &m, nil
}

func (f *FileClient) GetModVersionIDs(modID string, limit int, after string) ([]string, error) {
	versionsMap, ok := f.versionStore[modID]
	if !ok {
		return nil, nil
	}
	var versionIDs []string
	for _, v := range versionsMap["all"] {
		versionIDs = append(versionIDs, v.VersionID)
	}
	return versionIDs, nil
}

func (f *FileClient) GetModVersion(modID string, versionID string) (*modmgr.ModVersion, error) {
	versionsMap, ok := f.versionStore[modID]
	if !ok {
		return nil, nil
	}
	versions, ok := versionsMap[versionID]
	if !ok || len(versions) == 0 {
		return nil, nil
	}
	return &versions[0], nil
}

func (f *FileClient) GetLatestModVersion(modID string) (*modmgr.ModVersion, error) {
	mod, ok := f.modStore[modID]
	if !ok || mod.LatestVersionID == "" {
		return nil, nil
	}
	return f.GetModVersion(modID, mod.LatestVersionID)
}

func (f *FileClient) CheckForUpdates(installedVersions map[string]string) (map[string]*modmgr.ModVersion, error) {
	updates := make(map[string]*modmgr.ModVersion)
	for modID, currentVersion := range installedVersions {
		latest, err := f.GetLatestModVersion(modID)
		if err != nil {
			continue
		}
		if latest != nil && latest.VersionID != currentVersion {
			updates[modID] = latest
		}
	}
	return updates, nil
}

func (f *FileClient) GetModThumbnail(modID string) ([]byte, error) {
	return nil, fmt.Errorf("not implemented")
}

func (f *FileClient) CreateOrJoinRoom(context.Context, rest.RoomCreateRequest) (*rest.RoomSnapshotResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) GetRoom(context.Context, string) (*rest.RoomSnapshotResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) CloseRoom(context.Context, string) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) JoinRoom(context.Context, string, rest.RoomJoinRequest) (*rest.RoomSnapshotResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) HeartbeatRoom(context.Context, string, rest.RoomHeartbeatRequest) (*rest.RoomSnapshotResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) LeaveRoom(context.Context, string) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) TransferRoomHost(context.Context, string, string) (*rest.RoomSnapshotResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) KickRoomMember(context.Context, string, string) (*rest.RoomSnapshotResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) UpdateRoomVoice(context.Context, string, rest.RoomVoiceUpdateRequest) (*rest.RoomSnapshotResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) PutRoomShare(context.Context, string, []byte, string, bool, *rest.RoomInfo) (*rest.RoomShareResponse, error) {
	return nil, fmt.Errorf("local mode: share game not available")
}

func (f *FileClient) DeleteRoomShare(context.Context, string) error {
	return fmt.Errorf("local mode: delete shared game not available")
}

func (f *FileClient) CreateRoomJoinLink(context.Context, string) (*rest.RoomJoinLinkResponse, error) {
	return nil, fmt.Errorf("local mode: create room join link not available")
}

func (f *FileClient) RevokeRoomJoinLink(context.Context, string) error {
	return fmt.Errorf("local mode: revoke room join link not available")
}

func (f *FileClient) GetRoomJoinDownload(context.Context, string) (*rest.RoomJoinDownloadResponse, error) {
	return nil, fmt.Errorf("local mode: join game download not available")
}

func (f *FileClient) SubscribeRoomEvents(context.Context, string, func(rest.RoomSnapshotResponse), func(rest.RoomEvent)) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) GetMyProfile(context.Context) (*rest.UserProfileView, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) UpdateMyProfile(context.Context, rest.UpdateProfileRequest) (*rest.UserProfileView, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) RotateFriendCode(context.Context) (*rest.RotateFriendCodeResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) UpdateMyPresence(context.Context, rest.UpdatePresenceRequest) (*rest.PresenceState, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) ListRecentPlayers(context.Context) (*rest.RecentPlayersResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) ListFriends(context.Context) (*rest.FriendsListResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) RemoveFriend(context.Context, string) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) ListFriendRequests(context.Context) (*rest.FriendRequestsListResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) SendFriendRequest(context.Context, rest.CreateFriendRequest) (*rest.FriendRequestView, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) AcceptFriendRequest(context.Context, string) (*rest.FriendView, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) DeclineFriendRequest(context.Context, string) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) CancelFriendRequest(context.Context, string) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) ListBlocks(context.Context) (*rest.BlocksListResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) AddBlock(context.Context, string) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) RemoveBlock(context.Context, string) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) SendRoomInvite(context.Context, string, string) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) SendRoomJoinRequest(context.Context, string) (*rest.RoomJoinRequestResponse, error) {
	return nil, ErrRoomVoiceUnavailable
}

func (f *FileClient) ReplyRoomJoinRequest(context.Context, string, string, bool) error {
	return ErrRoomVoiceUnavailable
}

func (f *FileClient) SubscribeUserEvents(context.Context, func(rest.UserEvent)) error {
	return ErrRoomVoiceUnavailable
}
