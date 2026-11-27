package main

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

type subsMsg struct {
	items   []item
	refresh bool
	err     error
}

type resourcesMsg struct {
	resources map[string][]item
	refresh   bool
	err       error
}

func (m model) loadAll(refresh bool) tea.Cmd {
	return tea.Batch(
		background(func(ctx context.Context) tea.Msg {
			subs, err := m.az.subscriptions(ctx)
			return subsMsg{items: subs, refresh: refresh, err: err}
		}),
		background(func(ctx context.Context) tea.Msg {
			resources, err := m.az.allResources(ctx)
			return resourcesMsg{resources: resources, refresh: refresh, err: err}
		}),
	)
}

func (m model) warmTokens(subs []item) tea.Cmd {
	seen := map[string]bool{}
	var tenants []string
	for _, s := range subs {
		if s.tenant != "" && !seen[s.tenant] {
			seen[s.tenant] = true
			tenants = append(tenants, s.tenant)
		}
	}
	return background(func(ctx context.Context) tea.Msg {
		m.az.warmTokens(ctx, tenants)
		return nil
	})
}

func (m *model) indexResources() {
	m.allItems = nil
	if m.resources == nil {
		return
	}
	for _, rs := range m.resources {
		for _, it := range rs {
			it.desc += " · " + m.subNames[it.subscription]
			m.allItems = append(m.allItems, it)
		}
	}
	sortItems(m.allItems)
}

func (m model) subscriptionItems() []list.Item {
	all := item{kind: kindAllResources, icon: iconAll, title: "All resources", desc: "loading resources…", subscription: allSubscriptions}
	if m.resources == nil {
		return rows(append([]item{all}, m.subs...))
	}
	all.desc = fmt.Sprintf("%d resources across %d subscriptions", len(m.allItems), len(m.subs))
	items := []item{all}
	for _, s := range m.subs {
		s.right = fmt.Sprintf("%d resources", len(m.resources[s.subscription]))
		items = append(items, s)
	}
	return rows(items)
}

func (m model) resourcesFor(sub, typ string) []item {
	src := m.resources[sub]
	if sub == allSubscriptions {
		src = m.allItems
	}
	if typ == "" {
		return src
	}
	var items []item
	for _, it := range src {
		if it.typ == typ {
			items = append(items, it)
		}
	}
	return items
}

func (m model) resourcesTitle() string {
	if m.typeFilter == "" {
		return m.subscriptionName
	}
	return m.subscriptionName + " · " + m.typeFilter
}

func (m model) typeChoices() []item {
	all := m.resourcesFor(m.subscription, "")
	counts := map[string]int{}
	for _, r := range all {
		counts[r.typ]++
	}
	items := []item{{kind: kindTypeChoice, icon: iconFilter, title: "All types", desc: fmt.Sprintf("%d resources", len(all))}}
	for _, t := range slices.Sorted(maps.Keys(counts)) {
		items = append(items, item{kind: kindTypeChoice, icon: typeIcon(t), title: t, desc: fmt.Sprintf("%d resources", counts[t]), typ: t})
	}
	return items
}

func (m model) applyTypeFilter(typ string) (model, tea.Cmd) {
	m.stack = m.stack[:len(m.stack)-1]
	m.typeFilter = typ
	view := &m.top().list
	view.Title = m.resourcesTitle()
	current := selectedKey(*view)
	cmd := view.SetItems(rows(m.resourcesFor(m.subscription, typ)))
	if !selectKey(view, current) {
		view.ResetSelected()
	}
	return m, cmd
}

func (m model) onSubs(msg subsMsg) (model, tea.Cmd) {
	m.loading = m.pending != nil
	if msg.err != nil {
		m.err = msg.err
		return m, nil
	}
	m.subs = msg.items
	m.subNames = map[string]string{}
	for _, s := range msg.items {
		m.subNames[s.subscription] = s.title
	}
	m.indexResources()
	if msg.refresh && len(m.stack) > 0 {
		l := &m.stack[0].list
		current := selectedKey(*l)
		cmd := l.SetItems(m.subscriptionItems())
		selectKey(l, current)
		return m, cmd
	}
	m.stack = append(m.stack, level{list: m.newList(m.subscriptionItems(), "Subscriptions", refreshKey, openKey, copyKey), title: "Subscriptions", crumb: "Subscriptions"})
	return m, m.warmTokens(msg.items)
}

func (m model) onResources(msg resourcesMsg) (model, tea.Cmd) {
	m.resourcesLoading = false
	if msg.err != nil {
		m.err = msg.err
		m.pending = nil
		m.loading = false
		return m, nil
	}
	m.resources = msg.resources
	m.indexResources()
	var cmds []tea.Cmd
	if msg.refresh {
		cmds = append(cmds, m.flash("refreshed"))
	}
	for i, items := range [][]list.Item{m.subscriptionItems(), rows(m.resourcesFor(m.subscription, m.typeFilter))} {
		if i >= len(m.stack) || m.stack[i].feed != nil || m.stack[i].detail != nil || (i > 0 && !msg.refresh) {
			break
		}
		l := &m.stack[i].list
		current := selectedKey(*l)
		cmds = append(cmds, l.SetItems(items))
		selectKey(l, current)
	}
	if m.pending != nil {
		cmds = append(cmds, m.start(m.open(*m.pending)))
	}
	return m, tea.Batch(cmds...)
}
