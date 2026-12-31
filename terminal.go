package main

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/Srindot/whatsapp-tui/internal/termimg"
	"github.com/Srindot/whatsapp-tui/internal/ui"
)

// terminal decides who uses the app's terminal: the app itself, another
// program it runs (nvim, yazi, mpv), or nobody while no window is attached.
//
// Programs run outside Bubble Tea's event loop (tea.ExecProcess blocks it),
// so messages keep arriving behind them and a window can close and come back
// while one is open.
type terminal struct {
	app    screenOwner
	in     *os.File
	out    *termimg.Output // the app's drawing, held back while a program is open
	window windowServer    // nil when running in the foreground

	mu       sync.Mutex
	detached bool // no window is attached
	released bool // the app has let go of the terminal
	running  *guest
	stopping bool
}

// screenOwner is the *tea.Program.
type screenOwner interface {
	ReleaseTerminal() error
	RestoreTerminal() error
}

// windowServer is the *daemon.Server.
type windowServer interface {
	Lend()
	Reclaim() string
	Redraw()
}

// guest is the program that has the terminal.
type guest struct {
	cmd  *exec.Cmd
	save func()
	done chan struct{} // closed when it ended
}

// settle gives the terminal to whoever should have it now. Releasing it
// twice would make Bubble Tea forget how to restore it. Call it with mu held.
func (t *terminal) settle() error {
	free := t.detached || t.running != nil || t.stopping
	switch {
	case free && !t.released:
		if err := t.app.ReleaseTerminal(); err != nil {
			return err
		}
	case !free && t.released:
		if err := t.app.RestoreTerminal(); err != nil {
			return err
		}
	}
	t.released = free
	return nil
}

// Run is ui.Options.Run.
func (t *terminal) Run(cmd *exec.Cmd, save func()) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopping {
		return ui.ErrStopping
	}
	if t.running != nil {
		return errors.New("another program is open")
	}
	g := &guest{cmd: cmd, save: save, done: make(chan struct{})}
	t.running = g
	defer close(g.done)
	err := t.settle()
	if err == nil {
		err = t.lend(cmd)
	}
	t.running = nil
	if t.stopping {
		return ui.ErrStopping // and leave the terminal alone
	}
	return errors.Join(err, t.settle())
}

// lend runs cmd in the terminal. mu is held, except while it waits.
func (t *terminal) lend(cmd *exec.Cmd) error {
	t.out.Hold()
	defer t.out.Resume()
	if t.window != nil {
		t.window.Lend()
		defer func() { _, _ = t.out.File.WriteString(t.window.Reclaim()) }()
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = t.in, t.out.File, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	t.mu.Unlock()
	defer t.mu.Lock()
	return cmd.Wait()
}

// Attach is called when a window attached.
func (t *terminal) Attach() {
	t.mu.Lock()
	t.detached = false
	open := t.running != nil
	_ = t.settle()
	t.mu.Unlock()
	if open {
		t.window.Redraw()
	}
}

// Detach is called when the window went away. With no window attached,
// Bubble Tea lets go of the terminal: its renderer otherwise wakes 60 times a
// second for nothing. The app, and a program that's open, keep running.
func (t *terminal) Detach() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.detached = true
	_ = t.settle()
}

// Busy reports whether a program has the terminal.
func (t *terminal) Busy() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.running != nil
}

// stopGrace is how long a program gets to end before it's killed.
const stopGrace = 3 * time.Second

// Stop ends the open program, if any, and runs no more of them. Once it
// returns, what the program saved can be read.
func (t *terminal) Stop() {
	t.mu.Lock()
	t.stopping = true
	g := t.running
	t.mu.Unlock()
	if g == nil {
		return
	}
	if g.save != nil {
		g.save()
	}
	_ = g.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-g.done:
	case <-time.After(stopGrace):
		_ = g.cmd.Process.Kill()
		<-g.done
	}
}
