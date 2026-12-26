package friends

import (
	"slices"
	"strconv"
	"strings"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

// ParseDiscordUserID parses a Discord snowflake string, returning 0 on empty or invalid input.
func ParseDiscordUserID(raw string) uint64 {
	v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func isNativeActiveStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case commonrest.PresenceStatusInGame, commonrest.PresenceStatusInLobby, commonrest.PresenceStatusInMenu, commonrest.PresenceStatusOnline:
		return true
	default:
		return false
	}
}

func friendSortRank(f UnifiedFriend) int {
	switch {
	case f.InSameSession:
		return 0
	case f.CanJoin:
		return 1
	case f.PlayingModOfUs:
		return 2
	case f.PresenceStatus == commonrest.PresenceStatusInGame,
		f.PresenceStatus == commonrest.PresenceStatusInLobby,
		f.PresenceStatus == commonrest.PresenceStatusInMenu:
		return 2
	case f.PresenceStatus == commonrest.PresenceStatusOnline,
		f.PresenceStatus == "idle",
		f.PresenceStatus == "dnd":
		return 3
	default:
		return 4
	}
}

// MergeFriends merges native Mod of Us friends with Discord Social SDK friends,
// deduplicating by verified Discord user ID, filtering blocked users, prioritizing
// Mod of Us routing/state, and sorting deterministically for display.
func MergeFriends(
	native []commonrest.FriendView,
	discordFriends []DiscordFriendInput,
	blocks []commonrest.BlockedUserView,
	discordBlockedIDs []uint64,
) []UnifiedFriend {
	blockedAccounts := make(map[string]struct{}, len(blocks))
	blockedDiscord := make(map[uint64]struct{}, len(blocks)+len(discordBlockedIDs))
	for _, b := range blocks {
		if b.AccountID != "" {
			blockedAccounts[b.AccountID] = struct{}{}
		}
		if did := ParseDiscordUserID(b.DiscordUserID); did != 0 {
			blockedDiscord[did] = struct{}{}
		}
	}
	for _, did := range discordBlockedIDs {
		if did != 0 {
			blockedDiscord[did] = struct{}{}
		}
	}

	out := make([]UnifiedFriend, 0, len(native)+len(discordFriends))
	discordToIndex := make(map[uint64]int, len(native))

	for _, nf := range native {
		if nf.AccountID == "" {
			continue
		}
		if _, blocked := blockedAccounts[nf.AccountID]; blocked {
			continue
		}
		did := ParseDiscordUserID(nf.DiscordUserID)
		if did != 0 {
			if _, blocked := blockedDiscord[did]; blocked {
				continue
			}
		}

		uf := UnifiedFriend{
			Key:            "m:" + nf.AccountID,
			Source:         SourceModOfUs,
			ActionRoute:    RouteNative,
			AccountID:      nf.AccountID,
			DiscordUserID:  did,
			DisplayName:    strings.TrimSpace(nf.DisplayName),
			AvatarPreset:   nf.AvatarPreset,
			PresenceStatus: commonrest.PresenceStatusOffline,
			FriendsSince:   nf.FriendsSince,
		}
		if nf.Presence != nil {
			if s := strings.TrimSpace(nf.Presence.Status); s != "" {
				uf.PresenceStatus = s
			}
			uf.RoomID = nf.Presence.RoomID
			uf.RoomPrivacy = nf.Presence.RoomPrivacy
			uf.PlayerCount = nf.Presence.PlayerCount
			uf.MaxPlayers = nf.Presence.MaxPlayers
			uf.CanJoin = nf.Presence.Joinable && nf.Presence.RoomID != ""
			switch uf.PresenceStatus {
			case commonrest.PresenceStatusInGame, commonrest.PresenceStatusInLobby, commonrest.PresenceStatusInMenu:
				uf.PlayingModOfUs = true
			}
			if prof := strings.TrimSpace(nf.Presence.ProfileName); prof != "" {
				uf.ActivityDetails = prof
			}
		}

		idx := len(out)
		out = append(out, uf)
		if did != 0 {
			discordToIndex[did] = idx
		}
	}

	for _, df := range discordFriends {
		if df.UserID == 0 {
			continue
		}
		if _, blocked := blockedDiscord[df.UserID]; blocked {
			continue
		}
		if idx, exists := discordToIndex[df.UserID]; exists {
			uf := &out[idx]
			uf.Source = SourceBoth
			uf.ActionRoute = RouteNative
			uf.Username = df.Username
			uf.AvatarURL = df.AvatarURL
			uf.IsDiscordFriend = df.IsDiscordFriend
			if uf.DisplayName == "" {
				uf.DisplayName = strings.TrimSpace(df.DisplayName)
			}
			uf.InSameSession = uf.InSameSession || df.InSameSession
			uf.CanJoin = uf.CanJoin || df.CanJoin
			uf.PlayingModOfUs = uf.PlayingModOfUs || df.PlayingModOfUs
			if uf.ActivityDetails == "" && df.ActivityDetails != "" {
				uf.ActivityDetails = df.ActivityDetails
			}
			if !isNativeActiveStatus(uf.PresenceStatus) && df.Status != "" {
				uf.PresenceStatus = df.Status
			}
			continue
		}

		status := strings.TrimSpace(df.Status)
		if status == "" {
			status = commonrest.PresenceStatusOffline
		}
		out = append(out, UnifiedFriend{
			Key:             "d:" + strconv.FormatUint(df.UserID, 10),
			Source:          SourceDiscord,
			ActionRoute:     RouteDiscord,
			DiscordUserID:   df.UserID,
			DisplayName:     strings.TrimSpace(df.DisplayName),
			Username:        df.Username,
			AvatarURL:       df.AvatarURL,
			PresenceStatus:  status,
			ActivityDetails: df.ActivityDetails,
			PlayingModOfUs:  df.PlayingModOfUs,
			CanJoin:         df.CanJoin,
			InSameSession:   df.InSameSession,
			IsDiscordFriend: df.IsDiscordFriend,
		})
	}

	slices.SortFunc(out, func(a, b UnifiedFriend) int {
		if ra, rb := friendSortRank(a), friendSortRank(b); ra != rb {
			return ra - rb
		}
		if cmp := strings.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out
}

// MergeRequests merges native and Discord incoming/outgoing friend requests,
// filtering blocked users and sorting deterministically (newest first).
func MergeRequests(
	nativeIncoming []commonrest.FriendRequestView,
	nativeOutgoing []commonrest.FriendRequestView,
	discordIncoming []DiscordFriendInput,
	discordOutgoing []DiscordFriendInput,
	blocks []commonrest.BlockedUserView,
	discordBlockedIDs []uint64,
) (incoming []UnifiedRequest, outgoing []UnifiedRequest) {
	blockedAccounts := make(map[string]struct{}, len(blocks))
	blockedDiscord := make(map[uint64]struct{}, len(blocks)+len(discordBlockedIDs))
	for _, b := range blocks {
		if b.AccountID != "" {
			blockedAccounts[b.AccountID] = struct{}{}
		}
		if did := ParseDiscordUserID(b.DiscordUserID); did != 0 {
			blockedDiscord[did] = struct{}{}
		}
	}
	for _, did := range discordBlockedIDs {
		if did != 0 {
			blockedDiscord[did] = struct{}{}
		}
	}

	buildList := func(direction string, native []commonrest.FriendRequestView, disc []DiscordFriendInput) []UnifiedRequest {
		res := make([]UnifiedRequest, 0, len(native)+len(disc))
		for _, nr := range native {
			otherID := nr.FromAccountID
			if direction == "outgoing" {
				otherID = nr.ToAccountID
			}
			if _, blocked := blockedAccounts[otherID]; blocked {
				continue
			}
			res = append(res, UnifiedRequest{
				Key:          "m:" + nr.ID,
				Source:       SourceModOfUs,
				Direction:    direction,
				RequestID:    nr.ID,
				AccountID:    otherID,
				DisplayName:  strings.TrimSpace(nr.DisplayName),
				AvatarPreset: nr.AvatarPreset,
				CreatedAt:    nr.CreatedAt,
			})
		}
		for _, dr := range disc {
			if dr.UserID == 0 {
				continue
			}
			if _, blocked := blockedDiscord[dr.UserID]; blocked {
				continue
			}
			res = append(res, UnifiedRequest{
				Key:           "d:" + strconv.FormatUint(dr.UserID, 10),
				Source:        SourceDiscord,
				Direction:     direction,
				DiscordUserID: dr.UserID,
				DisplayName:   strings.TrimSpace(dr.DisplayName),
				Username:      dr.Username,
				AvatarURL:     dr.AvatarURL,
				IsSpam:        dr.IsSpam,
			})
		}
		slices.SortFunc(res, func(a, b UnifiedRequest) int {
			if !a.CreatedAt.Equal(b.CreatedAt) {
				if a.CreatedAt.After(b.CreatedAt) {
					return -1
				}
				return 1
			}
			if cmp := strings.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)); cmp != 0 {
				return cmp
			}
			return strings.Compare(a.Key, b.Key)
		})
		return res
	}

	return buildList("incoming", nativeIncoming, discordIncoming), buildList("outgoing", nativeOutgoing, discordOutgoing)
}
