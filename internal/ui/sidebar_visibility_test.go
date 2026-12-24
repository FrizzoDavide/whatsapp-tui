package ui

import (
	"testing"

	"github.com/Srindot/whatsapp-tui/internal/config"
	"github.com/Srindot/whatsapp-tui/internal/messages"
)

func TestSidebarVisibility(t *testing.T) {
	saved := *config.Config.Ui
	defer func() { *config.Config.Ui = saved }()
	group := &messages.Conversation{JID: "1@g.us", Name: "Newsroom", LastMsgTime: 1}
	channel := &messages.Conversation{JID: "2@newsletter", Name: "News", LastMsgTime: 2, Unread: 2}
	archive := &messages.Conversation{JID: "3@newsletter", Name: "Old News", LastMsgTime: 3, IsArchived: true, Unread: 1}
	self := &messages.Conversation{JID: "4@s.whatsapp.net", Name: "Message yourself", LastMsgTime: 4}
	notes := &messages.Conversation{JID: listJID(1), Name: "News ideas", IsPinned: true}
	m := New(make(chan messages.Command, 10), nil, Options{})
	m.pconvs = []*messages.Conversation{notes}
	m.setChats([]*messages.Conversation{group, channel, archive, self})
	if len(m.visibleChats()) != 4 || !m.hasArchiveRow() {
		t.Fatal("default sidebar should include every category")
	}
	m.current = notes
	m.showChatInList(self)
	m.openSettings()
	m, _ = keys(t, selectSetting(t, m, "Channels in sidebar"), "l")
	if len(m.visibleChats()) != 3 || m.hasArchiveRow() || m.selectedChat() != self {
		t.Fatal("hiding channels should preserve personal entries and selection")
	}
	m, _ = keys(t, selectSetting(t, m, "Personal space in sidebar"), "l", "esc")
	if m.current != notes || m.selectedChat() != self || len(m.paletteCands()) != 5 {
		t.Fatal("sidebar settings changed the open chat, selection or palette")
	}
	if inbox, archived, unread := m.chatCounts(); inbox != 2 || archived != 0 || unread != 0 {
		t.Fatalf("counts: %d, %d, %d", inbox, archived, unread)
	}
	if _, ok := m.nextUnread(""); ok {
		t.Fatal("next unread found a hidden channel")
	}
	m.filter = "news"
	if got := m.visibleChats(); len(got) != 1 || got[0] != group {
		t.Fatal("filter should not reintroduce hidden entries, even from the archive")
	}
	m.filter = ""
	m.showChatInList(archive)
	if m.archive {
		t.Fatal("opening a hidden channel should not switch to an empty archive")
	}
	m.setSidebarVisibility(false, true)
	if len(m.visibleChats()) != 3 || !m.hasArchiveRow() {
		t.Fatal("channels should be restorable independently of personal space")
	}
}
