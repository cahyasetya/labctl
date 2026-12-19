package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cahyasetya/labctl/internal/catalog"
)

const maxLogLines = 5000

// logView shows the log of one service.
type logView struct {
	id      int
	service string
	ctx     context.Context
	cancel  context.CancelFunc
	source  <-chan string
	lines   []string
	back    int // lines scrolled back from the newest; 0 follows the log
	ended   bool
	err     error
}

type logMsg struct {
	id     int
	source <-chan string // set by the first message
	lines  []string
	ended  bool
	err    error
}

func newLogView(id int, service string) *logView {
	ctx, cancel := context.WithCancel(context.Background())
	return &logView{id: id, service: service, ctx: ctx, cancel: cancel}
}

func (l *logView) open(client Client, s catalog.Service) tea.Cmd {
	id, ctx := l.id, l.ctx
	return func() tea.Msg {
		source, err := client.Logs(ctx, s)
		return logMsg{id: id, source: source, err: err}
	}
}

// next waits for a line, then takes whatever else is already there.
func (l *logView) next() tea.Msg {
	line, ok := <-l.source
	msg := logMsg{id: l.id, ended: !ok}
	for ok {
		msg.lines = append(msg.lines, clean(line))
		if len(msg.lines) >= 1000 {
			break
		}
		select {
		case line, ok = <-l.source:
			msg.ended = !ok
		default:
			return msg
		}
	}
	return msg
}

// clean removes colour codes and control characters that would break the screen.
func clean(line string) string {
	line = strings.ReplaceAll(ansi.Strip(line), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, line)
}

func (l *logView) receive(msg logMsg) tea.Cmd {
	if msg.source != nil {
		l.source = msg.source
	}
	l.err, l.ended = msg.err, msg.ended
	l.lines = append(l.lines, msg.lines...)
	if l.back > 0 {
		l.back += len(msg.lines) // stay on the same lines
	}
	if extra := len(l.lines) - maxLogLines; extra > 0 {
		l.lines = append([]string(nil), l.lines[extra:]...)
	}
	l.scroll(0)
	if l.ended || l.err != nil {
		return nil
	}
	return l.next
}

func (l *logView) scroll(by int) {
	l.back = max(min(l.back+by, len(l.lines)-1), 0)
}

func (l *logView) key(key string, rows int) {
	switch key {
	case "up", "k":
		l.scroll(1)
	case "down", "j":
		l.scroll(-1)
	case "pgup", "b":
		l.scroll(rows)
	case "pgdown", "space", "f":
		l.scroll(-rows)
	case "home", "g":
		l.scroll(len(l.lines))
	case "end", "G":
		l.back = 0
	}
}

// visible returns the rows to show, wrapping long lines to the width.
func (l *logView) visible(width, rows int) []string {
	wrap := func(line string) []string {
		return strings.Split(ansi.Hardwrap(line, max(width, 1), true), "\n")
	}
	var out []string
	end := len(l.lines) - l.back
	for i := end - 1; i >= 0 && len(out) < rows; i-- {
		out = append(wrap(l.lines[i]), out...)
	}
	if len(out) >= rows {
		return out[len(out)-rows:]
	}
	// Near the start of the log there is room left for later lines.
	for i := end; i < len(l.lines) && len(out) < rows; i++ {
		out = append(out, wrap(l.lines[i])...)
	}
	return out[:min(len(out), rows)]
}
