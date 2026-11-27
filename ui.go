package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/pkg/browser"
)

const (
	prefetchThreshold = 20
	rowIndent         = 2
	infoTimeout       = 3 * time.Second
	doubleClick       = 400 * time.Millisecond
)

type loadedMsg struct {
	title string
	crumb string
	help  []key.Binding
	items []list.Item
	err   error
}

type subsMsg struct {
	items   []list.Item
	refresh bool
	err     error
}

type resourcesMsg struct {
	resources map[string][]list.Item
	refresh   bool
	err       error
}

type pagerMsg struct {
	res      item
	crumb    string
	header   string
	content  string
	filename string
	err      error
}

type secretMsg struct {
	res    item
	value  string
	action string
	err    error
}

type source struct {
	account   string
	accountID string
	container string
	etag      string
	access    string
	prefix    string
	marker    *string
	done      bool
	fetching  bool
	gen       int
}

type stream struct {
	next pageFunc
	done bool
}

type streamMsg struct {
	s     *stream
	title string
	crumb string
	help  []key.Binding
	items []list.Item
	more  bool
	push  bool
	err   error
}

type pageMsg struct {
	src   *source
	gen   int
	title string
	items []list.Item
	next  *string
	err   error
	push  bool
	reset bool
}

type countMsg struct {
	key  string
	text string
}

type planMsg struct {
	files []dlFile
	err   error
}

type dlProgressMsg struct {
	done  int
	bytes int64
}

type dlDoneMsg struct {
	err error
}

type dlState struct {
	it       item
	path     string
	files    []dlFile
	total    int64
	done     int
	bytes    int64
	ctx      context.Context
	cancel   context.CancelFunc
	scanning bool
	confirm  bool
	ch       chan tea.Msg
}

type detailsMsg struct {
	res     item
	content string
	err     error
}

type previewMsg struct {
	res  item
	data preview
	err  error
}

type propsMsg struct {
	res  item
	text string
	err  error
}

type statusMsg struct {
	info string
	err  error
}

type clearInfoMsg struct {
	id int
}

type level struct {
	list    list.Model
	src     *source
	title   string
	crumb   string
	restore string
	detail  *pager
	chart   *chartView
	stream  *stream
	res     item
}

func (i item) key() string {
	return fmt.Sprint(i.kind, "|", i.id, "|", i.subscription, "|", i.account, "|", i.container, "|", i.prefix, "|", i.typ, "|", i.title)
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
		lt := strings.ToLower(t)
		var idx []int
		matched := true
		for _, w := range words {
			p := strings.Index(lt, w)
			if p < 0 {
				matched = false
				break
			}
			start := utf8.RuneCountInString(lt[:p])
			for j := range utf8.RuneCountInString(w) {
				idx = append(idx, start+j)
			}
		}
		if matched {
			slices.Sort(idx)
			ranks = append(ranks, list.Rank{Index: i, MatchedIndexes: slices.Compact(idx)})
		}
	}
	return ranks
}

func setItemsNow(l *list.Model, items []list.Item) {
	if cmd := l.SetItems(items); cmd != nil {
		*l, _ = l.Update(cmd())
	}
}

func crumbFor(src *source) string {
	switch {
	case src.container == "":
		return src.account
	case src.prefix == "":
		return src.container
	}
	return path.Base(src.prefix) + "/"
}

var (
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	infoStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	rightStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("62")).Padding(0, 1)
	crumbStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8")).Padding(0, 1)
	warnStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Bold(true)
	typeKey       = key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "filter type"))
	downloadKey   = key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "download"))
	infoKey       = key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "details"))
	previewKey    = key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "preview"))
	openKey       = key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "portal"))
	copyKey       = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy"))
	refreshKey    = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh"))
	revealKey     = key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "reveal"))
	copyValKey    = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy value"))
	resHelp       = []key.Binding{typeKey, infoKey, openKey, copyKey, refreshKey}
	secretHelp    = []key.Binding{revealKey, copyValKey, openKey}
	portalHelp    = []key.Binding{openKey}
	cursorUpKey   = list.DefaultKeyMap().CursorUp
	cursorDownKey = list.DefaultKeyMap().CursorDown
)

type delegate struct {
	list.DefaultDelegate
	counts   map[string]string
	revealed map[string]string
}

func (d delegate) Render(w io.Writer, m list.Model, index int, li list.Item) {
	right := ""
	if it, ok := li.(item); ok {
		right = it.right
		switch it.kind {
		case kindContainer, kindFolder:
			right = d.counts[it.countKey()]
		case kindSecret, kindSetting:
			right = maskedValue
			if v, ok := d.revealed[it.key()]; ok {
				right = ansi.Truncate(strings.Join(strings.Fields(v), " "), m.Width()/2, "…")
			}
		}
		if right != "" {
			it.title = ansi.Truncate(it.title, m.Width()-rowIndent-lipgloss.Width(it.icon+"  ")-lipgloss.Width(right)-2, "…")
			li = it
		}
	}
	var b strings.Builder
	d.DefaultDelegate.Render(&b, m, index, li)
	lines := strings.Split(b.String(), "\n")
	if gap := m.Width() - lipgloss.Width(lines[0]) - lipgloss.Width(right) - 1; right != "" && gap > 0 {
		lines[0] += strings.Repeat(" ", gap) + rightStyle.Render(right)
	}
	fmt.Fprint(w, strings.Join(lines, "\n"))
}

type model struct {
	az               *azure
	stack            []level
	subs             []list.Item
	resources        map[string][]list.Item
	resourcesLoading bool
	pending          *item
	subNames         map[string]string
	counts           map[string]string
	revealed         map[string]string
	subscription     string
	subscriptionName string
	typeFilter       string
	spinner          spinner.Model
	bar              progress.Model
	dl               *dlState
	loading          bool
	err              error
	info             string
	infoID           int
	lastClick        time.Time
	lastClickIdx     int
	width            int
	height           int
}

func (m *model) flash(text string) tea.Cmd {
	m.info = text
	m.infoID++
	id := m.infoID
	return tea.Tick(infoTimeout, func(time.Time) tea.Msg { return clearInfoMsg{id: id} })
}

func newModel(az *azure) model {
	sp := spinner.New(spinner.WithStyle(lipgloss.NewStyle().Foreground(col(theme.Accent))))
	bar := progress.New(progress.WithWidth(24), progress.WithColors(col(theme.AccentDim), col(theme.Accent)))
	return model{az: az, spinner: sp, bar: bar, counts: map[string]string{}, revealed: map[string]string{}, loading: true, resourcesLoading: true}
}

func (m model) newList(items []list.Item, title string, help ...key.Binding) list.Model {
	d := list.NewDefaultDelegate()
	l := list.New(items, d, m.width, m.listHeight())
	styleList(&l, &d)
	l.SetDelegate(delegate{DefaultDelegate: d, counts: m.counts, revealed: m.revealed})
	l.Title = title
	l.Filter = fuzzyFilter
	l.KeyMap.CursorUp.SetEnabled(false)
	l.KeyMap.CursorDown.SetEnabled(false)
	l.AdditionalShortHelpKeys = func() []key.Binding { return help }
	return l
}

func load(title, crumb string, help []key.Binding, fetch func(context.Context) ([]list.Item, error)) tea.Cmd {
	return func() tea.Msg {
		items, err := fetch(context.Background())
		return loadedMsg{title: title, crumb: crumb, help: help, items: items, err: err}
	}
}

func openStream(title, crumb string, help []key.Binding, next pageFunc) tea.Cmd {
	s := &stream{next: next}
	return func() tea.Msg {
		items, more, err := next(context.Background())
		return streamMsg{s: s, title: title, crumb: crumb, help: help, items: items, more: more, push: true, err: err}
	}
}

func nextPage(s *stream) tea.Cmd {
	return func() tea.Msg {
		items, more, err := s.next(context.Background())
		return streamMsg{s: s, items: items, more: more, err: err}
	}
}

func showText(res item, crumb, header, content, filename string) tea.Cmd {
	return func() tea.Msg {
		return pagerMsg{res: res, crumb: crumb, header: header, content: content, filename: filename}
	}
}

func (m model) secret(it item, action string) tea.Cmd {
	return func() tea.Msg {
		value, err := m.az.secretValue(context.Background(), it.account, it.title)
		return secretMsg{res: it, value: value, action: action, err: err}
	}
}

func (m model) loadAll(refresh bool) tea.Cmd {
	return tea.Batch(
		func() tea.Msg {
			subs, err := m.az.subscriptions(context.Background())
			return subsMsg{items: subs, refresh: refresh, err: err}
		},
		func() tea.Msg {
			resources, err := m.az.allResources(context.Background())
			return resourcesMsg{resources: resources, refresh: refresh, err: err}
		},
	)
}

func (m model) fetch(src *source, title string, push, reset bool) tea.Cmd {
	src.fetching = true
	gen, marker := src.gen, src.marker
	account, accountID, containerName, prefix := src.account, src.accountID, src.container, src.prefix
	etag, access := src.etag, src.access
	return func() tea.Msg {
		items, next, err := m.az.page(context.Background(), account, containerName, prefix, marker)
		for i := range items {
			it := items[i].(item)
			it.id = accountID
			if containerName != "" {
				it.etag, it.access = etag, access
			}
			items[i] = it
		}
		return pageMsg{src: src, gen: gen, title: title, items: items, next: next, err: err, push: push, reset: reset}
	}
}

func (m model) count(it item) tea.Cmd {
	return func() tea.Msg {
		return countMsg{key: it.countKey(), text: m.az.countChildren(context.Background(), it.account, it.container, it.prefix)}
	}
}

func (m *model) startDownload(it item) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	path, _ := localPath(it.container, it.prefix)
	m.dl = &dlState{it: it, path: path, ctx: ctx, cancel: cancel, scanning: true}
	az := m.az
	return func() tea.Msg {
		files, err := az.planDownload(ctx, it.account, it.container, it.prefix, it.kind == kindBlob)
		return planMsg{files: files, err: err}
	}
}

func listen(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

func (m model) runDownload() tea.Cmd {
	dl := m.dl
	dl.confirm = false
	dl.ch = make(chan tea.Msg, 16)
	ctx, account, containerName, files := dl.ctx, dl.it.account, dl.it.container, dl.files
	go func() {
		err := m.az.downloadFiles(ctx, account, containerName, files, func(done int, bytes int64) {
			select {
			case dl.ch <- dlProgressMsg{done: done, bytes: bytes}:
			default:
			}
		})
		dl.ch <- dlDoneMsg{err: err}
	}()
	return listen(dl.ch)
}

func (m model) dlStatus() string {
	dl := m.dl
	switch {
	case dl.scanning:
		return m.spinner.View() + " scanning ./" + dl.path + "… · esc cancel"
	case dl.confirm:
		return warnStyle.Render(fmt.Sprintf("download %d file(s), %s to ./%s ?", len(dl.files), humanSize(dl.total), dl.path)) + rightStyle.Render("  y/enter yes · n/esc no")
	}
	pct := 0.0
	if dl.total > 0 {
		pct = float64(dl.bytes) / float64(dl.total)
	} else if len(dl.files) > 0 {
		pct = float64(dl.done) / float64(len(dl.files))
	}
	return fmt.Sprintf("%s %d/%d files · %s / %s", m.bar.ViewAs(min(pct, 1)), dl.done, len(dl.files), humanSize(dl.bytes), humanSize(dl.total)) + rightStyle.Render(" · esc cancel")
}

func (m model) details(it item) tea.Cmd {
	return func() tea.Msg {
		content, err := m.az.details(context.Background(), it.id)
		return detailsMsg{res: it, content: content, err: err}
	}
}

func (m model) preview(it item) tea.Cmd {
	return func() tea.Msg {
		p, err := m.az.preview(context.Background(), it.account, it.container, it.prefix)
		return previewMsg{res: it, data: p, err: err}
	}
}

func (m model) properties(it item) tea.Cmd {
	return func() tea.Msg {
		text, err := m.az.blobProperties(context.Background(), it.account, it.container, it.prefix)
		return propsMsg{res: it, text: text, err: err}
	}
}

func isBinary(data []byte) bool {
	if bytes.IndexByte(data, 0) >= 0 {
		return true
	}
	for i := 0; i < 4 && i <= len(data); i++ {
		if utf8.Valid(data[:len(data)-i]) {
			return false
		}
	}
	return true
}

func (m model) pushPager(title, crumb, header, content string, res item) model {
	p := newPager(header, content, m.width, m.listHeight()-2)
	m.stack = append(m.stack, level{title: title, crumb: crumb, detail: p, res: res})
	return m
}

func openInBrowser(url string) tea.Cmd {
	return func() tea.Msg {
		return statusMsg{info: "opened " + url, err: browser.OpenURL(url)}
	}
}

func (m model) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, m.loadAll(false))
}

func (m model) subscriptionItems() []list.Item {
	all := item{kind: kindAllResources, icon: iconAll, title: "All resources", desc: "loading resources…", subscription: allSubscriptions}
	if m.resources == nil {
		return append([]list.Item{all}, m.subs...)
	}
	total := 0
	for _, r := range m.resources {
		total += len(r)
	}
	all.desc = fmt.Sprintf("%d resources across %d subscriptions", total, len(m.subs))
	items := []list.Item{all}
	for _, s := range m.subs {
		it := s.(item)
		it.right = fmt.Sprintf("%d resources", len(m.resources[it.subscription]))
		items = append(items, it)
	}
	return items
}

func (m model) resourcesFor(sub, typ string) []list.Item {
	var src []list.Item
	if sub == allSubscriptions {
		for _, rs := range m.resources {
			for _, r := range rs {
				it := r.(item)
				it.desc += " · " + m.subNames[it.subscription]
				src = append(src, it)
			}
		}
		sortItems(src)
	} else {
		src = m.resources[sub]
	}
	var items []list.Item
	for _, r := range src {
		if typ == "" || r.(item).typ == typ {
			items = append(items, r)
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

func (m model) open(it item) tea.Cmd {
	switch it.kind {
	case kindSubscription, kindAllResources:
		items := m.resourcesFor(it.subscription, "")
		return load(it.title, it.title, resHelp, func(context.Context) ([]list.Item, error) {
			return items, nil
		})
	case kindResource:
		return m.details(it)
	case kindKeyVault:
		return load(it.title+" · secrets", it.title, secretHelp, func(ctx context.Context) ([]list.Item, error) {
			return m.az.secrets(ctx, it.title, it.id)
		})
	case kindSecret:
		return m.secret(it, "show")
	case kindServiceBus:
		return openStream(it.title+" · queues and topics", it.title, portalHelp, m.az.sbEntityPages(it.id))
	case kindTopic:
		return openStream(it.account+"/"+it.title+" · subscriptions", it.title, portalHelp, m.az.sbSubscriptionPages(it.id, it.container))
	case kindEventHubs:
		return openStream(it.title+" · event hubs", it.title, portalHelp, m.az.eventHubPages(it.id))
	case kindQueue, kindSBSubscription, kindEventHub:
		return m.loadChart(newChartView(it), true)
	case kindWebApp:
		return load(it.title+" · slots", it.title, portalHelp, func(ctx context.Context) ([]list.Item, error) {
			return m.az.slots(ctx, it.id)
		})
	case kindSlot:
		return load(it.account+" · "+it.title+" · app settings", it.title, secretHelp, func(ctx context.Context) ([]list.Item, error) {
			return m.az.appSettings(ctx, it)
		})
	case kindSetting:
		return showText(it, it.title, "app setting value", it.value, "")
	case kindBlob:
		return m.preview(it)
	case kindStorageAccount:
		return m.fetch(&source{account: it.account, accountID: it.id}, it.account, true, false)
	case kindContainer, kindFolder:
		return m.fetch(&source{account: it.account, accountID: it.id, container: it.container, etag: it.etag, access: it.access, prefix: it.prefix}, it.account+"/"+it.container+"/"+it.prefix, true, false)
	}
	return nil
}

func (m model) reload(lv *level) tea.Cmd {
	lv.restore = selectedKey(lv.list)
	lv.src.gen++
	lv.src.marker = nil
	lv.src.done = false
	return m.fetch(lv.src, lv.title, false, true)
}

func (m model) typeChoices() []list.Item {
	all := m.resourcesFor(m.subscription, "")
	counts := map[string]int{}
	for _, r := range all {
		counts[r.(item).typ]++
	}
	types := make([]string, 0, len(counts))
	for t := range counts {
		types = append(types, t)
	}
	sort.Strings(types)
	items := []list.Item{item{kind: kindTypeChoice, icon: iconFilter, title: "All types", desc: fmt.Sprintf("%d resources", len(all))}}
	for _, t := range types {
		items = append(items, item{kind: kindTypeChoice, icon: typeIcon(t), title: t, desc: fmt.Sprintf("%d resources", counts[t]), typ: t})
	}
	return items
}

func (m model) applyTypeFilter(typ string) (model, tea.Cmd) {
	m.stack = m.stack[:len(m.stack)-1]
	m.typeFilter = typ
	view := &m.stack[len(m.stack)-1].list
	view.Title = m.resourcesTitle()
	current := selectedKey(*view)
	cmd := view.SetItems(m.resourcesFor(m.subscription, typ))
	if !selectKey(view, current) {
		view.ResetSelected()
	}
	return m, cmd
}

func (m model) breadcrumb() string {
	crumbs := make([]string, 0, len(m.stack))
	for _, lv := range m.stack {
		crumbs = append(crumbs, lv.crumb)
	}
	text := strings.Join(crumbs, " › ")
	if over := lipgloss.Width(text) - (m.width - 2); over > 0 {
		text = "…" + ansi.TruncateLeft(text, over+1, "")
	}
	return crumbStyle.Render(text)
}

func (m model) selected() (item, bool) {
	if len(m.stack) == 0 {
		return item{}, false
	}
	top := m.stack[len(m.stack)-1]
	if top.detail != nil {
		return top.res, true
	}
	if top.chart != nil {
		return top.chart.target, true
	}
	it, ok := top.list.SelectedItem().(item)
	return it, ok
}

func (m model) copyTarget(it item) string {
	switch it.kind {
	case kindContainer, kindFolder, kindBlob:
		return blobURL(it.account, it.container, it.prefix)
	}
	return it.id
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

func (m model) listHeight() int {
	return m.height - 2
}

func (m model) after() tea.Cmd {
	if len(m.stack) == 0 {
		return nil
	}
	top := m.stack[len(m.stack)-1]
	if top.detail != nil || top.chart != nil {
		return nil
	}
	var cmds []tea.Cmd
	if src := top.src; src != nil && !src.done && !src.fetching && (top.list.FilterState() != list.Unfiltered || len(top.list.Items())-top.list.Index() <= prefetchThreshold) {
		cmds = append(cmds, m.fetch(src, top.title, false, false))
	}
	visible := top.list.VisibleItems()
	pager := top.list.Paginator
	start, end := pager.GetSliceBounds(len(visible))
	for _, li := range visible[start:end] {
		it, ok := li.(item)
		if !ok || (it.kind != kindContainer && it.kind != kindFolder) {
			continue
		}
		if _, ok := m.counts[it.countKey()]; !ok {
			m.counts[it.countKey()] = "…"
			cmds = append(cmds, m.count(it))
		}
	}
	return tea.Batch(cmds...)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	if m.err == nil && next.err != nil && len(next.stack) > 0 {
		next.infoID++
		id := next.infoID
		cmd = tea.Batch(cmd, tea.Tick(infoTimeout, func(time.Time) tea.Msg { return clearInfoMsg{id: id} }))
	}
	return next, tea.Batch(cmd, next.after())
}

func (m model) update(msg tea.Msg) (model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		for i := range m.stack {
			m.stack[i].list.SetSize(m.width, m.listHeight())
			if d := m.stack[i].detail; d != nil {
				d.setSize(m.width, m.listHeight()-2)
			}
		}
		return m, nil
	case loadedMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.stack = append(m.stack, level{list: m.newList(msg.items, msg.title, msg.help...), title: msg.title, crumb: msg.crumb})
		return m, nil
	case streamMsg:
		if msg.push {
			m.loading = false
		}
		msg.s.done = msg.err != nil || !msg.more
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		var cmd tea.Cmd
		if !msg.s.done {
			cmd = nextPage(msg.s)
		}
		if msg.push {
			m.stack = append(m.stack, level{list: m.newList(sortItems(msg.items), msg.title, msg.help...), stream: msg.s, title: msg.title, crumb: msg.crumb})
			return m, cmd
		}
		for i := range m.stack {
			if lv := &m.stack[i]; lv.stream == msg.s {
				current := selectedKey(lv.list)
				setItemsNow(&lv.list, sortItems(append(slices.Clone(lv.list.Items()), msg.items...)))
				selectKey(&lv.list, current)
				return m, cmd
			}
		}
		msg.s.done = true
		return m, nil
	case subsMsg:
		m.loading = m.pending != nil
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.subs = msg.items
		m.subNames = map[string]string{}
		for _, s := range msg.items {
			m.subNames[s.(item).subscription] = s.(item).title
		}
		if msg.refresh && len(m.stack) > 0 {
			l := &m.stack[0].list
			current := selectedKey(*l)
			cmd := l.SetItems(m.subscriptionItems())
			selectKey(l, current)
			return m, cmd
		}
		m.stack = append(m.stack, level{list: m.newList(m.subscriptionItems(), "Subscriptions", refreshKey, openKey, copyKey), title: "Subscriptions", crumb: "Subscriptions"})
		return m, nil
	case resourcesMsg:
		m.resourcesLoading = false
		if msg.err != nil {
			m.err = msg.err
			m.pending = nil
			m.loading = false
			return m, nil
		}
		m.resources = msg.resources
		var cmds []tea.Cmd
		if msg.refresh {
			cmds = append(cmds, m.flash("refreshed"))
		}
		for i, items := range [][]list.Item{m.subscriptionItems(), m.resourcesFor(m.subscription, m.typeFilter)} {
			if i >= len(m.stack) || m.stack[i].src != nil || m.stack[i].detail != nil || (i > 0 && !msg.refresh) {
				break
			}
			l := &m.stack[i].list
			current := selectedKey(*l)
			cmds = append(cmds, l.SetItems(items))
			selectKey(l, current)
		}
		if m.pending != nil {
			cmds = append(cmds, m.open(*m.pending))
			m.pending = nil
		}
		return m, tea.Batch(cmds...)
	case pagerMsg:
		m.loading = false
		content := msg.content
		if msg.filename != "" {
			content = highlight(content, msg.filename, "", m.width)
		}
		return m.pushPager(msg.res.title, msg.crumb, msg.header, content, msg.res), nil
	case secretMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		switch msg.action {
		case "reveal":
			m.revealed[msg.res.key()] = msg.value
			return m, nil
		case "copy":
			cmd := m.flash("copied value of " + msg.res.title)
			return m, tea.Batch(tea.SetClipboard(msg.value), cmd)
		}
		return m.pushPager(msg.res.title, msg.res.title, "secret value", msg.value, msg.res), nil
	case pageMsg:
		if msg.gen != msg.src.gen {
			return m, nil
		}
		msg.src.fetching = false
		if msg.push {
			m.loading = false
		}
		if msg.err != nil {
			msg.src.done = true
			m.err = msg.err
			return m, nil
		}
		msg.src.marker = msg.next
		msg.src.done = msg.next == nil
		if msg.push {
			l := m.newList(msg.items, msg.title, previewKey, downloadKey, openKey, copyKey, refreshKey)
			m.stack = append(m.stack, level{list: l, src: msg.src, title: msg.title, crumb: crumbFor(msg.src)})
			return m, nil
		}
		for i := range m.stack {
			if lv := &m.stack[i]; lv.src == msg.src {
				current := selectedKey(lv.list)
				items := append(slices.Clone(lv.list.Items()), msg.items...)
				if msg.reset {
					current, items = lv.restore, msg.items
				}
				setItemsNow(&lv.list, items)
				if !selectKey(&lv.list, current) && msg.reset {
					lv.list.ResetSelected()
				}
				return m, nil
			}
		}
		return m, nil
	case countMsg:
		m.counts[msg.key] = msg.text
		return m, nil
	case planMsg:
		if m.dl == nil {
			return m, nil
		}
		if msg.err != nil {
			m.dl = nil
			if errors.Is(msg.err, context.Canceled) {
				cmd := m.flash("download cancelled")
				return m, cmd
			}
			m.err = msg.err
			return m, nil
		}
		if len(msg.files) == 0 {
			m.dl = nil
			cmd := m.flash("nothing to download")
			return m, cmd
		}
		m.dl.scanning = false
		m.dl.files = msg.files
		for _, f := range msg.files {
			m.dl.total += f.size
		}
		if m.dl.it.kind == kindBlob {
			return m, m.runDownload()
		}
		m.dl.confirm = true
		return m, nil
	case dlProgressMsg:
		if m.dl == nil {
			return m, nil
		}
		m.dl.done = max(m.dl.done, msg.done)
		m.dl.bytes = max(m.dl.bytes, msg.bytes)
		return m, listen(m.dl.ch)
	case dlDoneMsg:
		dl := m.dl
		m.dl = nil
		if dl == nil {
			return m, nil
		}
		switch {
		case errors.Is(msg.err, context.Canceled):
			cmd := m.flash(fmt.Sprintf("download cancelled, %d of %d file(s) kept in ./%s", dl.done, len(dl.files), dl.path))
			return m, cmd
		case msg.err != nil:
			m.err = msg.err
			return m, nil
		}
		cmd := m.flash(fmt.Sprintf("downloaded %d file(s), %s → ./%s", len(dl.files), humanSize(dl.total), dl.path))
		return m, cmd
	case detailsMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		return m.pushPager(msg.res.title, msg.res.title, msg.res.typ, highlight(msg.content, "details.json", "", m.width), msg.res), nil
	case previewMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		d := msg.data
		header := fmt.Sprintf("%s · %s", cmp.Or(d.contentType, "unknown type"), humanSize(d.total))
		if int64(len(d.data)) < d.total {
			header += fmt.Sprintf(" · showing first %s", humanSize(int64(len(d.data))))
		}
		content := highlight(string(d.data), msg.res.prefix, d.contentType, m.width)
		if isBinary(d.data) {
			header += " · binary"
			content = "binary content, press d to download"
		}
		return m.pushPager(msg.res.title, msg.res.title, header, content, msg.res), nil
	case propsMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		return m.pushPager(msg.res.title, msg.res.title+" (properties)", "blob properties", highlight(msg.text, "properties.yaml", "", m.width), msg.res), nil
	case chartMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		msg.cv.known = msg.known
		msg.cv.setData(msg.data)
		msg.cv.from, msg.cv.to = msg.from, msg.to
		if msg.push {
			m.stack = append(m.stack, level{title: msg.cv.title(), crumb: "chart", chart: msg.cv})
		}
		return m, nil
	case statusMsg:
		m.err = msg.err
		if msg.err != nil {
			return m, nil
		}
		cmd := m.flash(msg.info)
		return m, cmd
	case clearInfoMsg:
		if msg.id == m.infoID && len(m.stack) > 0 {
			m.info, m.err = "", nil
		}
		return m, nil
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.dl != nil {
			switch {
			case m.dl.confirm:
				switch msg.String() {
				case "y", "enter":
					return m, m.runDownload()
				case "n", "esc":
					m.dl.cancel()
					m.dl = nil
					cmd := m.flash("download cancelled")
					return m, cmd
				}
				return m, nil
			case msg.String() == "esc":
				m.dl.cancel()
				return m, nil
			}
		}
		if len(m.stack) == 0 {
			if msg.String() == "q" {
				return m, tea.Quit
			}
			return m, nil
		}
		top := &m.stack[len(m.stack)-1]
		if top.detail == nil && top.list.FilterState() == list.Filtering {
			break
		}
		if top.detail != nil && top.detail.searching {
			return m, top.detail.update(msg)
		}
		switch msg.String() {
		case "q":
			return m, tea.Quit
		case "o":
			if it, ok := m.selected(); ok && it.id != "" {
				m.err, m.info = nil, ""
				if it.kind == kindContainer || it.kind == kindFolder || it.kind == kindBlob {
					return m, openInBrowser(containerPortalURL(it.id, it.container, it.etag, it.access))
				}
				return m, openInBrowser(portalURL(it.id))
			}
			return m, nil
		case "y":
			if it, ok := m.selected(); ok {
				switch v, revealed := m.revealed[it.key()]; {
				case it.kind == kindSetting:
					cmd := m.flash("copied value of " + it.title)
					return m, tea.Batch(tea.SetClipboard(it.value), cmd)
				case it.kind == kindSecret && revealed:
					cmd := m.flash("copied value of " + it.title)
					return m, tea.Batch(tea.SetClipboard(v), cmd)
				case it.kind == kindSecret:
					m.err = nil
					return m, m.secret(it, "copy")
				}
				if text := m.copyTarget(it); text != "" {
					m.err = nil
					cmd := m.flash("copied " + text)
					return m, tea.Batch(tea.SetClipboard(text), cmd)
				}
			}
			return m, nil
		case "d":
			if it, ok := m.selected(); ok && (it.kind == kindContainer || it.kind == kindFolder || it.kind == kindBlob) {
				m.err = nil
				if m.dl != nil {
					cmd := m.flash("a download is already running")
					return m, cmd
				}
				m.info = ""
				return m, m.startDownload(it)
			}
			return m, nil
		case "esc":
			if top.detail != nil && top.detail.query != "" {
				top.detail.clearSearch()
				return m, nil
			}
			if top.detail == nil && top.list.FilterState() == list.FilterApplied {
				current := selectedKey(top.list)
				var cmd tea.Cmd
				top.list, cmd = top.list.Update(msg)
				selectKey(&top.list, current)
				return m, cmd
			}
			if (top.detail != nil || top.list.FilterState() == list.Unfiltered) && len(m.stack) > 1 {
				m.stack = m.stack[:len(m.stack)-1]
				m.err = nil
				return m, nil
			}
		}
		if cv := top.chart; cv != nil && !m.loading {
			switch msg.String() {
			case "tab":
				cv.timeFocus = !cv.timeFocus
			case "up", "k":
				if cv.move(-1) {
					m.loading, m.err = true, nil
					return m, m.loadChart(cv, false)
				}
			case "down", "j":
				if cv.move(1) {
					m.loading, m.err = true, nil
					return m, m.loadChart(cv, false)
				}
			case "left", "h":
				if cv.pan(-1) {
					m.loading, m.err = true, nil
					return m, m.loadChart(cv, false)
				}
			case "right", "l":
				if cv.pan(1) {
					m.loading, m.err = true, nil
					return m, m.loadChart(cv, false)
				}
			case "r":
				m.loading, m.err = true, nil
				return m, m.loadChart(cv, false)
			}
			return m, nil
		}
		if top.chart != nil {
			return m, nil
		}
		if top.detail != nil {
			return m, top.detail.update(msg)
		}
		switch msg.String() {
		case "v":
			if it, ok := top.list.SelectedItem().(item); ok && !m.loading && (it.kind == kindSecret || it.kind == kindSetting) {
				if _, shown := m.revealed[it.key()]; shown {
					delete(m.revealed, it.key())
					return m, nil
				}
				if it.kind == kindSetting {
					m.revealed[it.key()] = it.value
					return m, nil
				}
				m.loading = true
				m.err = nil
				return m, m.secret(it, "reveal")
			}
		case "p":
			if it, ok := top.list.SelectedItem().(item); ok && !m.loading && it.kind == kindBlob {
				m.loading = true
				m.err, m.info = nil, ""
				return m, m.preview(it)
			}
		case "r":
			if m.loading {
				return m, nil
			}
			m.err, m.info = nil, ""
			if top.src != nil {
				clear(m.counts)
				return m, m.reload(top)
			}
			if len(m.stack) <= 2 && !m.resourcesLoading {
				m.loading = true
				m.resourcesLoading = true
				return m, m.loadAll(true)
			}
		case "t":
			if top.crumb == "type filter" {
				m.stack = m.stack[:len(m.stack)-1]
				m.err = nil
				return m, nil
			}
			if len(m.stack) == 2 && !m.loading {
				m.stack = append(m.stack, level{list: m.newList(m.typeChoices(), "Filter "+m.subscriptionName+" by type"), crumb: "type filter"})
				return m, nil
			}
		case "i":
			if it, ok := top.list.SelectedItem().(item); ok && !m.loading {
				switch {
				case it.kind.isResource():
					m.loading = true
					m.err, m.info = nil, ""
					return m, m.details(it)
				case it.kind == kindBlob:
					m.loading = true
					m.err, m.info = nil, ""
					return m, m.properties(it)
				}
			}
		case "enter":
			if m.loading {
				return m, nil
			}
			m.info = ""
			it, ok := top.list.SelectedItem().(item)
			if !ok {
				return m, nil
			}
			if it.kind == kindTypeChoice {
				return m.applyTypeFilter(it.typ)
			}
			if it.kind == kindSubscription || it.kind == kindAllResources {
				m.subscription, m.subscriptionName, m.typeFilter = it.subscription, it.title, ""
				if m.resources == nil {
					m.pending = &it
					m.loading = true
					m.err = nil
					return m, nil
				}
			}
			if cmd := m.open(it); cmd != nil {
				m.loading = true
				m.err = nil
				return m, cmd
			}
			return m, nil
		}
	}
	if len(m.stack) == 0 {
		return m, nil
	}
	top := &m.stack[len(m.stack)-1]
	if top.detail != nil {
		return m, top.detail.update(msg)
	}
	if cv := top.chart; cv != nil {
		if m.loading {
			return m, nil
		}
		reload := false
		switch mm := msg.(type) {
		case tea.MouseWheelMsg:
			switch mm.Button {
			case tea.MouseWheelUp:
				reload = cv.move(-1)
			case tea.MouseWheelDown:
				reload = cv.move(1)
			}
		case tea.MouseClickMsg:
			if mm.Button == tea.MouseLeft {
				reload = cv.click(mm.X, mm.Y-1, m.listHeight())
			}
		}
		if reload {
			m.loading, m.err = true, nil
			return m, m.loadChart(cv, false)
		}
		return m, nil
	}
	if top.chart == nil {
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
			idx, ok := rowAt(top.list, mm.Y-1)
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
	}
	if kp, ok := msg.(tea.KeyPressMsg); ok && top.list.FilterState() != list.Filtering {
		switch {
		case key.Matches(kp, cursorUpKey):
			top.list.CursorUp()
			return m, nil
		case key.Matches(kp, cursorDownKey):
			top.list.CursorDown()
			return m, nil
		}
	}
	var cmd tea.Cmd
	top.list, cmd = top.list.Update(msg)
	return m, cmd
}

func (m model) View() tea.View {
	content := ""
	fetching := false
	loadingMore := ""
	var detail *pager
	var chart *chartView
	if len(m.stack) > 0 {
		top := m.stack[len(m.stack)-1]
		switch {
		case top.detail != nil:
			detail = top.detail
			content = detail.view(top.title)
		case top.chart != nil:
			chart = top.chart
			content = top.chart.view(m.width, m.listHeight())
		default:
			content = top.list.View()
			fetching = top.src != nil && top.src.fetching || top.stream != nil && !top.stream.done
			if top.src != nil && !top.src.done && top.list.FilterState() != list.Unfiltered {
				loadingMore = fmt.Sprintf(" loading more… %d loaded", len(top.list.Items()))
			}
		}
	}
	status := ""
	switch {
	case detail != nil && detail.searching:
		status = detail.status()
	case m.dl != nil:
		status = m.dlStatus()
	case loadingMore != "" && !m.loading && m.err == nil:
		status = m.spinner.View() + loadingMore
	case m.pending != nil:
		status = m.spinner.View() + " loading resources…"
	case m.loading || fetching:
		status = m.spinner.View() + " loading…"
	case m.resourcesLoading && m.err == nil:
		status = m.spinner.View() + " loading resources…"
	case m.err != nil:
		status = errStyle.Render("error: " + shortError(m.err))
	case m.info != "":
		status = infoStyle.Render(m.info)
	case detail != nil:
		status = detail.status()
	case chart != nil:
		status = rightStyle.Render("tab switch panel · ↑/↓ select · ←/→ earlier/later · r refresh · o portal · esc back")
	}
	v := tea.NewView(m.breadcrumb() + "\n" + content + "\n" + ansi.Truncate(status, m.width, "…"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
