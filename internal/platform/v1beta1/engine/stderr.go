package engine

import (
	"bytes"
	"io"
	"sync"
)

// lineWriter writes to w one whole line at a time, each prefixed, so the
// output of components running at once does not interleave within a line.
// Lines of every lineWriter sharing mu are serialized.
type lineWriter struct {
	w      io.Writer
	mu     *sync.Mutex
	prefix []byte

	bufMu sync.Mutex
	buf   []byte
}

func newLineWriter(w io.Writer, mu *sync.Mutex, prefix string) *lineWriter {
	return &lineWriter{w: w, mu: mu, prefix: []byte(prefix)}
}

// Write buffers p and writes every complete line.
func (l *lineWriter) Write(p []byte) (int, error) {
	l.bufMu.Lock()
	defer l.bufMu.Unlock()
	l.buf = append(l.buf, p...)
	idx := bytes.LastIndexByte(l.buf, '\n')
	if idx < 0 {
		return len(p), nil
	}
	lines := l.buf[:idx+1]
	if err := l.emit(lines); err != nil {
		return 0, err
	}
	l.buf = append(l.buf[:0], l.buf[idx+1:]...)
	return len(p), nil
}

// Flush writes a partial last line, ending it with a newline.
func (l *lineWriter) Flush() {
	l.bufMu.Lock()
	defer l.bufMu.Unlock()
	if len(l.buf) == 0 {
		return
	}
	_ = l.emit(append(l.buf, '\n'))
	l.buf = l.buf[:0]
}

// emit writes complete lines, each prefixed, as one write.
func (l *lineWriter) emit(lines []byte) error {
	var out bytes.Buffer
	for line := range bytes.Lines(lines) {
		out.Write(l.prefix)
		out.Write(line)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := l.w.Write(out.Bytes())
	return err
}
