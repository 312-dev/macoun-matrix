package connector

import (
	"testing"
	"time"

	"maunium.net/go/mautrix/event"
)

func TestCaps_NotNil(t *testing.T) {
	if caps == nil {
		t.Fatal("caps should not be nil")
	}
	if capsDM == nil {
		t.Fatal("capsDM should not be nil")
	}
	if generalCaps == nil {
		t.Fatal("generalCaps should not be nil")
	}
}

func TestCaps_ID(t *testing.T) {
	if caps.ID == "" {
		t.Error("caps.ID should not be empty")
	}
	if capsDM.ID == "" {
		t.Error("capsDM.ID should not be empty")
	}
	if caps.ID == capsDM.ID {
		t.Error("caps.ID and capsDM.ID should differ")
	}
}

func TestCaps_Features(t *testing.T) {
	if caps.Reply != event.CapLevelFullySupported {
		t.Errorf("caps.Reply = %v, want FullySupported", caps.Reply)
	}
	if caps.Edit != event.CapLevelFullySupported {
		t.Errorf("caps.Edit = %v, want FullySupported", caps.Edit)
	}
	if caps.Delete != event.CapLevelFullySupported {
		t.Errorf("caps.Delete = %v, want FullySupported", caps.Delete)
	}
	if caps.Reaction != event.CapLevelFullySupported {
		t.Errorf("caps.Reaction = %v, want FullySupported", caps.Reaction)
	}
	if caps.ReactionCount != 1 {
		t.Errorf("caps.ReactionCount = %d, want 1", caps.ReactionCount)
	}
	if !caps.ReadReceipts {
		t.Error("caps.ReadReceipts should be true")
	}
	if !caps.TypingNotifications {
		t.Error("caps.TypingNotifications should be true")
	}
	if !caps.DeleteChat {
		t.Error("caps.DeleteChat should be true")
	}
}

func TestCaps_FileTypes(t *testing.T) {
	for _, msgType := range []event.CapabilityMsgType{event.MsgImage, event.MsgVideo, event.MsgAudio, event.MsgFile, event.CapMsgGIF, event.CapMsgVoice} {
		if _, ok := caps.File[msgType]; !ok {
			t.Errorf("caps.File missing %v", msgType)
		}
	}
}

// The formats parse_html_to_parts (lib.rs) turns into iMessage text attributes,
// plus the mention pills macoun_outbound_html.go rewrites into <mention>.
func TestCaps_Formatting(t *testing.T) {
	for _, f := range []event.FormattingFeature{event.FmtBold, event.FmtItalic, event.FmtUnderline, event.FmtStrikethrough, event.FmtUserLink} {
		for name, c := range map[string]*event.RoomFeatures{"caps": caps, "capsDM": capsDM} {
			if c.Formatting[f] != event.CapLevelFullySupported {
				t.Errorf("%s.Formatting[%s] = %v, want FullySupported", name, f, c.Formatting[f])
			}
		}
	}
}

// Apple's limits: edit up to five times within 15 minutes, unsend within
// 2 minutes ("Unsend or edit messages on iPhone", support.apple.com).
func TestCaps_EditDeleteWindows(t *testing.T) {
	for name, c := range map[string]*event.RoomFeatures{"caps": caps, "capsDM": capsDM} {
		if c.EditMaxCount != 5 {
			t.Errorf("%s.EditMaxCount = %d, want 5", name, c.EditMaxCount)
		}
		if c.EditMaxAge == nil || c.EditMaxAge.Duration != 15*time.Minute {
			t.Errorf("%s.EditMaxAge = %v, want 15m", name, c.EditMaxAge)
		}
		if c.DeleteMaxAge == nil || c.DeleteMaxAge.Duration != 2*time.Minute {
			t.Errorf("%s.DeleteMaxAge = %v, want 2m", name, c.DeleteMaxAge)
		}
	}
}

// Changing caps without a new ID leaves every existing room on the old event:
// bridgev2 re-sends only when the ID differs from the stored one.
func TestCaps_IDTracksContent(t *testing.T) {
	if caps.ID != "fi.mau.imessage.capabilities.2026_12" {
		t.Errorf("caps.ID = %q; bump it (and GetBridgeInfoVersion) with any caps change", caps.ID)
	}
	if _, capVer := (&IMConnector{}).GetBridgeInfoVersion(); capVer != 4 {
		t.Errorf("capabilities version = %d, want 4", capVer)
	}
}

func TestCapsDM_NoGroupFeatures(t *testing.T) {
	// DM caps should not have room state or invite/kick.
	if _, ok := capsDM.State[event.StateRoomName.Type]; ok {
		t.Error("capsDM should not have StateRoomName")
	}
	if _, ok := capsDM.State[event.StateRoomAvatar.Type]; ok {
		t.Error("capsDM should not have StateRoomAvatar")
	}
	if _, ok := capsDM.MemberActions[event.MemberActionInvite]; ok {
		t.Error("capsDM should not have MemberActionInvite")
	}
	if _, ok := capsDM.MemberActions[event.MemberActionKick]; ok {
		t.Error("capsDM should not have MemberActionKick")
	}
}

// TestCaps_GroupFeatures: group rooms advertise what macoun_groups.go handles.
func TestCaps_GroupFeatures(t *testing.T) {
	for _, state := range []string{event.StateRoomName.Type, event.StateRoomAvatar.Type} {
		if f, ok := caps.State[state]; !ok || f.Level != event.CapLevelFullySupported {
			t.Errorf("caps should fully support %s", state)
		}
	}
	for _, action := range []event.MemberAction{event.MemberActionInvite, event.MemberActionKick, event.MemberActionLeave} {
		if _, ok := caps.MemberActions[action]; !ok {
			t.Errorf("caps should have member action %s", action)
		}
	}
	if _, ok := caps.MemberActions[event.MemberActionBan]; ok {
		t.Error("caps should not offer ban: iMessage has no equivalent")
	}
	group, ok := generalCaps.Provisioning.GroupCreation[groupCreateType]
	if !ok || !group.Participants.Allowed || group.Participants.MinLength != groupMinOthers || !group.Name.Allowed {
		t.Errorf("provisioning should offer iMessage group creation, got %+v", generalCaps.Provisioning.GroupCreation)
	}
}

func TestCapsDM_HasNoLeave(t *testing.T) {
	if _, ok := capsDM.MemberActions[event.MemberActionLeave]; ok {
		t.Error("capsDM should not have MemberActionLeave")
	}
}

func TestGeneralCaps(t *testing.T) {
	if generalCaps.DisappearingMessages {
		t.Error("DisappearingMessages should be false")
	}
	if !generalCaps.AggressiveUpdateInfo {
		t.Error("AggressiveUpdateInfo should be true")
	}
}

func TestIMConnector_GetCapabilities(t *testing.T) {
	c := &IMConnector{}
	got := c.GetCapabilities()
	if got != generalCaps {
		t.Error("GetCapabilities should return generalCaps")
	}
}

func TestIMessageMaxFileSize(t *testing.T) {
	expected := 2000 * 1024 * 1024
	if iMessageMaxFileSize != expected {
		t.Errorf("iMessageMaxFileSize = %d, want %d", iMessageMaxFileSize, expected)
	}
}
