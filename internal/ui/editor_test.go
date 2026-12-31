package ui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Srindot/whatsapp-tui/internal/messages"
	"github.com/Srindot/whatsapp-tui/internal/termimg"
)

// fakeEditor makes body your editor: a shell script with the file in $f. It
// returns a file the script can log to, as $log.
func fakeEditor(t *testing.T, body string) (log string) {
	t.Helper()
	log = filepath.Join(t.TempDir(), "log")
	fakeProgram(t, "fake editor", "log='"+log+"'\nfor f; do :; done\n"+body)
	// quotes and an argument, as in VISUAL="'/opt/My Editor/ed' --wait"
	t.Setenv("VISUAL", "'fake editor' --wait")
	t.Setenv("EDITOR", "false")
	return log
}

func logged(t *testing.T, log string) string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// inEditor presses ctrl+g and waits for the editor to close.
func inEditor(t *testing.T, m Model) Model {
	t.Helper()
	m.runProgram = runHere
	m.compose.Cursor.SetMode(cursor.CursorStatic) // no blink ticks for drain to wait on
	m, cmd := press(t, m, tea.KeyCtrlG)
	m = drain(t, m, cmd)
	if m.outside || m.ed != nil {
		t.Fatal("still in the editor")
	}
	return m
}

func noFilesLeft(t *testing.T, tmp string) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(tmp, "whatsapp-tui-edit-*")); len(left) > 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func tempDir(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	return tmp
}

func TestEditorSavesIntoTheBox(t *testing.T) {
	tmp := tempDir(t)
	log := fakeEditor(t, `printf "%s\n%s\n" "$1" "$f" > "$log"; cat "$f" >> "$log"
printf 'dear mom,\n\n  see you at 8\n' > "$f"`)
	m, ch, _ := outsideModel(t)
	m, _ = keys(t, m, "i", "h", "i")
	m, done := openIn(t, m)
	got := strings.SplitN(logged(t, log), "\n", 3)
	if len(got) != 3 || got[0] != "--wait" || filepath.Base(got[1]) != "message.txt" || got[2] != "hi\n" {
		t.Fatalf("the editor got %q", got)
	}
	info, err := os.Stat(got[1])
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("editor file permissions %o", info.Mode().Perm())
	}
	next, cmd := m.Update(done)
	m = drain(t, next.(Model), cmd)
	// back in the box, not sent, without the newline that ends a file
	if m.compose.Value() != "dear mom,\n\n  see you at 8" || m.mode != modeInsert {
		t.Fatalf("mode %d, box %q", m.mode, m.compose.Value())
	}
	if m.compose.Height() != 3 {
		t.Fatalf("the box is %d lines high", m.compose.Height())
	}
	if got := sent(ch); len(got) != 0 {
		t.Fatalf("sent %v", got)
	}
	_, cmd = press(t, m, tea.KeyEnter)
	if got := sent(ch, cmd); len(got) != 1 || got[0] != "send "+seenJID+" dear mom,\n\n  see you at 8" {
		t.Fatalf("enter sent %q", got)
	}
	noFilesLeft(t, tmp)
}

func TestEditorLeavesTheBoxAlone(t *testing.T) {
	for name, tt := range map[string]struct{ editor, notice string }{
		"quit without saving":  {`exit 0`, ""},
		":cq":                  {`exit 1`, ""},
		"saved, then an error": {`echo other > "$f"; exit 1`, "gave an error"},
		"no such editor":       {`exit 127`, "check $VISUAL"},
		"killed":               {`kill -9 $$`, "stopped unexpectedly"},
	} {
		t.Run(name, func(t *testing.T) {
			tmp := tempDir(t)
			fakeEditor(t, tt.editor)
			m, _, _ := outsideModel(t)
			m, _ = keys(t, m, "i", "h", "i", "esc") // from normal mode
			m = inEditor(t, m)
			if m.compose.Value() != "hi" || m.mode != modeNormal {
				t.Fatalf("mode %d, box %q", m.mode, m.compose.Value())
			}
			if tt.notice == "" && m.notice != "" || !strings.Contains(m.notice, tt.notice) {
				t.Fatalf("notice %q", m.notice)
			}
			noFilesLeft(t, tmp)
		})
	}
}

func TestEditorFromNormalModeAndEmptyFile(t *testing.T) {
	tempDir(t)
	log := fakeEditor(t, `wc -c < "$f" > "$log"; echo hello > "$f"`)
	m, _, _ := outsideModel(t)
	m = inEditor(t, m)
	if strings.TrimSpace(logged(t, log)) != "0" {
		t.Fatalf("an empty box opens an empty file, not %s bytes", logged(t, log))
	}
	if m.compose.Value() != "hello" || m.mode != modeInsert {
		t.Fatalf("mode %d, box %q", m.mode, m.compose.Value())
	}
	fakeEditor(t, `: > "$f"`) // everything deleted, and saved
	if m = inEditor(t, m); m.compose.Value() != "" {
		t.Fatalf("box %q", m.compose.Value())
	}
}

func TestEditorKeepsWhatACrashedEditorSaved(t *testing.T) {
	tempDir(t)
	fakeEditor(t, `echo "long letter" > "$f"; kill -9 $$`)
	m, _, _ := outsideModel(t)
	if m = inEditor(t, m); m.compose.Value() != "long letter" {
		t.Fatalf("box %q", m.compose.Value())
	}
}

func TestEditorMissing(t *testing.T) {
	tmp := tempDir(t)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", " ")
	t.Setenv("PATH", "")
	m, _, _ := outsideModel(t)
	if m = inEditor(t, m); !strings.Contains(m.notice, "nvim not found") {
		t.Fatalf("notice %q", m.notice)
	}
	noFilesLeft(t, tmp)
}

func TestEditorForReplyAndEdit(t *testing.T) {
	tempDir(t)
	a := &fakeActions{}
	m := editModel(t, a)
	log := fakeEditor(t, `cat "$f" > "$log"; echo "sure thing" > "$f"`)

	r, _ := keys(t, m, "v", "k", "enter")
	target := r.replyTo
	if r = inEditor(t, r); r.replyTo != target || target == nil || r.compose.Value() != "sure thing" {
		t.Fatalf("reply to %v, box %q", r.replyTo, r.compose.Value())
	}

	e, _ := keys(t, m, "v", "e")
	e = inEditor(t, e)
	if got := logged(t, log); got != "count me in @Priya\n" {
		t.Fatalf("the editor got %q", got)
	}
	e, cmd := press(t, e, tea.KeyEnter)
	drain(t, e, cmd)
	if len(a.edits) != 1 || a.edits[0] != "m3|sure thing|" {
		t.Fatalf("edits %v", a.edits)
	}
}

func TestEditThatTookTooLongKeepsTheText(t *testing.T) {
	tempDir(t)
	a := &fakeActions{}
	fakeEditor(t, `echo "my long correction" > "$f"`)
	m, _ := keys(t, editModel(t, a), "v", "e")
	m = inEditor(t, m)
	m.editing.Timestamp = uint64(time.Now().Add(-messages.EditWindow - time.Second).Unix())
	m, cmd := press(t, m, tea.KeyEnter)
	m = drain(t, m, cmd)
	if len(a.edits) != 0 || m.compose.Value() != "my long correction" || !strings.Contains(m.notice, "15 minutes") {
		t.Fatalf("edits %v, box %q, notice %q", a.edits, m.compose.Value(), m.notice)
	}
	// esc still gets out of it
	if m, _ = keys(t, m, "esc"); m.editing != nil || m.compose.Value() != "" {
		t.Fatalf("editing %v, box %q", m.editing, m.compose.Value())
	}
}

func TestEditorMentions(t *testing.T) {
	tempDir(t)
	m, fm, _ := mentionModel(t, groupJID)
	m = typeText(t, m, "@arj")
	m, _ = press(t, m, tea.KeyTab) // picked before opening the editor
	fakeEditor(t, `echo "$(cat "$f")and @Hari Shankar, not @Hari or a@Priya" > "$f"`)
	m = inEditor(t, m)
	if m.mention != nil {
		t.Fatal("the picker is open: enter would pick instead of sending")
	}
	m, cmd := press(t, m, tea.KeyEnter)
	drain(t, m, cmd)
	want := "@111 and @919440438863, not @Hari or a@Priya|919440438863@s.whatsapp.net,111@lid"
	if len(fm.sent) != 1 || fm.sent[0] != want {
		t.Fatalf("sent %q\nwant %q", fm.sent, want)
	}
}

func TestEditorMentionsOnlyMatchedOccurrences(t *testing.T) {
	tempDir(t)
	m, fm, _ := mentionModel(t, groupJID)
	fm.members = append(fm.members, messages.GroupMember{JID: "444@lid", Name: "Hari"},
		messages.GroupMember{JID: "555@lid", Name: "Hari Kumar"})
	fakeEditor(t, `echo "@Hari, ask @Hari Kumar or a@Hari" > "$f"`)
	m = inEditor(t, m)
	m, cmd := press(t, m, tea.KeyEnter)
	drain(t, m, cmd)
	want := "@444, ask @Hari Kumar or a@Hari|444@lid"
	if len(fm.sent) != 1 || fm.sent[0] != want {
		t.Fatalf("sent %q, want %q", fm.sent, want)
	}
}

func TestEditorMentionsWaitForTheMembers(t *testing.T) {
	tempDir(t)
	m, fm, _ := mentionModel(t, groupJID)
	m.runProgram = runHere
	fakeEditor(t, `echo "ask @Priya" > "$f"`)
	m, cmd := press(t, m, tea.KeyCtrlG)
	batch := cmd().(tea.BatchMsg)
	next, _ := m.Update(batch[0]()) // the editor closes first
	m = next.(Model)
	next, _ = m.Update(batch[1]()) // then the members arrive
	m, cmd = press(t, next.(Model), tea.KeyEnter)
	drain(t, m, cmd)
	if len(fm.sent) != 1 || fm.sent[0] != "ask @222|222@lid" {
		t.Fatalf("sent %q", fm.sent)
	}
}

func TestTypedMembers(t *testing.T) {
	members := []messages.GroupMember{
		{JID: messages.MentionAll, Name: messages.MentionAll},
		{JID: "1@lid", Name: "Hari"}, {JID: "2@lid", Name: "Hari Kumar"}, {JID: "3@lid", Name: "Hari Kumar"},
		{JID: "4@lid", Name: "Hari Shankar"}, {JID: "5@lid", Name: "Zoë"},
	}
	for text, want := range map[string]string{
		"@Hari":                       "1@lid",
		"(@Hari's idea)":              "1@lid",
		"@Hari Shankar @Hari Shankar": "4@lid,4@lid",
		"@Hari Kumar":                 "", // there are two
		"@Harisson":                   "",
		"@hari":                       "",
		"me@Hari":                     "",
		"@Zoë, @Hari\n@Hari Shankar":  "5@lid,1@lid,4@lid",
		"@all @":                      "",
	} {
		var got []string
		for _, mem := range typedMembers(text, members) {
			got = append(got, mem.JID)
		}
		if strings.Join(got, ",") != want {
			t.Errorf("%q mentions %v, want %q", text, got, want)
		}
	}
}

func TestEditorInYourLists(t *testing.T) {
	tmp := tempDir(t)
	e := personalModel(t)
	e.key(t, ":", "l", "i", "s", "t", " ", "S", "h", "o", "p", "enter")

	// a new task, from normal mode: several lines make a checklist
	log := fakeEditor(t, `basename "$f" > "$log"; printf 'Party\n- cake\n- candles\n' > "$f"`)
	e.m = inEditor(t, e.m)
	e.key(t, "enter", "esc")
	if got := strings.Join(e.rowTexts(), ","); got != "[SOMEDAY],Party,cake,candles" || logged(t, log) != "item.txt\n" {
		t.Fatalf("rows %s from %s", got, logged(t, log))
	}

	// a task being edited stays one
	e.selectRow(t, "cake")
	e.key(t, "e")
	fakeEditor(t, `printf 'chocolate\n\n  cake #sweet\n' > "$f"`)
	e.m = inEditor(t, e.m)
	e.key(t, "enter")
	if got := strings.Join(e.rowTexts(), ","); got != "[SOMEDAY],Party,chocolate cake,candles" {
		t.Fatalf("rows %s", got)
	}

	// a page being read opens whole
	e.key(t, ":", "n", "o", "t", "e", "s", "enter")
	e.typeIn(t, "Trip\nbring a map")
	e.selectRow(t, "Trip")
	e.key(t, "enter")
	log = fakeEditor(t, `basename "$f" > "$log"; cat "$f" >> "$log"`)
	e.m = inEditor(t, e.m) // closed without saving
	if logged(t, log) != "page.md\nTrip\nbring a map\n" {
		t.Fatalf("the editor got %q", logged(t, log))
	}
	if e.m.mode != modeNormal || e.m.pv.editPage || e.m.pv.page == nil || e.m.compose.Value() != "" {
		t.Fatalf("not back on the page: mode %d, box %q", e.m.mode, e.m.compose.Value())
	}
	fakeEditor(t, `echo "and a torch" >> "$f"`)
	e.m = inEditor(t, e.m)
	e.key(t, "esc") // saves a page
	if e.m.pv.page == nil || e.m.pv.page.Body != "bring a map\nand a torch" {
		t.Fatalf("page %+v", e.m.pv.page)
	}
	noFilesLeft(t, tmp)
}

// openIn opens the editor and lets it finish, without telling the app yet.
func openIn(t *testing.T, m Model) (Model, tea.Msg) {
	t.Helper()
	m.runProgram = runHere
	m, cmd := press(t, m, tea.KeyCtrlG)
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		msg = batch[0]()
	}
	return m, msg
}

func TestEditorAfterTheChatChanged(t *testing.T) {
	tmp := tempDir(t)
	fakeEditor(t, `echo "for Arjun" > "$f"`)
	store := &fakeDrafts{saved: map[string]string{}}
	m, _ := keys(t, draftModel(t, store), "enter", "i")
	m, done := openIn(t, m)
	m.openChat(m.chats[1]) // e.g. a private reply that was loading
	next, cmd := m.Update(done)
	m = next.(Model)
	runCmds(cmd)
	if m.compose.Value() != "" || m.current.Name != "Priya" {
		t.Fatalf("%q in %s's box", m.compose.Value(), m.current.Name)
	}
	if store.saved["1@s.whatsapp.net"] != "for Arjun" {
		t.Fatalf("drafts %v", store.saved)
	}
	noFilesLeft(t, tmp)
}

// The app is stopped while the editor is open.
func TestCloseKeepsWhatTheEditorSaved(t *testing.T) {
	tmp := tempDir(t)
	fakeEditor(t, `echo "nearly done" > "$f"`)
	for _, told := range []bool{true, false} { // before the model stops, or not
		store := &fakeDrafts{saved: map[string]string{}}
		m, _ := keys(t, draftModel(t, store), "enter", "i", "h", "i")
		m, _ = openIn(t, m)
		if told {
			next, _ := m.Update(outsideDoneMsg{msg: editorDoneMsg{ErrStopping}, err: ErrStopping})
			m = next.(Model)
		}
		kept, err := m.Close()
		if err != nil || kept != "" || store.saved["1@s.whatsapp.net"] != "nearly done" {
			t.Fatalf("told %v: kept %q, %v, drafts %v", told, kept, err, store.saved)
		}
		noFilesLeft(t, tmp)
	}

	// an edit has no draft: its file stays, and what was typed before it is
	// the draft
	store := &fakeDrafts{saved: map[string]string{}}
	m, _ := keys(t, editModel(t, &fakeActions{}), "i", "o", "k", "esc", "v", "e")
	m.draftStore = store
	m, _ = openIn(t, m)
	kept, err := m.Close()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(kept); string(b) != "nearly done\n" {
		t.Fatalf("kept %q with %q", kept, b)
	}
	if store.saved[groupJID] != "ok" {
		t.Fatalf("drafts %v", store.saved)
	}
}

type failingDraftStore struct {
	*fakeDrafts
	fail bool
}

func (s *failingDraftStore) SaveDraft(jid, text string) error {
	if s.fail {
		return errors.New("disk full")
	}
	return s.fakeDrafts.SaveDraft(jid, text)
}

func TestEditorDraftFileSurvivesFailedSave(t *testing.T) {
	for _, path := range []string{"chat switch", "shutdown in chat", "shutdown after switch"} {
		t.Run(path, func(t *testing.T) {
			tmp := tempDir(t)
			fakeEditor(t, `echo "keep my words" > "$f"`)
			drafts := &fakeDrafts{saved: map[string]string{}}
			store := &failingDraftStore{fakeDrafts: drafts, fail: true}
			m, _ := keys(t, draftModel(t, drafts), "enter", "i")
			m.draftStore = store
			m, done := openIn(t, m)
			file := m.ed.path
			if path != "shutdown in chat" {
				m.openChat(m.chats[1])
			}
			if path == "chat switch" {
				next, cmd := m.Update(done)
				m = drain(t, next.(Model), cmd)
				if !strings.Contains(m.notice, file) || !m.noticeErr {
					t.Fatalf("notice %q does not report failed save and file %q", m.notice, file)
				}
			} else if kept, err := m.Close(); err == nil || kept != file {
				t.Fatalf("Close kept %q, error %v", kept, err)
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != "keep my words\n" {
				t.Fatalf("editor file contains %q, error %v", data, err)
			}
			if path == "chat switch" {
				m.openChat(m.chats[0])
			}
			store.fail = false
			if kept, err := m.Close(); kept != "" || err != nil || drafts.saved["1@s.whatsapp.net"] != "keep my words" {
				t.Fatalf("retry kept %q, error %v, drafts %v", kept, err, drafts.saved)
			}
			noFilesLeft(t, tmp)
		})
	}
}

func TestCloseSavesTheBox(t *testing.T) {
	store := &fakeDrafts{saved: map[string]string{}}
	m, _ := keys(t, draftModel(t, store), "enter", "i", "o", "k")
	if _, err := m.Close(); err != nil || store.saved["1@s.whatsapp.net"] != "ok" {
		t.Fatalf("%v, drafts %v", err, store.saved)
	}
}

// nvim ended by a signal loses what wasn't saved, so it's asked to save.
func TestStoppedNvimSavesFirst(t *testing.T) {
	if _, err := exec.LookPath("nvim"); err != nil {
		t.Skip("nvim isn't installed")
	}
	dir, err := os.MkdirTemp("/tmp", "wte") // short: it holds a socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("TMPDIR", dir)
	t.Setenv("VISUAL", "'nvim' --headless --clean")
	s := &editorSession{}
	if err := s.create("message.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	cmd, save, err := editorCommand(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	sock := filepath.Join(s.dir, "nvim.sock")
	typed := false
	for i := 0; i < 100 && !typed; i++ {
		time.Sleep(50 * time.Millisecond)
		typed = exec.Command("nvim", "--server", sock, "--remote-send", "Aunsaved").Run() == nil
	}
	if !typed {
		t.Fatal("nvim didn't start")
	}
	save()
	if text, saved, err := s.read(); err != nil || !saved || text != "hellounsaved" {
		t.Fatalf("%q, saved %v, %v", text, saved, err)
	}
}

func TestEditorInThePalette(t *testing.T) {
	m, _, _ := outsideModel(t)
	c := commandByID("editor")
	if c == nil || !c.when(m) {
		t.Fatal("the editor should be offered in a chat")
	}
	if v, _ := keys(t, m, "backspace"); c.when(v) {
		t.Fatal("offered in the chat list")
	}
}

func TestImagesWaitWhileOutside(t *testing.T) {
	src := &fakeMedia{dir: t.TempDir()}
	m := mediaModel(t, src, termimg.ModeBlocks)
	m, _ = keys(t, m, "enter")
	m.outside = true
	next, _ := m.Update(screenMsg{imageMessage(t, "img1")})
	if m = next.(Model); len(m.img.entries) != 0 {
		t.Fatal("loading pictures nobody sees")
	}
}

func TestStopKeepsUnsavedPrefill(t *testing.T) {
	tmp := tempDir(t)
	fakeEditor(t, "exit 0")
	for _, correction := range []string{"", "my unsaved edit"} {
		m, _ := keys(t, editModel(t, &fakeActions{}), "v", "e")
		if correction != "" {
			m.compose.SetValue(correction)
		}
		m, _ = openIn(t, m)
		path, err := m.Close()
		if err != nil {
			t.Fatal(err)
		}
		if correction == "" {
			if path != "" {
				t.Fatalf("unchanged edit kept at %q", path)
			}
		} else if data, err := os.ReadFile(path); err != nil || string(data) != correction+"\n" {
			t.Fatalf("recovered %q, error %v", data, err)
		} else {
			m.ed.remove()
		}
	}
	noFilesLeft(t, tmp)
}

func TestEditorLongerMentionWinsAtPickedPrefix(t *testing.T) {
	tempDir(t)
	m, fm, _ := mentionModel(t, groupJID)
	fm.members = append(fm.members, messages.GroupMember{JID: "444@lid", Name: "Ann"},
		messages.GroupMember{JID: "555@lid", Name: "Ann Lee"})
	m = typeText(t, m, "@Ann")
	m, _ = press(t, m, tea.KeyTab)
	fakeEditor(t, `echo "$(cat "$f")and @Ann Lee" > "$f"`)
	m = inEditor(t, m)
	m, cmd := press(t, m, tea.KeyEnter)
	drain(t, m, cmd)
	want := "@444 and @555|555@lid,444@lid"
	if len(fm.sent) != 1 || fm.sent[0] != want {
		t.Fatalf("sent %q, want %q", fm.sent, want)
	}
}
