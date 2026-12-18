package main

import (
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	cursorUpKey   = list.DefaultKeyMap().CursorUp
	cursorDownKey = list.DefaultKeyMap().CursorDown
)

type delegate struct {
	list.DefaultDelegate
	muted    lipgloss.Style
	counts   map[string]string
	revealed map[string]string
}

func (d delegate) Height() int  { return d.DefaultDelegate.Height() + d.DefaultDelegate.Spacing() }
func (d delegate) Spacing() int { return 0 }

func (d delegate) splice(line, part string) string {
	if part == "" {
		return line
	}
	return ansi.Cut(line, 0, rowIndent) + d.muted.Render(part) + ansi.TruncateLeft(line, rowIndent, "")
}

func (d delegate) Render(w io.Writer, m list.Model, index int, li list.Item) {
	right, note := "", ""
	head, stem, gap := "", "", ""
	_, end := m.Paginator.GetSliceBounds(len(m.VisibleItems()))
	if it, ok := li.(item); ok {
		head, stem, gap = treeParts(m, index, it)
		if width := lipgloss.Width(head); width > 0 {
			m.SetWidth(m.Width() - width)
		}
		right = it.right
		if it.role.note != "" {
			note = " " + d.muted.Italic(true).Render("("+it.role.note+")")
		}
		switch it.kind {
		case kindContainer, kindFolder:
			right = d.counts[it.blob.key()]
		case kindSecret, kindSetting:
			right = maskedValue
			if v, ok := d.revealed[it.key()]; ok {
				right = ansi.Truncate(strings.Join(strings.Fields(v), " "), m.Width()/2, "…")
			}
		}
		if right != "" || note != "" {
			it.title = ansi.Truncate(it.title, m.Width()-rowIndent-lipgloss.Width(it.icon+"  ")-lipgloss.Width(right)-lipgloss.Width(note)-2, "…")
			li = it
		}
	}
	var b strings.Builder
	d.DefaultDelegate.Render(&b, m, index, li)
	lines := strings.Split(b.String(), "\n")
	lines[0] += note
	if gap := m.Width() - lipgloss.Width(lines[0]) - lipgloss.Width(right) - 1; right != "" && gap > 0 {
		lines[0] += strings.Repeat(" ", gap) + d.muted.Render(right)
	}
	lines[0] = d.splice(lines[0], head)
	if len(lines) > 1 {
		lines[1] = d.splice(lines[1], stem)
	}
	if index < end-1 {
		if gap != "" {
			gap = strings.Repeat(" ", rowIndent) + d.muted.Render(gap)
		}
		lines = append(lines, gap)
	}
	fmt.Fprint(w, strings.Join(lines, "\n"))
}

func nextTreeRow(m list.Model, index int) treeRow {
	if visible := m.VisibleItems(); index+1 < len(visible) {
		if it, ok := visible[index+1].(item); ok {
			return it.tree
		}
	}
	return treeNone
}

func treeParts(m list.Model, index int, it item) (head, stem, gap string) {
	next := nextTreeRow(m, index)
	switch it.tree {
	case treeTop, treeEmpty:
		return "  ", "  ", ""
	case treeGroup:
		if next == treeLeaf {
			return "▾ ", "│ ", "│"
		}
		return "▸ ", "  ", ""
	case treeLeaf:
		if next == treeLeaf {
			return "├── ", "│   ", "│"
		}
		return "╰── ", "    ", ""
	}
	return "", "", ""
}

func (m model) newList(items []list.Item, title string) list.Model {
	d := list.NewDefaultDelegate()
	l := list.New(items, d, m.width, m.listHeight())
	styleList(m.st, &l, &d)
	l.SetDelegate(delegate{DefaultDelegate: d, muted: m.st.muted, counts: m.counts, revealed: m.revealed})
	l.Title = title
	l.Filter = fuzzyFilter
	l.DisableQuitKeybindings()
	l.KeyMap.CursorUp.SetEnabled(false)
	l.KeyMap.CursorDown.SetEnabled(false)
	l.KeyMap.PrevPage.SetKeys("left", "pgup")
	l.KeyMap.NextPage.SetKeys("right", "pgdown")
	l.SetShowHelp(false)
	return l
}

func selectedKey(l list.Model) string {
	if it, ok := l.SelectedItem().(item); ok {
		return it.key()
	}
	return ""
}

func selectKey(l *list.Model, key string) bool {
	for i, li := range l.VisibleItems() {
		if it, ok := li.(item); ok && it.key() == key {
			l.Select(i)
			return true
		}
	}
	return false
}

func fuzzyFilter(term string, targets []string) []list.Rank {
	words := strings.Fields(strings.ToLower(term))
	var ranks []list.Rank
	for i, t := range targets {
		if idx, ok := matchWords(strings.ToLower(t), words); ok {
			ranks = append(ranks, list.Rank{Index: i, MatchedIndexes: idx})
		}
	}
	return ranks
}

func treeFilter(items []item) list.FilterFunc {
	return func(term string, _ []string) []list.Rank {
		words := strings.Fields(strings.ToLower(term))
		var ranks []list.Rank
		group, groupHit, groupAdded := -1, false, false
		add := func(i int) {
			it := items[i]
			offset := len([]rune(it.icon + "  "))
			var idx []int
			for _, w := range words {
				if p, ok := matchWords(strings.ToLower(it.title), []string{w}); ok {
					idx = append(idx, p...)
				}
			}
			slices.Sort(idx)
			idx = slices.Compact(idx)
			for j := range idx {
				idx[j] += offset
			}
			ranks = append(ranks, list.Rank{Index: i, MatchedIndexes: idx})
		}
		for i, it := range items {
			switch it.tree {
			case treeGroup, treeEmpty:
				group, groupAdded = i, false
				_, groupHit = matchWords(strings.ToLower(it.title), words)
				if groupHit {
					add(i)
					groupAdded = true
				}
			case treeLeaf:
				if _, ok := matchWords(strings.ToLower(it.group+" "+it.title+" "+it.typ), words); !groupHit && !ok {
					continue
				}
				if !groupAdded && group >= 0 {
					add(group)
					groupAdded = true
				}
				add(i)
			default:
				if _, ok := matchWords(strings.ToLower(it.title), words); ok {
					add(i)
				}
			}
		}
		return ranks
	}
}

func matchWords(target string, words []string) ([]int, bool) {
	var idx []int
	for _, w := range words {
		p := strings.Index(target, w)
		if p < 0 {
			return nil, false
		}
		start := utf8.RuneCountInString(target[:p])
		for j := range utf8.RuneCountInString(w) {
			idx = append(idx, start+j)
		}
	}
	slices.Sort(idx)
	return slices.Compact(idx), true
}

func setItemsNow(l *list.Model, items []list.Item) {
	if cmd := l.SetItems(items); cmd != nil {
		*l, _ = l.Update(cmd())
	}
}

func crumbFor(b blobRef) string {
	switch {
	case b.container == "":
		return b.account
	case b.path == "":
		return b.container
	}
	return path.Base(b.path) + "/"
}

func rowAt(l list.Model, y int) (int, bool) {
	if l.ShowTitle() || (l.ShowFilter() && l.FilteringEnabled()) {
		y -= l.Styles.TitleBar.GetVerticalFrameSize() + 1
	}
	if l.ShowStatusBar() {
		y -= l.Styles.StatusBar.GetVerticalFrameSize() + 1
	}
	d := list.NewDefaultDelegate()
	slot := d.Height() + d.Spacing()
	if y < 0 || y%slot >= d.Height() || y/slot >= l.Paginator.PerPage {
		return 0, false
	}
	i := l.Paginator.Page*l.Paginator.PerPage + y/slot
	return i, i < len(l.VisibleItems())
}

func (m model) listKey(msg tea.KeyPressMsg, top *level) (model, tea.Cmd) {
	it, selected := top.list.SelectedItem().(item)
	if next, cmd, ok := m.treeKey(msg.String(), top); ok {
		return next, cmd
	}
	switch msg.String() {
	case "right":
		if selected && it.kind == kindSubscription {
			return m.enter(it, true)
		}
	case "v":
		if selected && !m.loading && (it.kind == kindSecret || it.kind == kindSetting) {
			return m.reveal(it)
		}
		if selected && it.kind == kindKey {
			return m.enter(it, selected)
		}
	case "p":
		if selected && !m.loading && it.kind == kindBlob {
			return m.runCached("preview|"+it.key(), m.preview(it))
		}
		if len(m.stack) == 1 {
			if m.homePim() != nil {
				return m.closePim(), nil
			}
			return m.openPim()
		}
	case "r":
		if m.loading {
			return m, nil
		}
		m.err, m.info = nil, ""
		if top.feed != nil {
			clear(m.counts)
			top.restore = selectedKey(top.list)
			return m, background(top.feed.refresh())
		}
		if (len(m.stack) == 1 || top.view != viewOther) && !m.resourcesLoading {
			m.loading, m.resourcesLoading = true, true
			return m, m.loadAll(true)
		}
	case "t":
		if top.crumb == "type filter" {
			m.stack = m.stack[:len(m.stack)-1]
			m.err = nil
			return m, nil
		}
		if (top.view == viewResources || top.view == viewGroups) && !m.loading {
			m.stack = append(m.stack, level{list: m.newList(rows(m.typeChoices()), "Filter "+m.scopeTitle()+" by type"), crumb: "type filter"})
			return m, nil
		}
	case "T":
		if top.crumb == "tag filter" {
			m.stack = m.stack[:len(m.stack)-1]
			m.err = nil
			return m, nil
		}
		if (top.view == viewResources || top.view == viewGroups) && !m.loading {
			m.stack = append(m.stack, level{list: m.newList(rows(m.tagChoices()), "Filter "+m.scopeTitle()+" by tag"), crumb: "tag filter"})
			return m, nil
		}
	case "i":
		if selected && !m.loading && (it.kind.isResource() || it.kind == kindSubscription || it.kind == kindResourceGroup) {
			return m.runCached("details|"+it.key(), m.details(it))
		}
		if selected && !m.loading && it.kind == kindBlob {
			return m.runCached("props|"+it.key(), m.properties(it))
		}
	case "enter":
		return m.enter(it, selected)
	}
	switch {
	case key.Matches(msg, cursorUpKey):
		top.list.CursorUp()
		return m, nil
	case key.Matches(msg, cursorDownKey):
		top.list.CursorDown()
		return m, nil
	}
	var cmd tea.Cmd
	top.list, cmd = top.list.Update(msg)
	return m, cmd
}

func (m model) reveal(it item) (model, tea.Cmd) {
	if _, shown := m.revealed[it.key()]; shown {
		delete(m.revealed, it.key())
		return m, nil
	}
	if it.kind == kindSetting {
		m.revealed[it.key()] = it.site.value
		return m, nil
	}
	return m.run(m.secret(it, "reveal"))
}

func (m model) enter(it item, ok bool) (model, tea.Cmd) {
	if m.loading {
		return m, nil
	}
	m.info = ""
	if !ok {
		return m, nil
	}
	switch it.kind {
	case kindTypeChoice:
		return m.applyFilters(it.typ, m.tagFilter)
	case kindTagChoice:
		return m.applyFilters(m.typeFilter, strings.Join(it.tags, ""))
	}
	switch it.kind {
	case kindSubscription:
		m.subscription, m.subscriptionName, m.group, m.typeFilter, m.tagFilter = it.subscription, it.title, "", "", ""
	case kindAllResources:
		if m.top().view == viewGroups {
			m.top().scope = &scope{m.subscription, m.subscriptionName, m.group, m.typeFilter, m.tagFilter}
		}
		m.group, m.typeFilter, m.tagFilter = "", "", ""
		if it.subscription == allSubscriptions {
			m.subscription, m.subscriptionName = it.subscription, it.title
		}
	case kindResourceGroup:
		m.top().scope = &scope{m.subscription, m.subscriptionName, m.group, m.typeFilter, m.tagFilter}
		m.subscription, m.subscriptionName, m.group, m.typeFilter, m.tagFilter = it.subscription, m.subNames[it.subscription], it.group, "", ""
	}
	if it.kind == kindSubscription || it.kind == kindAllResources {
		if m.resources == nil {
			m.pending = &it
			m.loading = true
			m.err = nil
			if !m.resourcesLoading {
				m.resourcesLoading = true
				return m, m.loadAll(true)
			}
			return m, nil
		}
	}
	var stateErr error
	if it.kind.isResource() {
		m.state.addRecent(it.id)
		stateErr = saveLocalState(m.state)
	}
	if j := m.open(it); j != nil {
		next, cmd := m.runCached(openCacheKey(it), j)
		next.err = stateErr
		return next, cmd
	}
	m.err = stateErr
	return m, nil
}

func (m model) updateList(msg tea.Msg) (model, tea.Cmd) {
	top := m.top()
	if mm, ok := msg.(tea.MouseMsg); ok && top.pim != nil {
		if main, _ := m.homeWidths(); mm.Mouse().X >= main {
			return m.pimMouse(msg, top.pim)
		}
		if _, click := msg.(tea.MouseClickMsg); click {
			top.pim.focus = false
		}
	}
	if top.pim != nil && top.pim.focus {
		switch msg.(type) {
		case list.FilterMatchesMsg, tea.PasteMsg:
			var cmd tea.Cmd
			top.pim.list, cmd = top.pim.list.Update(msg)
			return m, cmd
		}
	}
	switch mm := msg.(type) {
	case tea.MouseWheelMsg:
		switch mm.Button {
		case tea.MouseWheelUp:
			top.list.CursorUp()
		case tea.MouseWheelDown:
			top.list.CursorDown()
		}
		return m, nil
	case tea.MouseClickMsg:
		return m.click(mm, top)
	}
	var cmd tea.Cmd
	top.list, cmd = top.list.Update(msg)
	return m, cmd
}

func (m model) click(mm tea.MouseClickMsg, top *level) (model, tea.Cmd) {
	headerHeight := 1
	if len(m.stack) == 1 {
		headerHeight = homeTabsHeight
	}
	idx, ok := rowAt(top.list, mm.Y-headerHeight)
	if mm.Button != tea.MouseLeft || !ok || top.list.FilterState() == list.Filtering {
		return m, nil
	}
	double := idx == m.lastClickIdx && time.Since(m.lastClick) < doubleClick
	top.list.Select(idx)
	m.lastClick, m.lastClickIdx = time.Now(), idx
	if double {
		m.lastClick = time.Time{}
		return m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	return m, nil
}
