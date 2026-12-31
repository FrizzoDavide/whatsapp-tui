package ui

import (
	"errors"
	"fmt"
	"sync"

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
	request *draftWrite
}

type draftWrite struct {
	jid, text string
	editor    *editorSession
	order     uint64
}

type draftSaved struct {
	write *draftWrite
	err   error
}

type draftSaver struct {
	order uint64
	mu    sync.Mutex
	saved map[string]draftSaved
}

func (s *draftSaver) save(store DraftStore, w *draftWrite) draftSaved {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := s.saved[w.jid]
	if last.write == w && last.err == nil {
		return last
	}
	if last.write != nil && last.write.order > w.order {
		done := draftSaved{write: w}
		if w.editor != nil {
			done.err = errors.New("a newer draft superseded this save")
		}
		return done
	}
	done := draftSaved{write: w}
	if store != nil && !isPersonal(w.jid) {
		done.err = store.SaveDraft(w.jid, w.text)
	} else if w.editor != nil {
		done.err = errors.New("draft storage is unavailable")
	}
	if done.err == nil && w.editor != nil {
		w.editor.remove()
	}
	s.saved[w.jid] = done
	return done
}

func (m *Model) stashDraft() tea.Cmd {
	if m.current == nil {
		return nil
	}
	text := m.compose.Value()
	if m.editing != nil {
		text = m.draft
	}
	return m.saveDraft(m.current.JID, text, nil)
}

func (m *Model) saveDraft(jid, text string, editor *editorSession) tea.Cmd {
	d := m.drafts[jid]
	w := d.request
	if editor != nil || d.text != text {
		m.draftSaver.order++
		w = &draftWrite{jid: jid, text: text, editor: editor, order: m.draftSaver.order}
		m.drafts[jid] = draft{text: text, request: w}
	}
	if w == nil {
		return nil
	}
	saver, store := m.draftSaver, m.draftStore
	return func() tea.Msg { return saver.save(store, w) }
}

func (m *Model) finishDraft(done draftSaved) {
	w := done.write
	if m.drafts[w.jid].request != w && (done.err == nil || w.editor == nil) {
		return
	}
	if done.err != nil {
		m.notice, m.noticeErr = done.err.Error(), true
		if w.editor != nil {
			m.notice = fmt.Sprintf("%s · draft save failed: %v", w.editor.path, done.err)
		}
		return
	}
	if w.text == "" {
		delete(m.drafts, w.jid)
	} else {
		m.drafts[w.jid] = draft{text: w.text}
	}
	if w.editor != nil {
		m.notice, m.noticeErr = "What you wrote is a draft in its chat", false
	}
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
