package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Srindot/whatsapp-tui/internal/daemon"
	"github.com/Srindot/whatsapp-tui/internal/termimg"
	"github.com/Srindot/whatsapp-tui/internal/ui"
)

// window is a terminal window attached to the background app, speaking the
// protocol documented in internal/daemon.
type window struct {
	t    *testing.T
	conn net.Conn
	seen chan string // output, as it arrives
	text string      // all of it so far
}

func (w *window) send(typ byte, payload []byte) {
	w.t.Helper()
	head := append([]byte{typ}, binary.BigEndian.AppendUint32(nil, uint32(len(payload)))...)
	if _, err := w.conn.Write(append(head, payload...)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *window) keys(s string) { w.t.Helper(); w.send('D', []byte(s)) }

func openWindow(t *testing.T, rows, cols uint16) *window {
	t.Helper()
	conn, err := net.Dial("unix", daemon.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	w := &window{t: t, conn: conn, seen: make(chan string, 1000)}
	t.Cleanup(func() { conn.Close() })
	w.send('H', []byte(daemon.Stamp()))
	var size []byte
	for _, n := range []uint16{rows, cols, cols * 8, rows * 16} {
		size = binary.BigEndian.AppendUint16(size, n)
	}
	w.send('R', size)
	go func() {
		defer close(w.seen)
		r := bufio.NewReader(conn)
		for {
			head := make([]byte, 5)
			if _, err := io.ReadFull(r, head); err != nil {
				return
			}
			payload := make([]byte, binary.BigEndian.Uint32(head[1:]))
			if _, err := io.ReadFull(r, payload); err != nil {
				return
			}
			if head[0] == 'D' {
				w.seen <- string(payload)
			}
		}
	}()
	return w
}

// wait waits until the window has been sent want.
func (w *window) wait(want string) {
	w.t.Helper()
	timeout := time.After(5 * time.Second)
	for !strings.Contains(w.text, want) {
		select {
		case s, ok := <-w.seen:
			if !ok {
				w.t.Fatalf("window closed waiting for %q; got %q", want, w.text)
			}
			w.text += s
		case <-timeout:
			w.t.Fatalf("no %q in %q", want, w.text)
		}
	}
}

// lendModel is an app that shows what it was last told, and opens a program
// when told to.
type lendModel struct {
	last string
	open func() tea.Msg
}

type (
	openMsg   struct{}
	noteMsg   string
	closedMsg struct{ err error }
)

func (m lendModel) Init() tea.Cmd { return nil }
func (m lendModel) View() string  { return "APP<" + m.last + ">" }
func (m lendModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case openMsg:
		return m, m.open
	case noteMsg:
		m.last = string(msg)
	case closedMsg:
		m.last = "closed"
	case tea.KeyMsg:
		m.last = "key " + msg.String()
	}
	return m, nil
}

// lendEnv is the background app, wired as in main, with a program to open.
type lendEnv struct {
	t      *testing.T
	p      *tea.Program
	screen *terminal
	closed chan error // what Run returned
}

// script is a program that has a terminal of its own, like nvim run by the
// app has the app's: size changes signal it.
func script(t *testing.T, body string) *exec.Cmd {
	t.Helper()
	path := filepath.Join(t.TempDir(), "program.sh")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	return cmd
}

func lendApp(t *testing.T, cmd *exec.Cmd, save ...func()) *lendEnv {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "wtl") // short: it holds a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	srv, err := daemon.Listen()
	if err != nil {
		t.Fatal(err)
	}
	e := &lendEnv{t: t, closed: make(chan error, 1)}
	out := termimg.NewOutput(srv.TTY())
	e.screen = &terminal{in: srv.TTY(), out: out, window: srv}
	model := lendModel{open: func() tea.Msg {
		var write func()
		if len(save) != 0 {
			write = save[0]
		}
		err := e.screen.Run(cmd, write)
		e.closed <- err
		return closedMsg{err}
	}}
	e.p = tea.NewProgram(model, tea.WithAltScreen(), tea.WithInput(srv.TTY()), tea.WithOutput(out), tea.WithoutSignalHandler())
	e.screen.app = e.p
	srv.Serve(daemon.Hooks{
		Attach: func(daemon.Size) { e.screen.Attach(); e.p.Send(noteMsg("attached")) },
		Detach: func() { e.p.Send(noteMsg("detached")); e.screen.Detach() },
	})
	ended := make(chan struct{})
	go func() { defer close(ended); _, _ = e.p.Run() }()
	t.Cleanup(func() {
		e.screen.Stop()
		e.p.Quit()
		<-ended
		srv.Close()
	})
	return e
}

func (e *lendEnv) waitClosed() error {
	e.t.Helper()
	select {
	case err := <-e.closed:
		return err
	case <-time.After(8 * time.Second):
		e.t.Fatal("the program didn't end")
		return nil
	}
}

// draws and echoes: a full-screen program that redraws only when its size
// changes, and says what it's typed.
const drawing = `
stty -echo -icanon
printf '\033[?1049h\033[?25l\033[?1006h'
trap resized=1 WINCH
echo READY
while :; do
  if [ "$resized" ]; then
    resized=
    echo "size $(stty size)"
  fi
  if IFS= read -r -n1 -t 0.05 k; then
    [ "$k" = q ] && break
    echo "typed $k"
  fi
done
printf '\033[?1006l\033[?25h\033[?1049l'
`

// Closing the window with yazi open used to freeze the app: the next window
// stayed black, and no key reached yazi.
func TestWindowClosesAndReturnsWhileAProgramIsOpen(t *testing.T) {
	e := lendApp(t, script(t, drawing))
	a := openWindow(t, 30, 100)
	a.wait("APP<")
	e.p.Send(openMsg{})
	a.wait("READY")
	a.keys("x")
	a.wait("typed x")
	a.conn.Close()

	time.Sleep(200 * time.Millisecond)
	b := openWindow(t, 30, 100) // the same size: nothing else says to redraw
	b.wait("\x1b[?1049h")
	b.wait("\x1b[?25l") // the modes the program set in the other window
	b.wait("\x1b[?1006h")
	b.wait("size 29 100")
	b.wait("size 30 100")
	b.keys("y")
	b.wait("typed y")
	if strings.Contains(b.text, "APP<") {
		t.Fatalf("the app drew over the program: %q", b.text)
	}
	b.keys("q")
	if err := e.waitClosed(); err != nil {
		t.Fatal(err)
	}
	b.wait("APP<closed>")
	b.keys("z") // and the app has its keys back
	b.wait("key z")
}

// The app works while a program is open, but doesn't draw.
func TestAppRunsBehindAProgram(t *testing.T) {
	e := lendApp(t, script(t, drawing))
	w := openWindow(t, 30, 100)
	w.wait("APP<")
	e.p.Send(openMsg{})
	w.wait("READY")
	sent := make(chan struct{})
	go func() { e.p.Send(noteMsg("a message")); close(sent) }()
	select {
	case <-sent:
	case <-time.After(3 * time.Second):
		t.Fatal("the app is blocked while a program is open")
	}
	if err := e.screen.Run(exec.Command("true"), nil); err == nil {
		t.Fatal("two programs at once")
	}
	_, _ = e.screen.out.WriteString("IMAGE")
	time.Sleep(200 * time.Millisecond)
	w.keys("k")
	w.wait("typed k")
	if strings.Contains(w.text, "IMAGE") || strings.Contains(w.text, "a message") {
		t.Fatalf("drawn over the program: %q", w.text)
	}
	w.keys("q")
	w.wait("IMAGE") // it was only held back
	w.wait("APP<closed>")
}

// The program ends while no window is attached: the next one gets the app.
func TestProgramEndsWithNoWindow(t *testing.T) {
	e := lendApp(t, script(t, "echo READY; sleep 0.5"))
	a := openWindow(t, 30, 100)
	a.wait("APP<")
	e.p.Send(openMsg{})
	a.wait("READY")
	a.conn.Close()
	if err := e.waitClosed(); err != nil {
		t.Fatal(err)
	}
	b := openWindow(t, 30, 100)
	b.wait("APP<")
	b.keys("z")
	b.wait("key z")
}

func TestStopEndsTheProgram(t *testing.T) {
	for name, body := range map[string]string{
		"it ends when asked":  "echo READY; while :; do sleep 0.1; done",
		"it has to be killed": "trap '' TERM; echo READY; while :; do sleep 0.1; done",
	} {
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "saved")
			t.Setenv("SAVE_MARKER", marker)
			guest := script(t, `trap 'printf unsaved > "$SAVE_MARKER"' USR1
`+body)
			e := lendApp(t, guest, func() {
				if guest.Process.Signal(syscall.SIGUSR1) != nil {
					return
				}
				for until := time.Now().Add(time.Second); time.Now().Before(until); {
					if data, _ := os.ReadFile(marker); string(data) == "unsaved" {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			})
			w := openWindow(t, 30, 100)
			w.wait("APP<")
			e.p.Send(openMsg{})
			w.wait("READY")
			e.screen.Stop()
			select {
			case err := <-e.closed:
				if !errors.Is(err, ui.ErrStopping) {
					t.Fatalf("Run returned %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("still open after Stop")
			}
			if data, err := os.ReadFile(marker); err != nil || string(data) != "unsaved" {
				t.Fatalf("guest did not save its buffer before exit: %q, %v", data, err)
			}
			if err := e.screen.Run(exec.Command("true"), nil); !errors.Is(err, ui.ErrStopping) {
				t.Fatalf("a program opened after Stop: %v", err)
			}
		})
	}
}

func TestProgramThatDoesntStart(t *testing.T) {
	e := lendApp(t, exec.Command("/nonexistent/editor"))
	w := openWindow(t, 30, 100)
	w.wait("APP<")
	e.p.Send(openMsg{})
	if err := e.waitClosed(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v", err)
	}
	w.wait("APP<closed>")
	w.keys("z")
	w.wait("key z")
}
