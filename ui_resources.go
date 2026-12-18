package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const homeTabsHeight = 1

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
	all.desc = fmt.Sprintf("%d resources across %d subscriptions", countResources(m.allItems), len(m.subs))
	items := []item{all}
	for _, s := range m.subs {
		if m.homePim() == nil {
			s.right = fmt.Sprintf("%d resource groups", len(groupItems(s.subscription, m.resources[s.subscription]))-1)
		}
		items = append(items, s)
	}
	return rows(items)
}

func (m model) savedItems(ids []string) []item {
	byID := make(map[string]item, len(m.allItems))
	for _, it := range m.allItems {
		byID[resourceID(it.id)] = it
	}
	items := make([]item, 0, len(ids))
	for _, id := range ids {
		if it, ok := byID[resourceID(id)]; ok {
			items = append(items, it)
		}
	}
	return items
}

func (m model) tabBar(titles []string, active int) string {
	tabs := make([]string, len(titles))
	for i, title := range titles {
		style := m.st.tab
		if i == active {
			style = m.st.tabOn
		}
		tabs[i] = style.Render(title)
	}
	return lipgloss.NewStyle().MarginLeft(1).Render(lipgloss.JoinHorizontal(lipgloss.Top, tabs...))
}

func (m model) homeTabs() string {
	active := 0
	if m.homeFavorites {
		active = 1
	}
	return m.tabBar([]string{"Subscriptions", "Favorites"}, active)
}

func (m model) homeCrumb() string {
	if m.homeFavorites {
		return "Favorites"
	}
	return "Subscriptions"
}

func (m model) sizeHomeList(l *list.Model) {
	l.SetShowTitle(false)
	main, _ := m.homeWidths()
	l.SetSize(main, m.homeHeight())
}

func (m model) homeItems() []list.Item {
	if m.homeFavorites {
		return rows(m.savedItems(m.state.Favorites))
	}
	return m.subscriptionItems()
}

func (m model) setHomeTab(favorites bool) (model, tea.Cmd) {
	m.homeFavorites = favorites
	top := &m.stack[0]
	top.title, top.crumb = m.homeCrumb(), m.homeCrumb()
	top.list.ResetSelected()
	return m, top.list.SetItems(m.homeItems())
}

func (m model) toggleFavorite() (model, tea.Cmd) {
	it, ok := m.selected()
	if !ok || !it.kind.isResource() {
		return m, nil
	}
	favorite := m.state.toggleFavorite(it.id)
	if err := saveLocalState(m.state); err != nil {
		m.state.toggleFavorite(it.id)
		m.err = err
		return m, nil
	}
	var cmd tea.Cmd
	if len(m.stack) == 1 && m.homeFavorites {
		m, cmd = m.setHomeTab(true)
	}
	action := "removed from favorites"
	if favorite {
		action = "added to favorites"
	}
	return m, tea.Batch(cmd, m.flash(it.title+" "+action))
}

func (m model) openSaved(title string, ids []string) (model, tea.Cmd) {
	m.abort()
	m.stack = append(m.stack, level{
		view:  viewOther,
		list:  m.newList(rows(m.savedItems(ids)), title),
		title: title,
		crumb: title,
	})
	return m, nil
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

func countResources(items []item) int {
	n := 0
	for _, it := range items {
		if it.kind != kindResourceGroup {
			n++
		}
	}
	return n
}

func groupItems(sub string, resources []item) []item {
	counts := map[string]int{}
	names := map[string]string{}
	for _, it := range resources {
		k := strings.ToLower(it.group)
		if _, ok := names[k]; !ok {
			names[k] = it.group
		}
		if it.kind != kindResourceGroup {
			counts[k]++
		}
	}
	keys := slices.Sorted(maps.Keys(names))
	items := []item{{kind: kindAllResources, icon: iconAll, title: "All resources", desc: fmt.Sprintf("%d resources across %d resource groups", countResources(resources), len(keys)), subscription: sub, tree: treeTop}}
	for _, k := range keys {
		row := treeGroup
		if counts[k] == 0 {
			row = treeEmpty
		}
		items = append(items, item{
			kind:         kindResourceGroup,
			icon:         iconGroup,
			title:        names[k],
			desc:         fmt.Sprintf("%d resources", counts[k]),
			id:           "/subscriptions/" + sub + "/resourceGroups/" + names[k],
			subscription: sub,
			group:        names[k],
			tree:         row,
		})
	}
	return items
}

func treeRows(groups, resources []item, open func(group string) bool) []item {
	children := map[string][]item{}
	for _, it := range resources {
		if it.kind != kindResourceGroup {
			it.tree = treeLeaf
			k := strings.ToLower(it.group)
			children[k] = append(children[k], it)
		}
	}
	var out []item
	for _, g := range groups {
		out = append(out, g)
		if g.tree == treeGroup && open(g.group) {
			out = append(out, sortItems(children[strings.ToLower(g.group)])...)
		}
	}
	return out
}

func withoutGroups(src []item) []item {
	var out []item
	for _, it := range src {
		if it.kind != kindResourceGroup {
			out = append(out, it)
		}
	}
	return out
}

func (m model) groupRows(lv *level) []list.Item {
	src := m.resourcesFor(m.subscription)
	typ, tag := m.typeFilter, m.tagFilter
	if lv.scope != nil {
		typ, tag = lv.scope.typeFilter, lv.scope.tagFilter
	}
	if typ != "" || tag != "" {
		src = filterResources(withoutGroups(src), typ, tag)
	}
	all := lv.list.FilterState() != list.Unfiltered
	return rows(treeRows(groupItems(m.subscription, src), src, func(g string) bool {
		return all || lv.expanded[strings.ToLower(g)]
	}))
}

func (m model) syncTree() {
	if len(m.stack) == 0 {
		return
	}
	top := m.top()
	all := top.list.FilterState() != list.Unfiltered
	if top.view != viewGroups || all == top.treeAll {
		return
	}
	top.treeAll = all
	current, _ := top.list.SelectedItem().(item)
	if !all && current.tree == treeLeaf {
		if top.expanded == nil {
			top.expanded = map[string]bool{}
		}
		top.expanded[strings.ToLower(current.group)] = true
	}
	m.setGroupRows(top, current.key())
}

func (m model) setGroupRows(lv *level, current string) {
	items := m.groupRows(lv)
	lv.list.Filter = fuzzyFilter
	if lv.list.FilterState() != list.Unfiltered {
		tree := make([]item, len(items))
		for i, li := range items {
			tree[i] = li.(item)
		}
		lv.list.Filter = treeFilter(tree)
	}
	setItemsNow(&lv.list, items)
	selectKey(&lv.list, current)
}

func (m model) treeKey(key string, top *level) (model, tea.Cmd, bool) {
	if top.view != viewGroups || (key != "left" && key != "right" && key != "space" && key != "enter") {
		return m, nil, false
	}
	it, _ := top.list.SelectedItem().(item)
	g := strings.ToLower(it.group)
	if top.expanded == nil {
		top.expanded = map[string]bool{}
	}
	if key == "enter" {
		switch {
		case it.tree == treeEmpty:
			return m, nil, true
		case it.tree != treeGroup:
			return m, nil, false
		case top.list.FilterState() == list.FilterApplied:
			top.expanded[g] = true
			next, cmd, _ := m.back(tea.KeyPressMsg{Code: tea.KeyEscape}, top)
			return next, cmd, true
		}
		key = "space"
	}
	tree := top.list.FilterState() == list.Unfiltered && (it.tree == treeGroup || it.tree == treeLeaf)
	if key == "left" && !(tree && (it.tree == treeLeaf || top.expanded[g])) {
		next, cmd, _ := m.back(tea.KeyPressMsg{Code: tea.KeyEscape}, top)
		return next, cmd, true
	}
	if !tree {
		return m, nil, false
	}
	switch {
	case key == "left":
		delete(top.expanded, g)
		for _, li := range top.list.Items() {
			if row := li.(item); row.tree == treeGroup && strings.ToLower(row.group) == g {
				it = row
			}
		}
	case it.tree == treeLeaf:
		return m, nil, true
	case key == "space" && top.expanded[g]:
		delete(top.expanded, g)
	default:
		top.expanded[g] = true
	}
	m.setGroupRows(top, it.key())
	return m, nil, true
}

func (m model) scoped() []item {
	src := m.resourcesFor(m.subscription)
	if m.group == "" {
		return src
	}
	var items []item
	for _, it := range src {
		if strings.EqualFold(it.group, m.group) && it.kind != kindResourceGroup {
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

func (m model) filterSource() []item {
	if m.top().view == viewGroups {
		return withoutGroups(m.scoped())
	}
	return m.scoped()
}

func (m model) filterLevel() int {
	for i := len(m.stack) - 1; i >= 0; i-- {
		if m.stack[i].view == viewResources || m.stack[i].view == viewGroups {
			return i
		}
	}
	return -1
}

func (m model) typeChoices() []item {
	all := filterResources(m.filterSource(), "", m.tagFilter)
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
	all := filterResources(m.filterSource(), m.typeFilter, "")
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
	m.stack = m.stack[:m.filterLevel()+1]
	m.typeFilter, m.tagFilter = typ, tag
	view := &m.top().list
	view.Title = m.resourcesTitle()
	current := selectedKey(*view)
	if top := m.top(); top.view == viewGroups {
		top.expanded = map[string]bool{}
		if typ != "" || tag != "" {
			for _, it := range filterResources(withoutGroups(m.scoped()), typ, tag) {
				top.expanded[strings.ToLower(it.group)] = true
			}
		}
		m.setGroupRows(top, current)
		if !selectKey(view, current) {
			view.ResetSelected()
		}
		return m, nil
	}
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
		cmd := l.SetItems(m.homeItems())
		selectKey(l, current)
		return m, cmd
	}
	home := m.newList(m.homeItems(), "")
	m.sizeHomeList(&home)
	m.stack = append(m.stack, level{list: home, title: m.homeCrumb(), crumb: m.homeCrumb()})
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
			items = m.homeItems()
		case !msg.refresh:
			continue
		case m.stack[i].view == viewGroups:
			m.setGroupRows(&m.stack[i], selectedKey(m.stack[i].list))
			continue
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
