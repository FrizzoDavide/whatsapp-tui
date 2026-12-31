package ui

import (
	"errors"

	tea "github.com/charmbracelet/bubbletea"
)

// DraftStore keeps what you were writing in each chat, across restarts;
// *messages.SessionManager implements it.
type DraftStore interface {
	SaveDraft(jid, text string) error
	Drafts() map[string]string
}

type draft struct {
	text    string
	pending bool
	editor  *editorSession
}

// stashDraft keeps what's being written in the open chat when leaving it
// or when the window goes to the background.
func (m *Model) stashDraft() tea.Cmd {
	if err := m.saveOpenDraft(); err != nil {
		return func() tea.Msg { return actionDoneMsg{err: err} }
	}
	return nil
}

func (m *Model) saveOpenDraft() error {
	if m.current == nil {
		return nil
	}
	text := m.compose.Value()
	if m.editing != nil {
		text = m.draft
	}
	return m.saveDraft(m.current.JID, text, nil)
}

func (m *Model) saveDraft(jid, text string, editor *editorSession) error {
	d := m.drafts[jid]
	if editor == nil && d.text == text {
		if !d.pending {
			return nil
		}
		editor = d.editor
	}
	d = draft{text: text, editor: editor}
	var err error
	if m.draftStore != nil && !isPersonal(jid) {
		err = m.draftStore.SaveDraft(jid, text)
	} else if editor != nil {
		err = errors.New("draft storage is unavailable")
	}
	if err != nil {
		d.pending = true
		m.drafts[jid] = d
		return err
	}
	if editor != nil {
		editor.remove()
	}
	if text == "" {
		delete(m.drafts, jid)
	} else {
		m.drafts[jid] = draft{text: text}
	}
	return nil
}

// restoreDraft puts back what was being written in the chat just opened.
func (m *Model) restoreDraft() {
	if m.current == nil {
		return
	}
	m.compose.SetValue(m.drafts[m.current.JID].text)
	m.compose.CursorEnd()
	m.fitCompose()
}

// listDraft is the draft shown for a chat in the list: not for the open
// chat (it's in the input box).
func (m Model) listDraft(jid string) string {
	if m.screen == screenChat && m.current != nil && m.current.JID == jid {
		return ""
	}
	return m.drafts[jid].text
}
