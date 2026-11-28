package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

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
		s.right = fmt.Sprintf("%d resource groups", len(groupItems(s.subscription, m.resources[s.subscription]))-1)
		items = append(items, s)
	}
	return rows(items)
}

func (m model) resourcesFor(sub string) []item {
	if sub == allSubscriptions {
		return m.allItems
	}
	return m.resources[sub]
}

func filterResources(src []item, typ, tag string) []item {
	if typ == "" && tag == "" {
		return src
	}
	var items []item
	for _, it := range src {
		if (typ == "" || strings.EqualFold(it.typ, typ)) && (tag == "" || slices.Contains(it.tags, tag)) {
			items = append(items, it)
		}
	}
	return items
}

func groupItems(sub string, resources []item) []item {
	counts := map[string]int{}
	names := map[string]string{}
	for _, it := range resources {
		k := strings.ToLower(it.group)
		if _, ok := names[k]; !ok {
			names[k] = it.group
		}
		counts[k]++
	}
	keys := slices.Sorted(maps.Keys(names))
	items := []item{{kind: kindAllResources, icon: iconAll, title: "All resources", desc: fmt.Sprintf("%d resources across %d resource groups", len(resources), len(keys)), subscription: sub}}
	for _, k := range keys {
		items = append(items, item{
			kind:         kindResourceGroup,
			icon:         iconGroup,
			title:        names[k],
			right:        fmt.Sprintf("%d resources", counts[k]),
			id:           "/subscriptions/" + sub + "/resourceGroups/" + names[k],
			subscription: sub,
			group:        names[k],
		})
	}
	return items
}

func (m model) scoped() []item {
	src := m.resourcesFor(m.subscription)
	if m.group == "" {
		return src
	}
	var items []item
	for _, it := range src {
		if strings.EqualFold(it.group, m.group) {
			items = append(items, it)
		}
	}
	return items
}

func (m model) resourceItems() []item {
	return filterResources(m.scoped(), m.typeFilter, m.tagFilter)
}

func (m model) scopeTitle() string {
	if m.group == "" {
		return m.subscriptionName
	}
	return m.subscriptionName + " · " + m.group
}

func (m model) resourcesLevel() int {
	for i := len(m.stack) - 1; i >= 0; i-- {
		if m.stack[i].view == viewResources {
			return i
		}
	}
	return -1
}

func (m model) resourcesTitle() string {
	parts := []string{m.scopeTitle()}
	for _, f := range []string{m.typeFilter, m.tagFilter} {
		if f != "" {
			parts = append(parts, f)
		}
	}
	return strings.Join(parts, " · ")
}

func (m model) typeChoices() []item {
	all := filterResources(m.scoped(), "", m.tagFilter)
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

func (m model) tagChoices() []item {
	all := filterResources(m.scoped(), m.typeFilter, "")
	counts := map[string]int{}
	for _, r := range all {
		for _, t := range r.tags {
			counts[t]++
		}
	}
	items := []item{{kind: kindTagChoice, icon: iconFilter, title: "All tags", desc: fmt.Sprintf("%d resources", len(all))}}
	for _, t := range slices.Sorted(maps.Keys(counts)) {
		items = append(items, item{kind: kindTagChoice, icon: iconTag, title: t, desc: fmt.Sprintf("%d resources", counts[t]), tags: []string{t}})
	}
	return items
}

func (m model) applyFilters(typ, tag string) (model, tea.Cmd) {
	m.stack = m.stack[:m.resourcesLevel()+1]
	m.typeFilter, m.tagFilter = typ, tag
	view := &m.top().list
	view.Title = m.resourcesTitle()
	current := selectedKey(*view)
	cmd := view.SetItems(rows(m.resourceItems()))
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
	m.stack = append(m.stack, level{list: m.newList(m.subscriptionItems(), "Subscriptions"), title: "Subscriptions", crumb: "Subscriptions"})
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
	for i := range m.stack {
		var items []list.Item
		switch {
		case i == 0:
			items = m.subscriptionItems()
		case !msg.refresh:
			continue
		case m.stack[i].view == viewGroups:
			items = rows(groupItems(m.subscription, m.resourcesFor(m.subscription)))
		case m.stack[i].view == viewResources:
			items = rows(m.resourceItems())
		default:
			continue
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
