package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Srindot/whatsapp-tui/internal/config"
	"github.com/Srindot/whatsapp-tui/internal/messages"
	"github.com/Srindot/whatsapp-tui/internal/termimg"
)

// runHere is Options.Run without a terminal.
func runHere(cmd *exec.Cmd, _ func()) error { return cmd.Run() }

// fakeProgram puts a shell script called name first on the PATH.
func fakeProgram(t *testing.T, name, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return path
}

// outsideModel has Mom's chat open, with a runner and a notifier.
func outsideModel(t *testing.T) (Model, chan messages.Command, *fakeNotifier) {
	t.Helper()
	ch, n := make(chan messages.Command, 50), &fakeNotifier{}
	m := New(ch, []*messages.Conversation{
		{JID: seenJID, Name: "Mom", LastMsgTime: 9},
		{JID: "d@s.whatsapp.net", Name: "Dad", LastMsgTime: 8},
	}, Options{SidebarWidth: 38, Images: termimg.ModeOff, Mouse: true, Run: runHere,
		Notifications: config.NotifyPopup, Notifier: n, Actions: &fakeActions{}})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m, cmds := keys(t, next.(Model), "enter")
	sent(ch, cmds...)
	return m, ch, n
}

// arrive delivers a message from Mom, like the backend does.
func arrive(t *testing.T, m Model, text string) (Model, tea.Cmd) {
	t.Helper()
	m = receive(t, m, messages.Message{Id: text, ChatId: seenJID, ContactShort: "Mom", Text: text,
		Timestamp: uint64(time.Now().Unix())}, "Mom")
	next, cmd := m.Update(chatListMsg{{JID: seenJID, Name: "Mom", LastMsgTime: 10, Unread: 1}})
	return next.(Model), cmd
}

func TestMessagesBehindYaziNotifyAndStayUnread(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notes.pdf")
	if err := os.WriteFile(file, []byte("pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeProgram(t, "yazi", `echo "`+file+`" > "$2"`)
	m, ch, n := outsideModel(t)
	m, cmds := keys(t, m, "a")

	m, cmd := arrive(t, m, "are you there")
	if len(n.popups) != 1 || n.popups[0] != "Mom|are you there" {
		t.Fatalf("notified %v", n.popups)
	}
	if got := sent(ch, cmd); len(got) != 0 {
		t.Fatalf("sent %v behind yazi", got)
	}
	// keys typed before yazi took over aren't for the chat
	m, _ = keys(t, m, "q")
	if m.screen != screenChat {
		t.Fatal("a key reached the app behind yazi")
	}

	next, cmd := m.Update(cmds[0]()) // yazi closes
	m = next.(Model)
	m = drain(t, m, cmd)
	if got := sent(ch); len(got) != 1 || got[0] != "read "+seenJID {
		t.Fatalf("back in the chat: sent %v", got)
	}
	if len(m.attachments) != 1 || m.attachments[0].name != "notes.pdf" {
		t.Fatalf("attached %v", m.attachments)
	}
	n.reset()
	if m, _ = arrive(t, m, "hello"); len(n.popups) != 0 {
		t.Fatalf("notified for the chat on screen: %v", n.popups)
	}
}

func TestAudioRunsOutside(t *testing.T) {
	played := filepath.Join(t.TempDir(), "played")
	fakeProgram(t, "mpv", `for last; do :; done; echo "$last" > `+played)
	m, ch, _ := outsideModel(t)
	next, play := m.Update(videoReadyMsg{path: "/tmp/voice.ogg", audio: true})
	m = next.(Model)

	// another one, ready while the first plays, doesn't fight over the terminal
	next, second := m.Update(videoReadyMsg{path: "/tmp/other.ogg", audio: true})
	m = next.(Model)
	if second != nil || !strings.Contains(m.notice, "play it again") {
		t.Fatalf("second audio: notice %q", m.notice)
	}
	m, _ = arrive(t, m, "hey")
	next, cmd := m.Update(play())
	m = next.(Model)
	if b, _ := os.ReadFile(played); strings.TrimSpace(string(b)) != "/tmp/voice.ogg" {
		t.Fatalf("played %q", b)
	}
	// it ended by itself: only a key says you're looking
	if got := sent(ch, cmd); len(got) != 0 {
		t.Fatalf("sent %v when the audio ended", got)
	}
	_, cmds := keys(t, m, "j")
	if got := sent(ch, cmds...); len(got) != 1 || got[0] != "read "+seenJID {
		t.Fatalf("after a key: sent %v", got)
	}
}

func TestStoppingYaziKeepsCoveredChatUnread(t *testing.T) {
	fakeProgram(t, "yazi", "exit 0")
	m, ch, _ := outsideModel(t)
	m.runProgram = func(*exec.Cmd, func()) error { return ErrStopping }
	m, cmds := keys(t, m, "a")
	m, cmd := arrive(t, m, "still unread")
	sent(ch, cmd)
	next, cmd := m.Update(cmds[0]())
	if got := sent(ch, cmd); len(got) != 0 || !next.(Model).outside {
		t.Fatalf("stopping returned to the chat, commands %v", got)
	}
}

func TestYaziAttachmentStaysWithItsChat(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notes.pdf")
	if err := os.WriteFile(file, []byte("pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeProgram(t, "yazi", `printf '%s\n' "`+file+`" > "$2"`)
	for _, previewsStarted := range []bool{false, true} {
		m, _, _ := outsideModel(t)
		m, cmds := keys(t, m, "a")
		result := cmds[0]()
		if previewsStarted {
			next, load := m.Update(result)
			m = next.(Model)
			result = nil
			for _, msg := range drainMsgs(load) {
				if ready, ok := msg.(attachmentsReadyMsg); ok {
					result = ready
				}
			}
			if result == nil {
				t.Fatal("attachments did not load")
			}
		}
		m.openChat(m.chats[1])
		next, cmd := m.Update(result)
		m = drain(t, next.(Model), cmd)
		if len(m.attachments) != 0 || !m.noticeErr {
			t.Fatalf("other chat got %v, notice %q", m.attachments, m.notice)
		}
	}
}
