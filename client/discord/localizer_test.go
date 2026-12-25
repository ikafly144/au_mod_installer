package discord

import "testing"

type fakeDiscordLocalizer struct {
	gotKey string
}

func (f *fakeDiscordLocalizer) LocalizeKey(key, _ string, _ ...any) string {
	f.gotKey = key
	return "custom-invite"
}

func TestDiscordService_LocalizeKey(t *testing.T) {
	var ds DiscordService
	got := ds.localizeKey("discord.invite_message", "Join {{.Name}} in Mod of Us!\n\n{{.Link}}", map[string]any{
		"Name": "Bob",
		"Link": "https://example.invalid/r",
	})
	want := "Join Bob in Mod of Us!\n\nhttps://example.invalid/r"
	if got != want {
		t.Fatalf("fallback localizeKey = %q, want %q", got, want)
	}

	loc := &fakeDiscordLocalizer{}
	WithLocalizer(loc)(&ds)
	if got := ds.localizeKey("discord.invite_message", "fallback"); got != "custom-invite" {
		t.Fatalf("injected localizeKey = %q, want custom-invite", got)
	}
	if loc.gotKey != "discord.invite_message" {
		t.Fatalf("gotKey = %q, want discord.invite_message", loc.gotKey)
	}
}
