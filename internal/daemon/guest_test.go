package daemon

import (
	"io"
	"strings"
	"testing"
)

// The sequences nvim 0.13 writes in kitty, cut in awkward places.
func TestGuestModes(t *testing.T) {
	g := newGuestModes()
	for _, s := range []string{
		"\x1b[?1049", "h\x1b[?1h\x1b[?2004h\x1b", "[?25l\x1b[>1u\x1b[?2048h",
		"\x1b[?2026htext \x1b[38;2;1;2;3mcolour\x1b[2 q", "\x1b]2;title\x07\x1b[?1002;1006h",
	} {
		g.feed([]byte(s))
	}
	if !g.inBand() {
		t.Fatal("it asked for sizes in its input")
	}
	got := g.replay()
	if !strings.HasPrefix(got, "\x1b[?1049h\x1b[2J\x1b[H") {
		t.Fatalf("the alternate screen comes first: %q", got)
	}
	for _, want := range []string{"\x1b[?1h", "\x1b[?25l", "\x1b[?1002h", "\x1b[?1006h", "\x1b[?2004h", "\x1b[?2048h", "\x1b[>1u", "\x1b[2 q"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q missing from %q", want, got)
		}
	}
	if strings.Contains(got, "2026") {
		t.Fatalf("a new window would wait for a frame to end: %q", got)
	}
	// killed: everything is turned off again, and the cursor shown
	undo := g.undo()
	for _, want := range []string{"\x1b[?1l", "\x1b[?25h", "\x1b[?1002l", "\x1b[?1006l", "\x1b[?2048l", "\x1b[<u", "\x1b[0 q", "\x1b[?1049l"} {
		if !strings.Contains(undo, want) {
			t.Fatalf("%q missing from %q", want, undo)
		}
	}
	// a program that cleans up leaves nothing to do
	g.feed([]byte(undo))
	if u := g.undo(); u != "" {
		t.Fatalf("left after a clean exit: %q", u)
	}
}

// nvim stops listening to SIGWINCH once kitty offers to report sizes in the
// input, so the server has to report them there.
func TestRedrawReportsTheSizeInTheInput(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", shortDir(t))
	srv, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.Serve(Hooks{})
	srv.setSize(Size{Rows: 30, Cols: 100, X: 800, Y: 480})
	srv.Lend()
	srv.mu.Lock()
	srv.guest.feed([]byte("\x1b[?2048h"))
	srv.mu.Unlock()
	rawTTY(t, srv)
	srv.Redraw()
	want := "\x1b[48;29;100;464;800t\x1b[48;30;100;480;800t"
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(srv.TTY(), buf); err != nil {
		t.Fatal(err)
	}
	if got := string(buf); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
