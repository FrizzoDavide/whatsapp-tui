package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Srindot/whatsapp-tui/internal/messages"
	"github.com/Srindot/whatsapp-tui/internal/personal"
)

// ctrl+g opens what's in the input box in your editor ($VISUAL, $EDITOR or
// nvim). Saving and quitting puts the text back in the box, where enter
// sends it; quitting without saving changes nothing.

// editorSession is the text being written in the editor.
type editorSession struct {
	jid       string // the chat (or list) it's for
	dir, path string
	content   string    // the file as the editor got it
	modTime   time.Time // and when it was written
	noDraft   bool      // an edit, or an item of yours: a draft can't keep it
	undo      func(*Model)
}

type editorDoneMsg struct{ err error }

// editorCommand is your editor, opening path. The setting may have
// arguments ("code --wait") and quotes, so the shell reads it, like git does.
func editorCommand(path string) (cmd *exec.Cmd, save func(), err error) {
	editor := os.Getenv("VISUAL")
	if strings.TrimSpace(editor) == "" {
		editor = os.Getenv("EDITOR")
	}
	if strings.TrimSpace(editor) == "" {
		if _, err := exec.LookPath("nvim"); err != nil {
			return nil, nil, errors.New("nvim not found; install it or set $EDITOR")
		}
		editor = "nvim"
	}
	args := []string{path}
	if name := strings.Fields(editor)[0]; filepath.Base(name) == "nvim" {
		// lets us ask it to save when the app is stopped
		sock := filepath.Join(filepath.Dir(path), "nvim.sock")
		if len(sock) < maxSocketPath {
			args = []string{"--listen", sock, path}
			save = func() { saveNvim(name, sock, path) }
		}
	}
	return exec.Command("sh", append([]string{"-c", "exec " + editor + ` "$@"`, "editor"}, args...)...), save, nil
}

// maxSocketPath is a safe limit for a unix socket's path (104 on macOS).
const maxSocketPath = 100

// saveNvim has a running nvim write the text's buffer to its file: ended by
// a signal, it would lose what wasn't saved. Best effort.
func saveNvim(nvim, sock, path string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	q := "'" + strings.ReplaceAll(path, "'", "''") + "'"
	_ = exec.CommandContext(ctx, nvim, "--server", sock, "--remote-expr",
		fmt.Sprintf("bufloaded(%s) ? writefile(getbufline(%s, 1, '$'), %s) : -1", q, q, q)).Run()
}

// openEditor opens the input box's text in your editor. From normal mode it
// does what i does first (e, on a note page).
func (m Model) openEditor() (tea.Model, tea.Cmd) {
	if m.current == nil || m.outside {
		return m, nil
	}
	if m.runProgram == nil {
		m.notice, m.noticeErr = "opening an editor isn't available", true
		return m, nil
	}
	s := &editorSession{jid: m.current.JID, noDraft: m.editing != nil || m.inPersonal(), undo: func(*Model) {}}
	if m.inPersonal() && m.mode != modeInsert && m.pv.page != nil {
		before := m.compose.Value()
		next, _ := m.editPage(*m.pv.page)
		m = next.(Model)
		s.undo = func(m *Model) {
			m.pv.editID, m.pv.editPage = 0, false
			m.mode = modeNormal
			m.compose.Blur()
			m.compose.SetValue(before)
			m.compose.Placeholder = m.personalPlaceholder()
			m.fitCompose()
		}
	}
	name := "message.txt"
	if m.inPersonal() {
		name = "item.txt"
		if m.pv.editPage || (m.pv.listID != 0 && m.pv.list.Kind == personal.KindNotes) {
			name = "page.md"
		}
	}
	err := s.create(name, m.compose.Value())
	var cmd *exec.Cmd
	var save func()
	if err == nil {
		cmd, save, err = editorCommand(s.path)
	}
	if err != nil {
		s.remove()
		s.undo(&m)
		m.notice, m.noticeErr = err.Error(), true
		return m, nil
	}
	m.ed = s
	m.selectAll, m.mention, m.notice = false, nil, ""
	run := m.runOutside(cmd, save, func(err error) tea.Msg { return editorDoneMsg{err} })
	return m, tea.Batch(run, m.loadMembers(true))
}

// create writes the text to a file only you can read. Like any text file it
// ends with a newline, which read takes off again.
func (s *editorSession) create(name, text string) error {
	dir, err := os.MkdirTemp("", "whatsapp-tui-edit-")
	if err != nil {
		return err
	}
	s.dir, s.path = dir, filepath.Join(dir, name)
	if text != "" {
		s.content = text + "\n"
	}
	if err := os.WriteFile(s.path, []byte(s.content), 0o600); err != nil {
		return err
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.modTime = info.ModTime()
	return nil
}

// read returns the text, and whether the editor saved it (perhaps
// unchanged).
func (s *editorSession) read() (text string, saved bool, err error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return "", false, err
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return "", false, err
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	return strings.TrimSuffix(content, "\n"), string(data) != s.content || !info.ModTime().Equal(s.modTime), nil
}

func (s *editorSession) changed(text string) bool {
	return text != strings.TrimSuffix(s.content, "\n")
}

func (s *editorSession) remove() {
	if s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
}

// applyEditor handles the editor closing.
func (m Model) applyEditor(msg editorDoneMsg) (tea.Model, tea.Cmd) {
	s := m.ed
	if s == nil || errors.Is(msg.err, ErrStopping) {
		return m, nil // stopping: Close keeps the text
	}
	m.ed = nil
	m.img.reset() // the editor drew over the screen
	m.refreshMessages(false)
	text, saved, err := s.read()
	var exit *exec.ExitError
	if errors.As(msg.err, &exit) && !exit.Exited() {
		// it crashed or was killed: what it saved still counts
		saved = saved && s.changed(text)
		m.notice, m.noticeErr = "the editor stopped unexpectedly ("+exit.Error()+")", true
	} else if msg.err != nil {
		switch {
		case exit == nil, exit.ExitCode() == 126, exit.ExitCode() == 127: // the shell's codes
			m.notice, m.noticeErr = "can't open the editor (check $VISUAL and $EDITOR): "+msg.err.Error(), true
		case saved && s.changed(text): // else it's just :cq
			m.notice, m.noticeErr = "the editor gave an error, so the box stays as it was ("+msg.err.Error()+")", true
		}
		saved = false
	}
	if err != nil {
		m.notice, m.noticeErr = "editor: "+err.Error(), true
	}
	if m.current == nil || m.current.JID != s.jid {
		if !saved || !s.changed(text) {
			s.remove()
			return m, nil
		}
		return m.keepForLater(s, text)
	}
	s.remove()
	if !saved {
		s.undo(&m)
		return m, nil
	}
	m.takeText(text)
	return m, m.compose.Focus()
}

// takeText puts the editor's text in the input box.
func (m *Model) takeText(text string) {
	if m.inPersonal() && m.pv.editID != 0 && !m.pv.editPage {
		// an item is one line; the box would save only the first
		var lines []string
		for _, l := range strings.Split(text, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
		text = strings.Join(lines, " ")
	}
	m.mode = modeInsert
	m.compose.SetValue(text)
	m.growCompose()
	m.fitCompose()
	m.resize()
	if m.inPersonal() && m.pv.editPage {
		m.notice, m.noticeErr = "esc (or ctrl+s) saves the page", false
	}
	m.typedNames = isGroup(m.current.JID)
	m.findTypedNames()
}

// keepForLater keeps the text of a chat that isn't open any more: as its
// draft, or in the file when a draft can't hold it.
func (m Model) keepForLater(s *editorSession, text string) (tea.Model, tea.Cmd) {
	if s.noDraft {
		m.notice, m.noticeErr = "What you wrote is in "+s.path, false
		return m, nil
	}
	s.remove()
	m.notice, m.noticeErr = "What you wrote is a draft in its chat", false
	return m, m.setDraft(s.jid, text)
}

// Close keeps what was being written when the app stops; call it with the
// model Bubble Tea's Run returned. kept is the file it's in, when a draft
// can't hold it.
func (m Model) Close() (kept string, err error) {
	if s := m.ed; s != nil {
		text, _, rerr := s.read()
		switch {
		case rerr != nil:
			err = rerr
		case !s.changed(text):
			s.remove()
		case s.noDraft:
			kept = s.path
		default:
			s.remove()
			if m.current != nil && m.current.JID == s.jid {
				m.compose.SetValue(text) // saved below
			} else if save := m.setDraft(s.jid, text); save != nil {
				err = draftError(save())
			}
		}
	}
	if save := m.stashDraft(); save != nil {
		err = errors.Join(err, draftError(save()))
	}
	return kept, err
}

func draftError(msg tea.Msg) error {
	if done, ok := msg.(actionDoneMsg); ok {
		return done.err
	}
	return nil
}

// ---------- names typed in the editor ----------

// findTypedNames makes "@Full Name" typed in the editor a mention, as if
// picked: the exact name of one member. It waits for the members to load.
func (m *Model) findTypedNames() {
	if !m.typedNames || m.current == nil {
		return
	}
	members := m.members[m.current.JID]
	if members == nil {
		return // still loading
	}
	m.typedNames = false
	picked := map[string]bool{}
	for _, c := range m.chosen {
		picked[c.name] = true
	}
	for _, mem := range typedMembers(m.compose.Value(), members) {
		if !picked[mem.Name] {
			m.chosen = append(m.chosen, chosenMention{name: mem.Name, jid: mem.JID})
		}
	}
}

// typedMembers are the members whose full names follow an "@" in text. A
// name two members share says neither, and "@Hari Kumar" isn't Hari.
func typedMembers(text string, members []messages.GroupMember) []messages.GroupMember {
	var out []messages.GroupMember
	seen := map[string]bool{}
	for i, r := range text {
		if r != '@' {
			continue
		}
		if before, _ := utf8.DecodeLastRuneInString(text[:i]); i > 0 && wordRune(before) {
			continue // an email address
		}
		rest := text[i+1:]
		var best messages.GroupMember
		same := 0
		for _, mem := range members {
			if mem.JID == messages.MentionAll || len(mem.Name) < len(best.Name) || !strings.HasPrefix(rest, mem.Name) {
				continue
			}
			if after, _ := utf8.DecodeRuneInString(rest[len(mem.Name):]); len(rest) > len(mem.Name) && wordRune(after) {
				continue // the start of a longer word
			}
			if mem.Name == best.Name {
				same++
			} else {
				best, same = mem, 1
			}
		}
		if best.Name != "" && same == 1 && !seen[best.Name] {
			seen[best.Name] = true
			out = append(out, best)
		}
	}
	return out
}

func wordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}
