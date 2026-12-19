package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/engine"
)

// maxSamples is how much history is kept: about 10 minutes.
const maxSamples = 600

// Green, yellow and red already say how a service is doing.
var graphStyle = lipgloss.NewStyle().Foreground(lipgloss.Cyan)

type sample struct {
	at time.Time
	engine.Usage
}

// allServices is the key of the history of all services together. The others are
// compose projects and, after containerKey, containers.
const (
	allServices  = ""
	containerKey = "container "
)

// record adds the newest usage to the history and drops what has stopped.
func (m Model) record(at time.Time, details map[string]engine.Details) {
	now := map[string]engine.Usage{}
	var total engine.Usage
	for _, s := range m.services {
		d := details[s.Project()]
		if d.Memory == 0 {
			continue // not running, or not known yet
		}
		now[s.Project()] = d.Usage
		total = total.Plus(d.Usage)
		for name, u := range d.Containers {
			if u.Memory > 0 {
				now[containerKey+name] = u
			}
		}
	}
	if total.Memory > 0 {
		now[allServices] = total
	}
	for key := range m.history {
		if _, ok := now[key]; !ok {
			delete(m.history, key)
		}
	}
	for key, u := range now {
		h := append(m.history[key], sample{at, u})
		if len(h) > maxSamples {
			h = slices.Clone(h[len(h)-maxSamples:])
		}
		m.history[key] = h
	}
}

// dashboard is the full-screen view of what services use.
type dashboard struct {
	service  *catalog.Service // shows its containers; nil shows every service
	selected string           // history key
	order    int              // index in orders
}

var orders = []struct {
	name string
	by   func(engine.Usage) float64 // nil keeps the usual order
}{
	{"name", nil},
	{"CPU", func(u engine.Usage) float64 { return u.CPU }},
	{"memory", func(u engine.Usage) float64 { return float64(u.Memory) }},
}

type dashboardRow struct{ key, name string }

// dashboardRows lists what can be selected. The first row is all of it together.
func (m Model) dashboardRows() []dashboardRow {
	first, rows := dashboardRow{allServices, "all services"}, []dashboardRow{}
	if s := m.dash.service; s != nil {
		first = dashboardRow{s.Project(), "all of it"}
		for name := range m.details[s.Project()].Containers {
			short := strings.TrimSuffix(strings.TrimPrefix(name, s.Project()+"-"), "-1")
			rows = append(rows, dashboardRow{containerKey + name, short})
		}
		slices.SortFunc(rows, func(a, b dashboardRow) int { return cmp.Compare(a.name, b.name) })
	} else {
		for _, s := range m.services {
			rows = append(rows, dashboardRow{s.Project(), s.Name})
		}
	}
	rows = slices.DeleteFunc(rows, func(r dashboardRow) bool { return len(m.history[r.key]) == 0 })
	if by := orders[m.dash.order].by; by != nil {
		slices.SortStableFunc(rows, func(a, b dashboardRow) int {
			return cmp.Compare(by(m.newest(b.key)), by(m.newest(a.key)))
		})
	}
	return append([]dashboardRow{first}, rows...)
}

func (m Model) newest(key string) engine.Usage {
	if h := m.history[key]; len(h) > 0 {
		return h[len(h)-1].Usage
	}
	return engine.Usage{}
}

// dashboardCursor is the selected row, or the first if that one has stopped.
func (m Model) dashboardCursor(rows []dashboardRow) int {
	return max(slices.IndexFunc(rows, func(r dashboardRow) bool { return r.key == m.dash.selected }), 0)
}

func (m Model) openDashboard() (tea.Model, tea.Cmd) {
	m.dash = &dashboard{}
	if len(m.services) > 0 {
		m.dash.selected = m.services[m.cursor].Project()
	}
	return m, nil
}

func dashboardKeys() []binding {
	move := func(by int) func(Model) (tea.Model, tea.Cmd) {
		return func(m Model) (tea.Model, tea.Cmd) {
			rows := m.dashboardRows()
			d := *m.dash
			d.selected = rows[max(min(m.dashboardCursor(rows)+by, len(rows)-1), 0)].key
			m.dash = &d
			return m, nil
		}
	}
	return []binding{
		{[]string{"up", "k"}, "[↑/↓] select", "select the row above; the graphs show the selected one", move(-1)},
		{[]string{"down", "j"}, "", "select the row below", move(1)},
		{[]string{"enter"}, "[enter] containers", "show the service's containers", func(m Model) (tea.Model, tea.Cmd) {
			rows := m.dashboardRows()
			key := rows[m.dashboardCursor(rows)].key
			for _, s := range m.services {
				if m.dash.service == nil && s.Project() == key {
					m.dash = &dashboard{service: &s, selected: key, order: m.dash.order}
				}
			}
			return m, nil
		}},
		{[]string{"o"}, "[o]rder", "order by name, CPU or memory", func(m Model) (tea.Model, tea.Cmd) {
			d := *m.dash
			d.order = (d.order + 1) % len(orders)
			m.dash = &d
			return m, nil
		}},
		{[]string{"q", "esc"}, "[q] back", "go back", func(m Model) (tea.Model, tea.Cmd) {
			if s := m.dash.service; s != nil && m.list == nil {
				m.dash = &dashboard{selected: s.Project(), order: m.dash.order}
			} else {
				m.dash = nil
			}
			return m, nil
		}},
	}
}

// anyRunning tells whether a service that the dashboard is about has containers.
func (m Model) anyRunning() bool {
	return slices.ContainsFunc(m.services, func(s catalog.Service) bool {
		_, ok := m.details[s.Project()]
		return ok && (m.dash.service == nil || m.dash.service.Name == s.Name)
	})
}

// graphs are in the order for two columns.
var graphs = []struct {
	title  string
	value  func(engine.Usage) float64
	format func(float64) string
	least  float64 // the scale goes up to at least this, so that noise stays small
}{
	{"CPU", func(u engine.Usage) float64 { return u.CPU }, percent, 5},
	{"Memory", func(u engine.Usage) float64 { return float64(u.Memory) }, bytesOf, 1 << 20},
	{"Network in", func(u engine.Usage) float64 { return float64(u.NetIn) }, perSecond, 1 << 10},
	{"Network out", func(u engine.Usage) float64 { return float64(u.NetOut) }, perSecond, 1 << 10},
	{"Disk read", func(u engine.Usage) float64 { return float64(u.DiskRead) }, perSecond, 1 << 10},
	{"Disk write", func(u engine.Usage) float64 { return float64(u.DiskWrite) }, perSecond, 1 << 10},
}

func percent(v float64) string   { return fmt.Sprintf("%.1f%%", v) }
func bytesOf(v float64) string   { return size(uint64(v)) }
func perSecond(v float64) string { return size(uint64(v)) + "/s" }

func (m Model) renderDashboard() string {
	rows := m.dashboardRows()
	cursor := m.dashboardCursor(rows)
	width := max(m.width, 60)
	title := "labctl dashboard"
	if s := m.dash.service; s != nil {
		title += "  " + s.Name
	}
	var b strings.Builder
	b.WriteString(bold.Render(title))
	if u := m.newest(rows[0].key); u.Cores > 0 {
		b.WriteString(faint.Render(fmt.Sprintf("  %d cores, up to %s of memory for a container", u.Cores, size(u.MemoryLimit))))
	}
	b.WriteString("\n\n")
	footer := faint.Render(hints(dashboardKeys())) + "\n"
	if len(m.history[rows[0].key]) == 0 {
		text := "Nothing is running. Go back and press s to start a service."
		if m.anyRunning() {
			text = "Waiting for numbers from Docker. It has none while a container that shares its network with the others is stopped."
		}
		b.WriteString(lipgloss.NewStyle().Width(width).Render(text) + "\n\n")
		return b.String() + footer
	}

	// Three columns put each pair of graphs above each other.
	columns, order := 2, []int{0, 1, 2, 3, 4, 5}
	if width >= 110 {
		columns, order = 3, []int{0, 2, 4, 1, 3, 5}
	}
	lines := len(order) / columns
	// Besides the graphs and the table's rows there are 7 lines, and 2 for each
	// line of graphs: its title and the space below.
	const fixed = 7
	shown := min(len(rows), max(m.height-fixed-4*lines, 3))
	height := max(min((m.height-fixed-2*lines-shown)/lines, 12), 1)

	history := m.history[rows[cursor].key]
	graphWidth := (width - 2*(columns-1)) / columns
	history = history[max(len(history)-2*graphWidth, 0):]
	for i := 0; i < len(order); i += columns {
		var blocks []string
		for c, g := range order[i : i+columns] {
			block := m.renderGraph(g, history, graphWidth, height)
			if c > 0 {
				block = lipgloss.NewStyle().PaddingLeft(2).Render(block)
			}
			blocks = append(blocks, block)
		}
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, blocks...) + "\n\n")
	}

	span := history[len(history)-1].at.Sub(history[0].at).Round(time.Second)
	fmt.Fprintf(&b, "%s\n", faint.Render(fmt.Sprintf("Graphs: %s, last %s. Ordered by %s.", rows[cursor].name, span, orders[m.dash.order].name)))
	const format = "%-16s %7s %6s %8s %8s %8s %8s %5s"
	b.WriteString(faint.Render("  "+fmt.Sprintf(format, "NAME", "CPU", "MEM", "NET IN", "NET OUT", "READ", "WRITE", "PROCS")) + "\n")
	start := max(min(cursor-shown/2, len(rows)-shown), 0)
	for i, r := range rows[start : start+shown] {
		u, mark := m.newest(r.key), "  "
		in, out := "-", "-"
		if u.Network {
			in, out = perSecond(float64(u.NetIn)), perSecond(float64(u.NetOut))
		}
		line := fmt.Sprintf(format, ansi.Truncate(r.name, 16, "…"), percent(u.CPU), size(u.Memory), in, out,
			perSecond(float64(u.DiskRead)), perSecond(float64(u.DiskWrite)), fmt.Sprint(u.Processes))
		if start+i == cursor {
			mark, line = "> ", bold.Render(line)
		}
		b.WriteString(mark + line + "\n")
	}
	return b.String() + "\n" + footer
}

// renderGraph draws one graph below a title with its newest and highest value.
func (m Model) renderGraph(i int, history []sample, width, height int) string {
	g := graphs[i]
	values := make([]float64, len(history))
	for i, s := range history {
		values[i] = g.value(s.Usage)
	}
	highest := slices.Max(values)
	left := g.title + "  " + bold.Render(g.format(values[len(values)-1]))
	right := faint.Render("highest " + g.format(highest))
	if !history[len(history)-1].Network && strings.HasPrefix(g.title, "Network") {
		left, right = g.title+"  "+faint.Render("uses another container's"), ""
	}
	gap := max(width-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
	title := ansi.Truncate(left+strings.Repeat(" ", gap)+right, width, "")
	return title + "\n" + graphStyle.Render(strings.Join(area(values, width, height, max(highest, g.least)), "\n"))
}

// Braille dots from the bottom up, for the left and right half of a character.
var dots = [2][4]rune{{0x40, 0x04, 0x02, 0x01}, {0x80, 0x20, 0x10, 0x08}}

// area draws values as a filled graph that ends at the right. Each character
// has two values next to each other and four steps of height. The lowest dot is
// always there, to tell 0 from no value.
func area(values []float64, width, height int, top float64) []string {
	values = values[max(len(values)-2*width, 0):]
	empty := 2*width - len(values)
	rows := make([]string, height)
	for row := range rows {
		line := make([]rune, width)
		below := 4 * (height - 1 - row)
		for x := range line {
			line[x] = ' '
			for half := range 2 {
				i := 2*x + half - empty
				if i < 0 {
					continue
				}
				filled := max(int(values[i]/top*float64(4*height)+0.5), 1) - below
				for step := range max(min(filled, 4), 0) {
					if line[x] == ' ' {
						line[x] = 0x2800
					}
					line[x] |= dots[half][step]
				}
			}
		}
		rows[row] = string(line)
	}
	return rows
}
