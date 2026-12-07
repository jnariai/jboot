package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/jnariai/jboot/internal/run"
	"github.com/jnariai/jboot/internal/step"
)

// The prompts are drawn in the style of Laravel Prompts: each one is a box
// with its title in the top border. The active prompt's title is in the
// accent colour; once answered the box turns gray and holds only the
// answer, so the scrollback reads as a list of questions and answers. An
// invalid answer turns the box yellow, a cancelled prompt red.

// formState is where a prompt is in its life.
type formState int

const (
	active formState = iota
	submitted
	cancelled
)

// boxWidth is the total width of a box on a terminal termWidth columns wide
// (0 when not known yet).
func boxWidth(termWidth int) int {
	if termWidth <= 0 {
		return 64
	}
	return min(max(termWidth-2, 30), 72)
}

// box draws lines inside a frame w columns wide, with title in the top
// border and footer, if any, in the bottom one. Lines that don't fit are
// cut with "…".
func box(w int, title string, lines []string, footer string, border, titleStyle, footerStyle lipgloss.Style) string {
	inner := w - 4
	title = ansi.Truncate(title, inner-2, "…")
	var b strings.Builder
	b.WriteString(" " + border.Render("┌ ") + titleStyle.Render(title) +
		border.Render(" "+strings.Repeat("─", max(0, inner-lipgloss.Width(title)))+"┐") + "\n")
	for _, l := range lines {
		l = ansi.Truncate(l, inner, "…")
		b.WriteString(" " + border.Render("│ ") + l + strings.Repeat(" ", max(0, inner-lipgloss.Width(l))) + border.Render(" │") + "\n")
	}
	if footer != "" {
		footer = ansi.Truncate(footer, inner-2, "…")
		b.WriteString(" " + border.Render("└"+strings.Repeat("─", max(0, inner-lipgloss.Width(footer)))+" ") +
			footerStyle.Render(footer) + border.Render(" ┘") + "\n")
	} else {
		b.WriteString(" " + border.Render("└"+strings.Repeat("─", w-2)+"┘") + "\n")
	}
	return b.String()
}

// frame draws a prompt's box in the colours of its state; problem (an
// invalid answer) turns an active box yellow.
func (s styles) frame(w int, state formState, problem bool, title string, lines []string, footer string) string {
	switch {
	case state == submitted:
		for i, l := range lines {
			lines[i] = s.muted.Render(ansi.Strip(l))
		}
		return box(w, title, lines, footer, s.muted, s.muted, s.muted)
	case state == cancelled:
		return box(w, title, lines, footer, s.outcome[step.Failed], s.outcome[step.Failed], s.muted)
	case problem:
		return box(w, title, lines, footer, s.warn, s.warn, s.muted)
	}
	return box(w, title, lines, footer, s.muted, s.accent, s.muted)
}

// hint is the gray line under an active prompt.
func (s styles) hint(text string) string { return s.muted.Render("   "+text) + "\n" }

func (s styles) cancelledLine() string { return s.outcome[step.Failed].Render("   Cancelled.") + "\n" }

// keys every prompt shares.
func isQuit(k tea.KeyMsg) bool { return k.String() == "ctrl+c" || k.String() == "esc" }

// ---------------------------------------------------------------- checklist

const checklistTitle = "What should jboot set up?"

// checklistModel is the multi-select of the visible Steps, listed under
// their Group headings. Nothing is ticked to begin with. A Step that a ticked
// one Requires is shown as "required by …" right away, so the user sees what
// the Selection will hold before submitting.
type checklistModel struct {
	st     styles
	items  []run.ChecklistItem
	chosen []bool
	cursor int // an index into items; headings can't be focused
	width  int
	state  formState
}

func newChecklist(st styles, items []run.ChecklistItem) *checklistModel {
	return &checklistModel{st: st, items: items, chosen: make([]bool, len(items))}
}

func (m *checklistModel) Init() tea.Cmd   { return nil }
func (m *checklistModel) done() formState { return m.state }

func (m *checklistModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case tea.KeyMsg:
		if isQuit(msg) {
			m.state = cancelled
			return m, tea.Quit
		}
		n := len(m.items)
		switch msg.String() {
		case "up", "k", "shift+tab":
			m.cursor = (m.cursor + n - 1) % max(n, 1)
		case "down", "j", "tab":
			m.cursor = (m.cursor + 1) % max(n, 1)
		case "home", "g":
			m.cursor = 0
		case "end", "G":
			m.cursor = max(n-1, 0)
		case " ", "x":
			if n > 0 {
				m.chosen[m.cursor] = !m.chosen[m.cursor]
			}
		case "a":
			all := len(m.ids()) == n
			for i := range m.chosen {
				m.chosen[i] = !all
			}
		case "enter":
			m.state = submitted
			return m, tea.Quit
		}
	}
	return m, nil
}

// ids are the ticked Steps' IDs, in checklist order.
func (m *checklistModel) ids() []string {
	var out []string
	for i, it := range m.items {
		if m.chosen[i] {
			out = append(out, it.Info.ID)
		}
	}
	return out
}

// required maps each unticked item that a ticked one Requires, directly or
// through others, to the title of the first ticked item that needs it.
func (m *checklistModel) required() map[int]string {
	index := make(map[string]int, len(m.items))
	for i, it := range m.items {
		index[it.Info.ID] = i
	}
	out := map[int]string{}
	for i, it := range m.items {
		if !m.chosen[i] {
			continue
		}
		seen := map[string]bool{}
		var visit func(ids []string)
		visit = func(ids []string) {
			for _, id := range ids {
				j, ok := index[id]
				if !ok || seen[id] { // hidden Steps (base) aren't listed
					continue
				}
				seen[id] = true
				if _, set := out[j]; !set && !m.chosen[j] {
					out[j] = it.Info.Title
				}
				visit(m.items[j].Info.Requires)
			}
		}
		visit(it.Info.Requires)
	}
	return out
}

func (m *checklistModel) View() string {
	st, w := m.st, boxWidth(m.width)
	needed := m.required()
	if m.state == submitted {
		var titles, extra []string
		for i, it := range m.items {
			if m.chosen[i] {
				titles = append(titles, it.Info.Title)
			} else if _, ok := needed[i]; ok {
				extra = append(extra, it.Info.Title)
			}
		}
		answer := strings.Join(titles, ", ")
		if answer == "" {
			answer = "Nothing"
		}
		if len(extra) > 0 {
			answer += " (+ " + strings.Join(extra, ", ") + ")"
		}
		return st.frame(w, submitted, false, checklistTitle, []string{answer}, "") + "\n"
	}
	titleWidth := 0
	for _, it := range m.items {
		titleWidth = max(titleWidth, lipgloss.Width(it.Info.Title))
	}
	var lines []string
	group := ""
	for i, it := range m.items {
		if g := it.Info.Group; g != "" && g != group {
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, st.bold.Render(g))
			group = g
		}
		lines = append(lines, m.line(i, it, titleWidth, needed))
	}
	footer := fmt.Sprintf("%d selected", len(m.ids()))
	if len(needed) > 0 {
		footer += fmt.Sprintf(" · %d required", len(needed))
	}
	out := st.frame(w, m.state, false, checklistTitle, lines, footer)
	if m.state == cancelled {
		return out + st.cancelledLine()
	}
	return out + st.hint("space select · a all · enter continue · esc quit")
}

// line is one Step of the checklist: cursor, tick, title, and the
// description, after "required by …" when a ticked Step Requires it and
// "already set up" when the pre-check found it so.
func (m *checklistModel) line(i int, it run.ChecklistItem, titleWidth int, needed map[int]string) string {
	st := m.st
	cursor, mark := "  ", st.muted.Render("◻")
	if i == m.cursor && m.state == active {
		cursor = st.accent.Render("›") + " "
	}
	by, isNeeded := needed[i]
	switch {
	case m.chosen[i]:
		mark = st.accent.Render("◼")
	case isNeeded:
		mark = st.muted.Render("◼")
	}
	title := it.Info.Title + strings.Repeat(" ", titleWidth-lipgloss.Width(it.Info.Title))
	var tags []string
	if isNeeded {
		tags = append(tags, st.accent.Render("required by "+by))
	}
	if it.AlreadySetUp {
		tags = append(tags, st.outcome[step.AlreadyDone].Render("already set up"))
	}
	tags = append(tags, st.muted.Render(it.Info.Description))
	return cursor + mark + " " + title + "  " + strings.Join(tags, st.muted.Render(" · "))
}

// ---------------------------------------------------------------- questions

// askModel asks the Step Option questions one at a time: a
// Yes/No toggle for a bool Option, a text input for a string one. Each is
// prefilled with the Question's Value; required strings can't be left
// empty.
type askModel struct {
	st    styles
	qs    []run.Question
	i     int
	bools []bool
	texts [][]rune
	pos   int // the text cursor, in runes
	err   string
	width int
	state formState
}

func newAsk(st styles, qs []run.Question) *askModel {
	m := &askModel{st: st, qs: qs, bools: make([]bool, len(qs)), texts: make([][]rune, len(qs))}
	for i, q := range qs {
		m.bools[i] = q.Value == "true"
		m.texts[i] = []rune(q.Value)
	}
	if len(qs) > 0 {
		m.pos = len(m.texts[0])
	} else {
		m.state = submitted
	}
	return m
}

func (m *askModel) done() formState { return m.state }

func (m *askModel) Init() tea.Cmd {
	if m.state == submitted {
		return tea.Quit
	}
	return nil
}

func (m *askModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case tea.KeyMsg:
		if m.state != active {
			return m, nil
		}
		if isQuit(msg) {
			m.state = cancelled
			return m, tea.Quit
		}
		if m.qs[m.i].Option.Kind == step.KindBool {
			return m, m.boolKey(msg)
		}
		return m, m.textKey(msg)
	}
	return m, nil
}

func (m *askModel) boolKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "left", "right", "h", "l", "tab", "shift+tab", "up", "down", " ":
		m.bools[m.i] = !m.bools[m.i]
	case "y", "Y":
		m.bools[m.i] = true
	case "n", "N":
		m.bools[m.i] = false
	case "enter":
		return m.next()
	}
	return nil
}

func (m *askModel) textKey(k tea.KeyMsg) tea.Cmd {
	t := m.texts[m.i]
	switch k.Type {
	case tea.KeyRunes, tea.KeySpace:
		t = append(t[:m.pos], append(append([]rune{}, k.Runes...), t[m.pos:]...)...)
		m.pos += len(k.Runes)
	case tea.KeyBackspace:
		if m.pos > 0 {
			t = append(t[:m.pos-1], t[m.pos:]...)
			m.pos--
		}
	case tea.KeyDelete:
		if m.pos < len(t) {
			t = append(t[:m.pos], t[m.pos+1:]...)
		}
	case tea.KeyLeft:
		m.pos = max(0, m.pos-1)
	case tea.KeyRight:
		m.pos = min(len(t), m.pos+1)
	case tea.KeyHome, tea.KeyCtrlA:
		m.pos = 0
	case tea.KeyEnd, tea.KeyCtrlE:
		m.pos = len(t)
	case tea.KeyCtrlU:
		t, m.pos = t[m.pos:], 0
	case tea.KeyEnter:
		if m.qs[m.i].Option.Required {
			if err := required(string(t)); err != nil {
				m.err = err.Error()
				return nil
			}
		}
		return m.next()
	default:
		return nil
	}
	m.texts[m.i] = t
	m.err = ""
	return nil
}

// next moves on to the next question, or ends the form after the last.
func (m *askModel) next() tea.Cmd {
	m.err = ""
	m.i++
	if m.i == len(m.qs) {
		m.state = submitted
		return tea.Quit
	}
	m.pos = len(m.texts[m.i])
	return nil
}

// answers are the answers by Step ID and Option Key; strings are trimmed.
func (m *askModel) answers() map[string]map[string]string {
	out := map[string]map[string]string{}
	for i, q := range m.qs {
		if out[q.StepID] == nil {
			out[q.StepID] = map[string]string{}
		}
		if q.Option.Kind == step.KindBool {
			out[q.StepID][q.Option.Key] = fmt.Sprint(m.bools[i])
		} else {
			out[q.StepID][q.Option.Key] = strings.TrimSpace(string(m.texts[i]))
		}
	}
	return out
}

func (m *askModel) View() string {
	st, w := m.st, boxWidth(m.width)
	var b strings.Builder
	for i := 0; i < m.i && i < len(m.qs); i++ {
		b.WriteString(st.frame(w, submitted, false, m.qs[i].Option.Question, []string{m.answer(i)}, m.qs[i].StepTitle) + "\n")
	}
	if m.i >= len(m.qs) {
		return b.String()
	}
	q := m.qs[m.i]
	var line string
	if q.Option.Kind == step.KindBool {
		line = m.toggle()
	} else {
		line = m.input()
	}
	b.WriteString(st.frame(w, m.state, m.err != "", q.Option.Question, []string{line}, q.StepTitle))
	switch {
	case m.state == cancelled:
		b.WriteString(st.cancelledLine())
	case m.err != "":
		b.WriteString(st.warn.Render("   ⚠ "+m.err) + "\n")
	case q.Option.Kind == step.KindBool:
		b.WriteString(st.hint("←→ or y/n · enter continue · esc quit"))
	default:
		b.WriteString(st.hint("enter continue · esc quit"))
	}
	return b.String()
}

// answer is question i's answer as shown once it is submitted.
func (m *askModel) answer(i int) string {
	if m.qs[i].Option.Kind == step.KindBool {
		if m.bools[i] {
			return "Yes"
		}
		return "No"
	}
	if s := strings.TrimSpace(string(m.texts[i])); s != "" {
		return s
	}
	return "(empty)"
}

func (m *askModel) toggle() string {
	st := m.st
	on := func(s string) string { return st.outcome[step.Done].Render("●") + " " + s }
	off := func(s string) string { return st.muted.Render("○ " + s) }
	sep := st.muted.Render(" / ")
	if m.bools[m.i] {
		return on("Yes") + sep + off("No")
	}
	return off("Yes") + sep + on("No")
}

// input is the text being edited with its cursor. Without colours the
// cursor can't be shown in reverse video, so it is drawn as a character.
func (m *askModel) input() string {
	t := m.texts[m.i]
	if m.st.plain {
		if m.pos == len(t) {
			return string(t) + "█"
		}
		return string(t[:m.pos]) + "|" + string(t[m.pos:])
	}
	cur := " "
	rest := ""
	if m.pos < len(t) {
		cur, rest = string(t[m.pos]), string(t[m.pos+1:])
	}
	return string(t[:m.pos]) + m.st.cursor.Render(cur) + rest
}
