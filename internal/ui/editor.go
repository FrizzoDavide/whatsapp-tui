package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	jid        string // the chat (or list) it's for
	dir, path  string
	content    string    // the file as the editor got it
	modTime    time.Time // and when it was written
	storedText string
	chosen     []chosenMention
	noDraft    bool // an edit, or an item of yours: a draft can't keep it
	undo       func(*Model)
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
	editor = strings.TrimSpace(editor)
	command, arg0 := "exec "+editor, "editor"
	name := editorExecutable.FindStringSubmatch(editor)
	if len(name) != 0 && filepath.Base(name[1]+name[2]+name[3]) == "nvim" {
		executable := name[1] + name[2] + name[3]
		// lets us ask it to save when the app is stopped
		sock := filepath.Join(filepath.Dir(path), "nvim.sock")
		if len(sock) < maxSocketPath {
			args = []string{"--listen", sock, path}
			command, arg0 = `exec "$0"`+editor[len(name[0])-len(name[4]):], executable
			save = func() { saveNvim(executable, sock, path) }
		}
	}
	return exec.Command("sh", append([]string{"-c", command + ` "$@"`, arg0}, args...)...), save, nil
}

var editorExecutable = regexp.MustCompile(`^(?:'([^']+)'|"([^"$\x60\\]+)"|([^[:space:]'"$\x60\\;&|<>()~*?\[]+))([[:blank:]]|$)`)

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
	if m.editing != nil {
		s.storedText = m.editing.Text
		s.chosen = append([]chosenMention(nil), m.chosen...)
	} else if m.inPersonal() && m.pv.editID != 0 {
		if item, err := m.personal.Item(m.pv.editID); err == nil {
			s.storedText = itemEditText(item)
			if m.pv.editPage {
				s.storedText = m.pageEditText(item)
			}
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
	if s == nil {
		return m, nil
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
}

// keepForLater keeps the text of a chat that isn't open any more: as its
// draft, or in the file when a draft can't hold it.
func (m Model) keepForLater(s *editorSession, text string) (tea.Model, tea.Cmd) {
	if s.noDraft {
		m.notice, m.noticeErr = "What you wrote is in "+s.path, false
		return m, nil
	}
	cmd := m.saveDraft(s.jid, text, s)
	return m, cmd
}

// Close keeps what was being written when the app stops; call it with the
// model Bubble Tea's Run returned. kept is the file it's in, when a draft
// can't hold it.
func (m Model) Close() (kept string, err error) {
	editorDraft := false
	if s := m.ed; s != nil {
		text, _, rerr := s.read()
		switch {
		case rerr != nil:
			kept, err = s.path, rerr
		case s.noDraft:
			wire, _ := mentionsForSend(text, s.chosen)
			if strings.TrimSpace(text) == "" || text == s.storedText || wire == s.storedText {
				s.remove()
			} else {
				kept = s.path
			}
		case !s.changed(text):
			s.remove()
		default:
			m.saveDraft(s.jid, text, s)
			editorDraft = m.current != nil && m.current.JID == s.jid
		}
	}
	if !editorDraft {
		m.stashDraft()
	}
	for _, d := range m.drafts {
		if w := d.request; w != nil {
			done := m.draftSaver.save(m.draftStore, w)
			if done.err != nil && w.editor != nil {
				if kept == "" {
					kept = w.editor.path
				} else if kept != w.editor.path {
					err = errors.Join(err, fmt.Errorf("editor text is in %s", w.editor.path))
				}
			}
			err = errors.Join(err, done.err)
		}
	}
	return kept, err
}

func (m Model) composeMentions(text string) (string, []string) {
	if !m.typedNames || m.current == nil {
		return mentionsForSend(text, m.chosen)
	}
	return mentionsForSend(text, m.chosen, typedMembers(text, m.members[m.current.JID])...)
}

type typedMember struct {
	messages.GroupMember
	start, end int
}

// typedMembers are the members whose full names follow an "@" in text. A
// name two members share says neither, and "@Hari Kumar" isn't Hari.
func typedMembers(text string, members []messages.GroupMember) []typedMember {
	var out []typedMember
	end := 0
	for i, r := range text {
		if i < end || r != '@' {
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
		if best.Name != "" && same == 1 {
			end = i + 1 + len(best.Name)
			out = append(out, typedMember{best, i, end})
		}
	}
	return out
}

func wordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}
