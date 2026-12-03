package main

import (
	"context"
	"strings"
	"sync"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type pimPanel struct {
	sub     item
	list    list.Model
	roles   []item
	marked  map[string]bool
	focus   bool
	loading bool
}

type pimRolesMsg struct {
	sub   string
	items []item
	keep  bool
	err   error
}

type pimActivatedMsg struct {
	sub    string
	ids    []string
	states []roleState
	notes  []string
}

func (p *pimPanel) render() {
	title := "PIM roles · " + p.sub.title
	if p.loading {
		title += " · loading…"
	}
	p.list.Title = title
	items := make([]item, len(p.roles))
	for i, it := range p.roles {
		it.icon = roleIcon(it.role.state, p.marked[it.id])
		items[i] = it
	}
	current := selectedKey(p.list)
	setItemsNow(&p.list, rows(items))
	selectKey(&p.list, current)
}

func (m model) homePim() *pimPanel {
	if len(m.stack) == 0 {
		return nil
	}
	return m.stack[0].pim
}

func (m model) homeWidths() (int, int) {
	if m.homePim() == nil {
		return m.width, 0
	}
	panel := m.width / 2
	return m.width - panel, panel
}

func (m model) sizePim(p *pimPanel) {
	_, panel := m.homeWidths()
	p.list.SetSize(max(1, panel-2), max(1, m.listHeight()-(homeTabsHeight-1)-2))
}

func (m model) pimView(content string, p *pimPanel) string {
	main, panel := m.homeWidths()
	border := m.st.Muted
	if p.focus {
		border = m.st.Accent
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(col(border)).
		Render(lipgloss.NewStyle().Width(panel - 2).Render(p.list.View()))
	return lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(main).MaxWidth(main).Render(content), box)
}

func (m model) openPim(sub item) (model, tea.Cmd) {
	p := &pimPanel{sub: sub, marked: map[string]bool{}, focus: true, loading: true}
	p.list = m.newList(nil, "")
	m.stack[0].pim = p
	m.sizeHomeList(&m.stack[0].list)
	m.sizePim(p)
	p.render()
	m.err, m.info = nil, ""
	return m, m.loadPim(sub.subscription, false)
}

func (m model) closePim() model {
	m.stack[0].pim = nil
	m.sizeHomeList(&m.stack[0].list)
	return m
}

func (m model) loadPim(sub string, keep bool) tea.Cmd {
	az := m.az
	return background(func(ctx context.Context) tea.Msg {
		items, err := az.pimRoles(ctx, sub)
		return pimRolesMsg{sub: sub, items: items, keep: keep, err: err}
	})
}

func (m model) onPimRoles(msg pimRolesMsg) (model, tea.Cmd) {
	p := m.homePim()
	if p == nil || p.sub.subscription != msg.sub {
		return m, nil
	}
	p.loading = false
	if msg.err != nil {
		m.err = msg.err
		p.render()
		return m, nil
	}
	if msg.keep {
		prev := map[string]item{}
		for _, it := range p.roles {
			prev[it.id] = it
		}
		for i, it := range msg.items {
			if old, ok := prev[it.id]; ok && it.role.state == roleEligible && old.role.state != roleEligible {
				msg.items[i].role.state, msg.items[i].desc = old.role.state, old.desc
			}
		}
	}
	p.roles = msg.items
	for id := range p.marked {
		if !p.isSelectable(id) {
			delete(p.marked, id)
		}
	}
	p.render()
	return m, nil
}

func (p *pimPanel) isSelectable(id string) bool {
	for _, it := range p.roles {
		if it.id == id {
			return it.role.selectable()
		}
	}
	return false
}

func (p *pimPanel) toggleCurrent() {
	it, ok := p.list.SelectedItem().(item)
	if !ok || !it.role.selectable() {
		return
	}
	if p.marked[it.id] {
		delete(p.marked, it.id)
	} else {
		p.marked[it.id] = true
	}
	p.render()
}

func (p *pimPanel) toggleAll() {
	var ids []string
	all := true
	for _, li := range p.list.VisibleItems() {
		if it, ok := li.(item); ok && it.role.selectable() {
			ids = append(ids, it.id)
			all = all && p.marked[it.id]
		}
	}
	for _, id := range ids {
		if all {
			delete(p.marked, id)
		} else {
			p.marked[id] = true
		}
	}
	p.render()
}

func (p *pimPanel) targets() []item {
	var out []item
	for _, it := range p.roles {
		if p.marked[it.id] && it.role.selectable() {
			out = append(out, it)
		}
	}
	if len(out) > 0 {
		return out
	}
	if it, ok := p.list.SelectedItem().(item); ok && it.role.selectable() {
		return []item{it}
	}
	return nil
}

func (m model) pimKey(msg tea.KeyPressMsg, top *level) (model, tea.Cmd, bool) {
	p := top.pim
	if p.focus && p.list.FilterState() == list.Filtering {
		var cmd tea.Cmd
		p.list, cmd = p.list.Update(msg)
		return m, cmd, true
	}
	switch msg.String() {
	case "tab":
		p.focus = !p.focus
		return m, nil, true
	case "esc":
		if p.focus && p.list.FilterState() == list.FilterApplied {
			var cmd tea.Cmd
			p.list, cmd = p.list.Update(msg)
			return m, cmd, true
		}
		if !p.focus && top.list.FilterState() == list.FilterApplied {
			return m, nil, false
		}
		return m.closePim(), nil, true
	}
	if !p.focus {
		return m, nil, false
	}
	switch msg.String() {
	case "q", "?", ":":
		return m, nil, false
	case "space":
		p.toggleCurrent()
		return m, nil, true
	case "a":
		p.toggleAll()
		return m, nil, true
	case "enter":
		next, cmd := m.askJustification(p)
		return next, cmd, true
	case "r":
		if !p.loading {
			p.loading = true
			p.render()
			return m, m.loadPim(p.sub.subscription, false), true
		}
		return m, nil, true
	}
	switch {
	case key.Matches(msg, cursorUpKey):
		p.list.CursorUp()
		return m, nil, true
	case key.Matches(msg, cursorDownKey):
		p.list.CursorDown()
		return m, nil, true
	}
	var cmd tea.Cmd
	p.list, cmd = p.list.Update(msg)
	return m, cmd, true
}

func (m model) pimMouse(msg tea.Msg, p *pimPanel) (model, tea.Cmd) {
	switch mm := msg.(type) {
	case tea.MouseWheelMsg:
		switch mm.Button {
		case tea.MouseWheelUp:
			p.list.CursorUp()
		case tea.MouseWheelDown:
			p.list.CursorDown()
		}
	case tea.MouseClickMsg:
		if mm.Button != tea.MouseLeft {
			return m, nil
		}
		p.focus = true
		if idx, ok := rowAt(p.list, mm.Y-homeTabsHeight-1); ok && p.list.FilterState() != list.Filtering {
			p.list.Select(idx)
		}
	}
	return m, nil
}

func (m model) askJustification(p *pimPanel) (model, tea.Cmd) {
	targets := p.targets()
	if len(targets) == 0 {
		cmd := m.flash("no eligible role selected")
		return m, cmd
	}
	sub := p.sub.subscription
	ids := make([]string, len(targets))
	for i, it := range targets {
		ids[i] = it.id
	}
	return m.openPrompt("justification: ", func(m model, text string) (model, tea.Cmd) {
		return m.activatePim(sub, ids, strings.TrimSpace(text))
	})
}

func (m model) activatePim(sub string, ids []string, justification string) (model, tea.Cmd) {
	p := m.homePim()
	if p == nil || p.sub.subscription != sub {
		return m, nil
	}
	if justification == "" {
		cmd := m.flash("a justification is required")
		return m, cmd
	}
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	var targets []item
	for i, it := range p.roles {
		if wanted[it.id] && it.role.selectable() {
			p.roles[i].role.state, p.roles[i].desc = roleProvisioning, "activating…"
			targets = append(targets, it)
			delete(p.marked, it.id)
		}
	}
	p.render()
	az := m.az
	return m, background(func(ctx context.Context) tea.Msg {
		msg := pimActivatedMsg{sub: sub, ids: make([]string, len(targets)), states: make([]roleState, len(targets)), notes: make([]string, len(targets))}
		var wg sync.WaitGroup
		for i, it := range targets {
			msg.ids[i] = it.id
			wg.Go(func() {
				status, err := az.activate(ctx, it, justification)
				msg.states[i], msg.notes[i] = activationResult(status, err)
			})
		}
		wg.Wait()
		return msg
	})
}

func (m model) onPimActivated(msg pimActivatedMsg) (model, tea.Cmd) {
	p := m.homePim()
	if p == nil || p.sub.subscription != msg.sub {
		return m, nil
	}
	for i, id := range msg.ids {
		for j := range p.roles {
			if p.roles[j].id == id {
				p.roles[j].role.state, p.roles[j].desc = msg.states[i], msg.notes[i]
			}
		}
	}
	p.loading = true
	p.render()
	return m, m.loadPim(msg.sub, true)
}
