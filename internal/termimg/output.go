package termimg

import (
	"os"
	"sync"
)

// Output is the terminal, shared by the screen renderer and the image
// writer: each write goes out whole, so an image sent from a background
// goroutine never lands in the middle of a frame (which garbles both).
//
// While another program has the terminal (Hold), nothing is written: an
// image would land in the middle of its screen.
type Output struct {
	*os.File
	mu   sync.Mutex
	held bool
	buf  []byte // written while held
}

// NewOutput wraps f.
func NewOutput(f *os.File) *Output { return &Output{File: f} }

// Hold keeps what's written from now on until Resume.
func (o *Output) Hold() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.held = true
}

// Resume writes what was held, and stops holding.
func (o *Output) Resume() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.held = false
	if len(o.buf) > 0 {
		_, _ = o.File.Write(o.buf)
		o.buf = nil
	}
}

func (o *Output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.held {
		o.buf = append(o.buf, p...)
		return len(p), nil
	}
	return o.File.Write(p)
}

func (o *Output) WriteString(s string) (int, error) { return o.Write([]byte(s)) }
