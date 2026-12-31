package daemon

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A guest is another program (nvim, yazi, mpv) using the terminal in the
// app's place. The app redraws everything for a new window; a guest doesn't
// know the window changed, so the server remembers which terminal modes the
// guest turned on, gives them to the new window, and makes it draw again.

// guestModes follows the terminal modes a program sets in its output.
type guestModes struct {
	private  map[int]bool // DEC private modes: CSI ? n h / l
	keyboard string       // kitty's keyboard protocol: CSI > flags u, until CSI < u
	modify   string       // xterm's modifyOtherKeys: CSI > 4 ; n m
	cursor   string       // the cursor's shape: CSI n SP q

	seq []byte // the escape sequence being read; it may span two reads
}

// Private modes that need care.
const (
	modeAutowrap  = 7
	modeCursor    = 25
	modeAltScreen = 1049
	modeSyncDraw  = 2026 // on only while a frame is drawn
	modeInBand    = 2048 // sizes are reported in the input, not by SIGWINCH
)

const maxSeq = 64 // longer than any sequence followed here

func newGuestModes() *guestModes { return &guestModes{private: map[int]bool{}} }

// feed reads the program's output.
func (g *guestModes) feed(p []byte) {
	for _, b := range p {
		switch {
		case b == 0x1b:
			g.seq = append(g.seq[:0], b)
		case len(g.seq) == 0:
		case len(g.seq) == 1:
			if b != '[' {
				g.seq = g.seq[:0] // not a CSI sequence
				continue
			}
			g.seq = append(g.seq, b)
		case b >= 0x40 && b <= 0x7e:
			g.apply(string(g.seq[2:]), b)
			g.seq = g.seq[:0]
		case b < 0x20 || len(g.seq) >= maxSeq:
			g.seq = g.seq[:0]
		default:
			g.seq = append(g.seq, b)
		}
	}
}

func (g *guestModes) apply(params string, final byte) {
	switch final {
	case 'h', 'l':
		list, ok := strings.CutPrefix(params, "?")
		if !ok {
			return
		}
		for _, s := range strings.Split(list, ";") {
			if n, err := strconv.Atoi(s); err == nil && n != modeSyncDraw {
				g.private[n] = final == 'h'
			}
		}
	case 'u':
		switch {
		case strings.HasPrefix(params, ">"), strings.HasPrefix(params, "="):
			g.keyboard = params
		case strings.HasPrefix(params, "<"):
			g.keyboard = ""
		}
	case 'm':
		if strings.HasPrefix(params, ">4") {
			g.modify = params
		}
	case 'q':
		if strings.HasSuffix(params, " ") {
			g.cursor = params
		}
	}
}

func (g *guestModes) inBand() bool { return g.private[modeInBand] }

// replay is what a new window needs to be as the program left the last one.
func (g *guestModes) replay() string {
	var b strings.Builder
	if g.private[modeAltScreen] {
		fmt.Fprintf(&b, "\x1b[?%dh", modeAltScreen)
	}
	b.WriteString("\x1b[2J\x1b[H")
	for _, n := range g.sorted() {
		if n == modeAltScreen {
			continue
		}
		b.WriteString(setMode(n, g.private[n]))
	}
	if g.keyboard != "" {
		b.WriteString("\x1b[" + g.keyboard + "u")
	}
	if g.modify != "" {
		b.WriteString("\x1b[" + g.modify + "m")
	}
	if g.cursor != "" {
		b.WriteString("\x1b[" + g.cursor + "q")
	}
	return b.String()
}

// undo turns off what the program left on: nothing after a clean exit, but a
// killed program can't clean up, and a window it's taken from never sees it.
func (g *guestModes) undo() string {
	var b strings.Builder
	if g.keyboard != "" {
		b.WriteString("\x1b[<u")
	}
	if g.modify != "" && g.modify != ">4" && g.modify != ">4;0" {
		b.WriteString("\x1b[>4;0m")
	}
	if g.cursor != "" && g.cursor != "0 " && g.cursor != " " {
		b.WriteString("\x1b[0 q")
	}
	for _, n := range g.sorted() {
		// on by default: the cursor and wrapping; everything else is off
		if usual := n == modeCursor || n == modeAutowrap; g.private[n] != usual && n != modeAltScreen {
			b.WriteString(setMode(n, usual))
		}
	}
	if g.private[modeAltScreen] {
		b.WriteString(setMode(modeAltScreen, false))
	}
	return b.String()
}

func (g *guestModes) sorted() []int {
	ns := make([]int, 0, len(g.private))
	for n := range g.private {
		ns = append(ns, n)
	}
	slices.Sort(ns)
	return ns
}

func setMode(n int, on bool) string {
	if on {
		return fmt.Sprintf("\x1b[?%dh", n)
	}
	return fmt.Sprintf("\x1b[?%dl", n)
}

// Lend notes that another program is about to use the terminal.
func (s *Server) Lend() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.guest = newGuestModes()
}

// Reclaim notes that the program ended. It returns the codes that turn off
// what it left on, to write to the terminal.
func (s *Server) Reclaim() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.guest == nil {
		return ""
	}
	undo := s.guest.undo()
	s.guest = nil
	return undo
}

// redrawPause lets a program notice the first of two size changes.
const redrawPause = 100 * time.Millisecond

// Redraw makes the program using the terminal draw everything again, for a
// window that just attached: its size changes for a moment.
func (s *Server) Redraw() {
	s.mu.Lock()
	z := s.size
	s.mu.Unlock()
	if z.Rows < 2 {
		return
	}
	less := z
	less.Rows--
	less.Y -= z.Y / z.Rows
	s.applySize(less)
	time.Sleep(redrawPause)
	// the window may have been resized meanwhile
	s.mu.Lock()
	z = s.size
	s.mu.Unlock()
	s.applySize(z)
}
