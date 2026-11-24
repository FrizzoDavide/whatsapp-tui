package ui

import (
	"context"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Srindot/whatsapp-tui/internal/messages"
)

// Deleter deletes messages and chats; *messages.SessionManager implements it.
type Deleter interface {
	DeleteForMe(ctx context.Context, m messages.Message) error
	DeleteForEveryone(ctx context.Context, m messages.Message) error
	DeleteChat(ctx context.Context, chat string) error
}

// confirmDelete asks before deleting (d, then d or enter).
type confirmDelete struct {
	msg  *messages.Message      // deleting a message
	msgs []messages.Message     // or several (a visual-mode range)
	chat *messages.Conversation // or a whole chat
}

type chatDeletedMsg struct {
	jid string
	err error
}

func (m *Model) askDeleteMessage(sel messages.Message) {
	if m.deleter == nil {
		m.notice, m.noticeErr = "deleting isn't available", true
		return
	}
	m.confirm = &confirmDelete{msg: &sel}
}

func (m *Model) askDeleteChat(c *messages.Conversation) {
	if c == nil {
		return
	}
	if m.deleter == nil {
		m.notice, m.noticeErr = "deleting isn't available", true
		return
	}
	m.confirm = &confirmDelete{chat: c}
}

// deleteForAll reports whether the confirm offers deleting for everyone: the
// messages are all yours and recent enough, and the chat isn't your own (where
// everyone is just you).
func (m Model) deleteForAll(c *confirmDelete) bool {
	if m.selfChat {
		return false
	}
	if len(c.msgs) > 0 {
		return allDeletableForEveryone(c.msgs)
	}
	return c.msg != nil && messages.CanDeleteForEveryone(*c.msg)
}

// handleConfirm answers the delete question. Like vim's dd, d again (or
// enter) deletes the usual way: for everyone when that's possible, for you
// otherwise. m deletes for you only, e for everyone.
func (m Model) handleConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	c, d := m.confirm, m.deleter
	m.confirm = nil
	key := msg.String()
	if c.chat != nil {
		if key != "enter" {
			m.notice, m.noticeErr = "Not deleted", false // any other key cancels
			return m, nil
		}
		jid := c.chat.JID
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			return chatDeletedMsg{jid: jid, err: d.DeleteChat(ctx, jid)}
		}
	}
	canAll := m.deleteForAll(c)
	var forAll bool
	switch {
	case key == "d" || key == "enter":
		forAll = canAll
	case key == "m":
	case key == "e" && canAll:
		forAll = true
	default:
		m.notice, m.noticeErr = "Not deleted", false // any other key cancels
		return m, nil
	}
	sel := c.msgs
	if c.msg != nil {
		sel = []messages.Message{*c.msg}
	}
	f, label := d.DeleteForMe, "Deleted for you"
	if forAll {
		f, label = d.DeleteForEveryone, "Deleted for everyone"
	}
	if len(sel) > 1 {
		label = fmt.Sprintf("Deleted %d messages for you", len(sel))
		if forAll {
			label = fmt.Sprintf("Deleted %d messages for everyone", len(sel))
		}
	}
	if len(c.msgs) > 0 && m.mode == modeVisual {
		m.exitVisual()
	}
	return m, m.action(label, func(ctx context.Context) (string, error) {
		for _, x := range sel {
			if err := f(ctx, x); err != nil {
				return "", err
			}
		}
		return "", nil
	})
}

func (m Model) applyChatDeleted(r chatDeletedMsg) (tea.Model, tea.Cmd) {
	if r.err != nil {
		m.notice, m.noticeErr = r.err.Error(), true
		return m, nil
	}
	if m.current != nil && m.current.JID == r.jid {
		m.back()
		m.current, m.msgs = nil, nil
	}
	m.notice, m.noticeErr = "Chat deleted", false
	return m, nil
}

// renderConfirm is the question on the command line.
func (m Model) renderConfirm() string {
	c := m.confirm
	if c.chat != nil {
		return styleErr.Render(fmt.Sprintf("Delete chat “%s” and its messages on all your devices?", chatName(c.chat))) +
			styleDim.Render("  enter delete · esc cancel")
	}
	what := "this message"
	if len(c.msgs) > 0 {
		what = fmt.Sprintf("these %d messages", len(c.msgs))
	}
	if m.deleteForAll(c) {
		return styleErr.Render("Delete "+what+" for everyone?") + styleDim.Render("  d delete · m only for you · esc cancel")
	}
	return styleErr.Render("Delete "+what+" for you?") + styleDim.Render("  d delete · esc cancel")
}

// allDeletableForEveryone reports whether every message can still be
// deleted for everyone.
func allDeletableForEveryone(msgs []messages.Message) bool {
	for _, x := range msgs {
		if !messages.CanDeleteForEveryone(x) {
			return false
		}
	}
	return len(msgs) > 0
}
