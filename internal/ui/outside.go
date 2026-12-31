package ui

import (
	"errors"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
)

// Other programs (yazi, mpv, your editor) take over the terminal while the
// app keeps working behind them: see Options.Run.

// outsideDoneMsg delivers a program's result once the app has the terminal
// back.
type outsideDoneMsg struct {
	msg tea.Msg
	err error
}

// runOutside gives the terminal to cmd. done turns how it ended into the
// message to handle; save is as in Options.Run.
func (m *Model) runOutside(cmd *exec.Cmd, save func(), done func(error) tea.Msg) tea.Cmd {
	run := m.runProgram
	if run == nil {
		return func() tea.Msg { return done(errors.New("running other programs isn't available")) }
	}
	m.outside = true
	return func() tea.Msg {
		err := run(cmd, save)
		return outsideDoneMsg{msg: done(err), err: err}
	}
}

// backFromOutside handles a program's result; the chat behind it is in view
// again, so what arrived there meanwhile is read now.
func (m Model) backFromOutside(done outsideDoneMsg) (tea.Model, tea.Cmd) {
	if errors.Is(done.err, ErrStopping) {
		return m, nil
	}
	m.outside = false
	next, cmd := m.update1(done.msg)
	nm := next.(Model)
	return nm, tea.Batch(cmd, nm.markSeen())
}
