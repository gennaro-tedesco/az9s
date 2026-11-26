package main

import (
	"cmp"
	"fmt"
	"path"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/x/ansi"
)

var gutterStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))

type pager struct {
	vp        viewport.Model
	input     textinput.Model
	header    string
	gutter    viewport.GutterFunc
	numbers   bool
	searching bool
	query     string
	matches   int
}

func newPager(header, content string, width, height int) *pager {
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\t", "    ")
	vp := viewport.New(viewport.WithWidth(width), viewport.WithHeight(height))
	vp.SetContent(content)
	vp.HighlightStyle = lipgloss.NewStyle().Background(col(theme.Highlight))
	vp.SelectedHighlightStyle = lipgloss.NewStyle().Background(col(theme.Selected)).Foreground(col(theme.TitleFG))
	p := &pager{vp: vp, input: textinput.New(), header: header, gutter: lineNumbers(strings.Count(content, "\n") + 1), numbers: true}
	p.input.Prompt = "/"
	p.vp.LeftGutterFunc = p.gutter
	return p
}

func lineNumbers(total int) viewport.GutterFunc {
	width := len(strconv.Itoa(total))
	blank := gutterStyle.Render(strings.Repeat(" ", width) + " │ ")
	return func(c viewport.GutterContext) string {
		if c.Soft || c.Index >= c.TotalLines {
			return blank
		}
		return gutterStyle.Render(fmt.Sprintf("%*d │ ", width, c.Index+1))
	}
}

func (p *pager) setSize(width, height int) {
	p.vp.SetWidth(width)
	p.vp.SetHeight(height)
}

func (p *pager) update(msg tea.Msg) tea.Cmd {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		var cmd tea.Cmd
		if p.searching {
			p.input, cmd = p.input.Update(msg)
		} else {
			p.vp, cmd = p.vp.Update(msg)
		}
		return cmd
	}
	if p.searching {
		switch key.String() {
		case "enter":
			p.searching = false
			p.input.Blur()
			p.search(p.input.Value())
			return nil
		case "esc":
			p.searching = false
			p.input.Blur()
			return nil
		}
		var cmd tea.Cmd
		p.input, cmd = p.input.Update(msg)
		return cmd
	}
	switch key.String() {
	case "/":
		p.searching = true
		p.input.SetValue(p.query)
		p.input.CursorEnd()
		return p.input.Focus()
	case "n":
		p.vp.HighlightNext()
	case "N":
		p.vp.HighlightPrevious()
	case "w":
		p.vp.SoftWrap = !p.vp.SoftWrap
	case "l":
		p.numbers = !p.numbers
		p.vp.LeftGutterFunc = viewport.NoGutter
		if p.numbers {
			p.vp.LeftGutterFunc = p.gutter
		}
	case "g":
		p.vp.GotoTop()
	case "G":
		p.vp.GotoBottom()
	default:
		var cmd tea.Cmd
		p.vp, cmd = p.vp.Update(msg)
		return cmd
	}
	return nil
}

func (p *pager) search(query string) {
	p.clearSearch()
	if query == "" {
		return
	}
	p.query = query
	matches := ansiMatches(p.vp.GetContent(), query)
	p.matches = len(matches)
	p.vp.SetHighlights(matches)
}

func (p *pager) clearSearch() {
	p.query = ""
	p.matches = 0
	p.vp.ClearHighlights()
}

func (p *pager) view(title string) string {
	return titleStyle.Render(title) + "  " + rightStyle.Render(p.header) + "\n\n" + p.vp.View()
}

func (p *pager) status() string {
	switch {
	case p.searching:
		return p.input.View()
	case p.query != "":
		return rightStyle.Render(fmt.Sprintf("%d matches for %q · n/N next/prev · esc clear", p.matches, p.query))
	}
	return rightStyle.Render("/ search · n/N · w wrap · l lines · ←/→ · g/G · o portal · y copy · esc back")
}

func ansiMatches(raw, query string) [][]int {
	var plain strings.Builder
	var offsets []int
	var state byte
	for pos := 0; pos < len(raw); {
		seq, _, n, newState := ansi.DecodeSequence(raw[pos:], state, nil)
		state = newState
		if !strings.HasPrefix(seq, "\x1b") {
			for i := range n {
				offsets = append(offsets, pos+i)
			}
			plain.WriteString(seq)
		}
		pos += n
	}
	text, q := strings.ToLower(plain.String()), strings.ToLower(query)
	if len(text) != len(offsets) {
		text, q = plain.String(), query
	}
	var matches [][]int
	for i := 0; i < len(text); {
		j := strings.Index(text[i:], q)
		if j < 0 {
			break
		}
		start, end := i+j, i+j+len(q)
		matches = append(matches, []int{offsets[start], offsets[end-1] + 1})
		i = end
	}
	return matches
}

func highlight(content, filename, contentType string, width int) string {
	mime := strings.TrimSpace(strings.Split(contentType, ";")[0])
	if strings.EqualFold(path.Ext(filename), ".md") || strings.Contains(mime, "markdown") {
		if r, err := glamour.NewTermRenderer(glamour.WithStandardStyle(theme.markdown), glamour.WithWordWrap(width-10)); err == nil {
			if out, err := r.Render(content); err == nil {
				return out
			}
		}
	}
	lexer := lexers.Match(filename)
	if lexer == nil && mime != "" {
		lexer = lexers.MatchMimeType(mime)
	}
	if lexer == nil {
		lexer = lexers.Analyse(content)
	}
	if lexer == nil {
		return content
	}
	tokens, err := chroma.Coalesce(lexer).Tokenise(nil, content)
	if err != nil {
		return content
	}
	var b strings.Builder
	if err := formatters.Get(cmp.Or(theme.formatter, "terminal16m")).Format(&b, styles.Get(theme.syntax), tokens); err != nil {
		return content
	}
	return b.String()
}
