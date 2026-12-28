package main

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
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
	requestTimeout    = time.Minute
)

type job func(context.Context) tea.Msg

type resultMsg struct {
	id  int
	msg tea.Msg
}

type levelView int

const (
	viewOther levelView = iota
	viewGroups
	viewResources
)

type loadedMsg struct {
	view  levelView
	title string
	crumb string
	items []item
	err   error
}

type textMsg struct {
	res     item
	crumb   string
	header  string
	content string
	err     error
}

type secretMsg struct {
	res    item
	value  string
	action string
	err    error
}

type countMsg struct {
	key  string
	text string
}

type statusMsg struct {
	info string
	err  error
}

type clearInfoMsg struct {
	id int
}

type level struct {
	view     levelView
	list     list.Model
	feed     *feed
	title    string
	crumb    string
	restore  string
	detail   *pager
	chart    *chartView
	pim      *pimPanel
	res      item
	key      string
	again    job
	scope    *scope
	expanded map[string]bool
	treeAll  bool
}

type scope struct {
	subscription, subscriptionName, group, typeFilter, tagFilter string
}

type model struct {
	az               *azure
	st               styles
	stack            []level
	cache            map[string]level
	subs             []item
	resources        map[string][]item
	allItems         []item
	resourcesLoading bool
	pending          *item
	subNames         map[string]string
	counts           map[string]string
	revealed         map[string]string
	subscription     string
	subscriptionName string
	group            string
	typeFilter       string
	tagFilter        string
	cmdline          *textinput.Model
	submit           func(model, string) (model, tea.Cmd)
	help             *helpView
	spinner          spinner.Model
	spinning         bool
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
	cancel           context.CancelFunc
	reqID            int
	openKey          string
	openJob          job
	state            localState
	homeFavorites    bool
}

func newModel(az *azure, st styles, state localState) model {
	sp := spinner.New(spinner.WithStyle(lipgloss.NewStyle().Foreground(col(st.Accent))))
	bar := progress.New(progress.WithWidth(24), progress.WithColors(col(st.AccentDim), col(st.Accent)))
	return model{az: az, st: st, spinner: sp, spinning: true, bar: bar, cache: map[string]level{}, counts: map[string]string{}, revealed: map[string]string{}, loading: true, resourcesLoading: true, state: state}
}

func (m model) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, m.loadAll(false))
}

func (m model) top() *level {
	return &m.stack[len(m.stack)-1]
}

func (m model) listHeight() int {
	return m.height - 2
}

func (m *model) flash(text string) tea.Cmd {
	m.info = text
	m.infoID++
	id := m.infoID
	return tea.Tick(infoTimeout, func(time.Time) tea.Msg { return clearInfoMsg{id: id} })
}

func (m *model) copyText(text, label string) tea.Cmd {
	m.err = nil
	return tea.Batch(tea.SetClipboard(text), m.flash("copied "+label))
}

func background(j job) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		return j(ctx)
	}
}

func (m *model) start(j job) tea.Cmd {
	m.abort()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	m.cancel = cancel
	m.openKey, m.openJob = "", nil
	m.loading, m.err, m.info = true, nil, ""
	id := m.reqID
	return func() tea.Msg {
		defer cancel()
		return resultMsg{id: id, msg: j(ctx)}
	}
}

func (m model) run(j job) (model, tea.Cmd) {
	cmd := m.start(j)
	return m, cmd
}

func (m *model) abort() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
		m.loading = false
	}
	if m.pending != nil {
		m.pending = nil
		m.loading = false
	}
	m.reqID++
}

func (m *model) settle(err error) bool {
	m.loading = false
	if err != nil {
		m.err = err
		return false
	}
	return true
}

func load(title, crumb string, fetch func(context.Context) ([]item, error)) job {
	return func(ctx context.Context) tea.Msg {
		items, err := fetch(ctx)
		return loadedMsg{title: title, crumb: crumb, items: items, err: err}
	}
}

func listJob(view levelView, title, crumb string, items []item) job {
	return func(context.Context) tea.Msg {
		return loadedMsg{view: view, title: title, crumb: crumb, items: items}
	}
}

func showText(res item, crumb string, fetch func(context.Context) (header, content string, err error)) job {
	return func(ctx context.Context) tea.Msg {
		header, content, err := fetch(ctx)
		return textMsg{res: res, crumb: crumb, header: header, content: content, err: err}
	}
}

func (m model) secret(it item, action string) job {
	return func(ctx context.Context) tea.Msg {
		if it.kind == kindKey {
			k, err := m.az.key(ctx, it.vault, it.title)
			return secretMsg{res: it, value: string(deref(deref(k.Key).KID)), action: action, err: err}
		}
		value, err := m.az.secretValue(ctx, it.vault, it.title)
		return secretMsg{res: it, value: value, action: action, err: err}
	}
}

func (m model) count(it item) tea.Cmd {
	b := it.blob
	return background(func(ctx context.Context) tea.Msg {
		return countMsg{key: b.key(), text: m.az.countChildren(ctx, b)}
	})
}

func (m model) details(it item) job {
	st, width := m.st, m.width
	return showText(it, it.title, func(ctx context.Context) (string, string, error) {
		content, err := m.az.details(ctx, it.id)
		if err != nil {
			return "", "", err
		}
		return it.typ, highlight(st, content, "details.json", "", width), nil
	})
}

func (m model) keyDetails(it item) job {
	st, width := m.st, m.width
	return showText(it, it.title, func(ctx context.Context) (string, string, error) {
		k, err := m.az.key(ctx, it.vault, it.title)
		if err != nil {
			return "", "", err
		}
		content, err := keyJSON(k)
		if err != nil {
			return "", "", err
		}
		return "key", highlight(st, content, "key.json", "", width), nil
	})
}

func (m model) preview(it item) job {
	st, width := m.st, m.width
	return showText(it, it.title, func(ctx context.Context) (string, string, error) {
		p, err := m.az.preview(ctx, it.blob)
		if err != nil {
			return "", "", err
		}
		header := fmt.Sprintf("%s · %s", cmp.Or(p.contentType, "unknown type"), humanSize(p.total))
		if int64(len(p.data)) < p.total {
			header += fmt.Sprintf(" · showing first %s", humanSize(int64(len(p.data))))
		}
		if isBinary(p.data) {
			return header + " · binary", "binary content, press d to download", nil
		}
		return header, highlight(st, string(p.data), it.blob.path, p.contentType, width), nil
	})
}

func (m model) properties(it item) job {
	st, width := m.st, m.width
	return showText(it, it.title+" (properties)", func(ctx context.Context) (string, string, error) {
		text, err := m.az.blobProperties(ctx, it.blob)
		if err != nil {
			return "", "", err
		}
		return "blob properties", highlight(st, text, "properties.yaml", "", width), nil
	})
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

func (m model) open(it item) job {
	switch it.kind {
	case kindSubscription:
		return listJob(viewGroups, it.title, it.title, groupItems(it.subscription, m.resourcesFor(it.subscription)))
	case kindAllResources, kindResourceGroup:
		return listJob(viewResources, m.resourcesTitle(), it.title, m.resourceItems())
	case kindResource:
		return m.details(it)
	case kindKeyVault:
		return openFeed(it.title+" · secrets, keys and certificates", it.title, false, true, func() pageFunc {
			return parallel(m.az.secretPages(it.title, it.id), skipForbidden(m.az.keyPages(it.title, it.id)), skipForbidden(m.az.certificatePages(it.title, it.id)))
		})
	case kindKey:
		return m.keyDetails(it)
	case kindCertificate:
		return showText(it, it.title, func(context.Context) (string, string, error) {
			return "certificate", strings.ReplaceAll(it.desc, " · ", "\n"), nil
		})
	case kindSecret:
		return showText(it, it.title, func(ctx context.Context) (string, string, error) {
			value, err := m.az.secretValue(ctx, it.vault, it.title)
			return "secret value", value, err
		})
	case kindServiceBus:
		return openFeed(it.title+" · queues and topics", it.title, false, true, func() pageFunc { return m.az.sbEntityPages(it.id) })
	case kindTopic:
		return openFeed(it.entity.namespace+"/"+it.title+" · subscriptions", it.title, false, true, func() pageFunc { return m.az.sbSubscriptionPages(it.id, it.entity.name) })
	case kindEventHubs:
		return openFeed(it.title+" · event hubs", it.title, false, true, func() pageFunc { return m.az.eventHubPages(it.id) })
	case kindQueue, kindSBSubscription, kindEventHub:
		return m.loadChart(newChartView(it, m.st), true)
	case kindWebApp:
		return openFeed(it.title+" · slots", it.title, false, false, func() pageFunc { return m.az.slotPages(it.id) })
	case kindSlot:
		return load(it.site.name+" · "+it.title+" · app settings", it.title, func(ctx context.Context) ([]item, error) {
			return m.az.appSettings(ctx, it)
		})
	case kindSetting:
		return showText(it, it.title, func(context.Context) (string, string, error) {
			return "app setting value", it.site.value, nil
		})
	case kindBlob:
		return m.preview(it)
	case kindStorageAccount:
		return m.openBlobs(it.id, blobRef{account: it.title}, it.title)
	case kindContainer, kindFolder:
		return m.openBlobs(it.id, it.blob, it.blob.account+"/"+it.blob.container+"/"+it.blob.path)
	}
	return nil
}

func (m model) openBlobs(accountID string, at blobRef, title string) job {
	return openFeed(title, crumbFor(at), true, false, func() pageFunc { return m.az.blobPages(accountID, at) })
}

func (m model) pushPager(title, crumb, header, content string, res item) model {
	p := newPager(m.st, header, content, m.width, m.listHeight()-2)
	m.stack = append(m.stack, level{title: title, crumb: crumb, detail: p, res: res})
	return m
}

func openInBrowser(url string) tea.Cmd {
	return func() tea.Msg {
		return statusMsg{info: "opened " + url, err: browser.OpenURL(url)}
	}
}

func (m model) selected() (item, bool) {
	if len(m.stack) == 0 {
		return item{}, false
	}
	top := m.top()
	if top.detail != nil {
		return top.res, true
	}
	if top.chart != nil {
		return top.chart.target, true
	}
	it, ok := top.list.SelectedItem().(item)
	return it, ok
}

func (m model) copyTarget(it item) (text, label string) {
	switch it.kind {
	case kindContainer, kindFolder, kindBlob:
		url := blobURL(it.blob)
		return url, url
	case kindSetting:
		return it.site.value, "value of " + it.title
	case kindSecret:
		return m.revealed[it.key()], "value of " + it.title
	}
	return it.id, it.id
}

func portalTarget(it item) string {
	if downloadable(it) {
		return containerPortalURL(it.id, it.blob)
	}
	return portalURL(it.id)
}

func (m model) breadcrumb() string {
	if len(m.stack) == 1 {
		return m.homeTabs()
	}
	crumbs := make([]string, 0, len(m.stack))
	for _, lv := range m.stack {
		crumbs = append(crumbs, lv.crumb)
	}
	text := strings.Join(crumbs, " › ")
	if over := lipgloss.Width(text) - (m.width - 2); over > 0 {
		text = "…" + ansi.TruncateLeft(text, over+1, "")
	}
	return m.st.crumb.Render(text)
}

func (m model) after() tea.Cmd {
	if len(m.stack) == 0 {
		return nil
	}
	top := m.top()
	if top.detail != nil || top.chart != nil {
		return nil
	}
	var cmds []tea.Cmd
	if f := top.feed; f != nil && f.lazy && !f.done && !f.fetching && (top.list.FilterState() != list.Unfiltered || len(top.list.Items())-top.list.Index() <= prefetchThreshold) {
		cmds = append(cmds, background(f.pull(false, false)))
	}
	visible := top.list.VisibleItems()
	start, end := top.list.Paginator.GetSliceBounds(len(visible))
	for _, li := range visible[start:end] {
		it, ok := li.(item)
		if !ok || (it.kind != kindContainer && it.kind != kindFolder) {
			continue
		}
		if _, ok := m.counts[it.blob.key()]; !ok {
			m.counts[it.blob.key()] = "…"
			cmds = append(cmds, m.count(it))
		}
	}
	return tea.Batch(cmds...)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	next.syncTree()
	if m.err == nil && next.err != nil && len(next.stack) > 0 {
		next.infoID++
		id := next.infoID
		cmd = tea.Batch(cmd, tea.Tick(infoTimeout, func(time.Time) tea.Msg { return clearInfoMsg{id: id} }))
	}
	cmd = tea.Batch(cmd, next.after())
	if !next.spinning && next.busy() {
		next.spinning = true
		cmd = tea.Batch(cmd, next.spinner.Tick)
	}
	return next, cmd
}

func (m model) busy() bool {
	if m.loading || m.resourcesLoading || m.pending != nil || (m.dl != nil && m.dl.scanning) {
		return true
	}
	if p := m.homePim(); p != nil && p.loading {
		return true
	}
	return len(m.stack) > 0 && m.top().feed != nil && m.top().feed.fetching
}

func (m model) onResult(msg resultMsg) (model, tea.Cmd) {
	if msg.id != m.reqID {
		return m, nil
	}
	key, again, depth := m.openKey, m.openJob, len(m.stack)
	m.cancel, m.openKey, m.openJob = nil, "", nil
	next, cmd := m.update(msg.msg)
	if key != "" && len(next.stack) == depth+1 {
		top := next.top()
		top.key = key
		if top.feed == nil {
			top.again = again
		}
	}
	return next, cmd
}

func (m model) update(msg tea.Msg) (model, tea.Cmd) {
	switch msg := msg.(type) {
	case resultMsg:
		return m.onResult(msg)
	case refreshMsg:
		return m.onRefresh(msg)
	case tea.WindowSizeMsg:
		return m.resize(msg), nil
	case loadedMsg:
		if !m.settle(msg.err) {
			return m, nil
		}
		m.stack = append(m.stack, level{view: msg.view, list: m.newList(rows(msg.items), msg.title), title: msg.title, crumb: msg.crumb})
		return m, nil
	case feedMsg:
		return m.onFeed(msg)
	case subsMsg:
		return m.onSubs(msg)
	case resourcesMsg:
		return m.onResources(msg)
	case textMsg:
		if !m.settle(msg.err) {
			return m, nil
		}
		return m.pushPager(msg.res.title, msg.crumb, msg.header, msg.content, msg.res), nil
	case secretMsg:
		return m.onSecret(msg)
	case countMsg:
		m.counts[msg.key] = msg.text
		return m, nil
	case planMsg:
		return m.onPlan(msg)
	case dlProgressMsg:
		return m.onProgress(msg)
	case dlDoneMsg:
		return m.onDownloaded(msg)
	case chartMsg:
		return m.onChart(msg), nil
	case pimRolesMsg:
		return m.onPimRoles(msg)
	case pimActivatedMsg:
		return m.onPimActivated(msg)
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
		if !m.busy() {
			m.spinning = false
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	case tea.KeyPressMsg:
		return m.onKey(msg)
	}
	if m.help != nil {
		return m.helpMouse(msg), nil
	}
	if m.cmdline != nil {
		var cmd tea.Cmd
		*m.cmdline, cmd = m.cmdline.Update(msg)
		return m, cmd
	}
	if len(m.stack) == 0 {
		return m, nil
	}
	top := m.top()
	switch {
	case top.detail != nil:
		return m, top.detail.update(msg)
	case top.chart != nil:
		return m.chartMouse(msg, top.chart)
	}
	return m.updateList(msg)
}

func (m model) resize(msg tea.WindowSizeMsg) model {
	m.width, m.height = msg.Width, msg.Height
	for i := range m.stack {
		m.stack[i] = m.sized(m.stack[i])
	}
	if len(m.stack) > 0 {
		m.sizeHomeList(&m.stack[0].list)
		if p := m.homePim(); p != nil {
			m.sizePim(p)
		}
	}
	return m
}

func (m model) onSecret(msg secretMsg) (model, tea.Cmd) {
	if !m.settle(msg.err) {
		return m, nil
	}
	if msg.action == "reveal" {
		m.revealed[msg.res.key()] = msg.value
		return m, nil
	}
	cmd := m.copyText(msg.value, "value of "+msg.res.title)
	return m, cmd
}

func (m model) onChart(msg chartMsg) model {
	if !m.settle(msg.err) {
		return m
	}
	msg.cv.known = msg.known
	msg.cv.setData(msg.data)
	msg.cv.from, msg.cv.to = msg.from, msg.to
	if msg.push {
		m.stack = append(m.stack, level{title: msg.cv.title(), crumb: "chart", chart: msg.cv})
	}
	return m
}

func (m model) onKey(msg tea.KeyPressMsg) (model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	if m.help != nil {
		return m.helpKey(msg)
	}
	if m.dl != nil {
		if next, cmd, ok := m.downloadKey(msg); ok {
			return next, cmd
		}
	}
	if len(m.stack) == 0 {
		if msg.String() == "q" {
			return m, tea.Quit
		}
		return m, nil
	}
	if m.cmdline != nil {
		return m.commandKey(msg)
	}
	top := m.top()
	if top.detail == nil && top.list.FilterState() == list.Filtering {
		return m.updateList(msg)
	}
	if top.detail != nil && top.detail.searching {
		return m, top.detail.update(msg)
	}
	if msg.String() == "esc" && (m.cancel != nil || m.pending != nil) {
		m.abort()
		cmd := m.flash("cancelled")
		return m, cmd
	}
	if top.pim != nil {
		if next, cmd, ok := m.pimKey(msg, top); ok {
			return next, cmd
		}
	}
	if next, cmd, ok := m.globalKey(msg, top); ok {
		return next, cmd
	}
	switch {
	case top.detail != nil:
		return m, top.detail.update(msg)
	case top.chart != nil:
		return m.chartKey(msg, top.chart)
	}
	return m.listKey(msg, top)
}

func (m model) globalKey(msg tea.KeyPressMsg, top *level) (model, tea.Cmd, bool) {
	switch msg.String() {
	case "q":
		return m, tea.Quit, true
	case "o":
		if it, ok := m.selected(); ok && it.id != "" {
			m.err, m.info = nil, ""
			return m, openInBrowser(portalTarget(it)), true
		}
		return m, nil, true
	case "y":
		next, cmd := m.copySelected()
		return next, cmd, true
	case "d":
		next, cmd := m.download()
		return next, cmd, true
	case "f":
		next, cmd := m.toggleFavorite()
		return next, cmd, true
	case "tab":
		if len(m.stack) == 1 && top.detail == nil {
			next, cmd := m.setHomeTab(!m.homeFavorites)
			return next, cmd, true
		}
		return m, nil, false
	case ":":
		next, cmd := m.openCommand()
		return next, cmd, true
	case "?":
		m.help, m.err, m.info = &helpView{}, nil, ""
		return m, nil, true
	case "esc":
		return m.back(msg, top)
	}
	return m, nil, false
}

func (m model) copySelected() (model, tea.Cmd) {
	it, ok := m.selected()
	if !ok {
		return m, nil
	}
	if _, revealed := m.revealed[it.key()]; it.kind == kindKey || (it.kind == kindSecret && !revealed) {
		return m.run(m.secret(it, "copy"))
	}
	if text, label := m.copyTarget(it); text != "" {
		cmd := m.copyText(text, label)
		return m, cmd
	}
	return m, nil
}

func (m model) back(msg tea.KeyPressMsg, top *level) (model, tea.Cmd, bool) {
	if top.detail != nil && top.detail.query != "" {
		top.detail.clearSearch()
		return m, nil, true
	}
	if top.detail == nil && top.list.FilterState() == list.FilterApplied {
		current := selectedKey(top.list)
		var cmd tea.Cmd
		top.list, cmd = top.list.Update(msg)
		selectKey(&top.list, current)
		return m, cmd, true
	}
	if (top.detail != nil || top.list.FilterState() == list.Unfiltered) && len(m.stack) > 1 {
		m.remember(*top)
		m.stack = m.stack[:len(m.stack)-1]
		m.err = nil
		if s := m.top().scope; s != nil {
			m.subscription, m.subscriptionName, m.group, m.typeFilter, m.tagFilter = s.subscription, s.subscriptionName, s.group, s.typeFilter, s.tagFilter
			m.top().scope = nil
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m model) View() tea.View {
	content, loadingMore := "", ""
	fetching := false
	var detail *pager
	var chart *chartView
	if len(m.stack) > 0 {
		top := m.top()
		switch {
		case top.detail != nil:
			detail = top.detail
			content = detail.view(top.title)
		case top.chart != nil:
			chart = top.chart
			content = chart.view(m.width, m.listHeight())
		default:
			view := top.list
			view.SetShowStatusBar(len(view.VisibleItems()) > 0)
			content = view.View()
			if top.pim != nil {
				content = m.pimView(content, top.pim)
			}
			if f := top.feed; f != nil {
				fetching = f.fetching
				if f.lazy && !f.done && top.list.FilterState() != list.Unfiltered {
					loadingMore = fmt.Sprintf(" loading more… %d loaded", len(f.items))
				}
			}
		}
	}
	screen := m.breadcrumb() + "\n" + content + "\n" + ansi.Truncate(m.status(detail, chart, fetching, loadingMore), m.width, "…")
	if m.help != nil {
		screen = m.helpPage()
	}
	v := tea.NewView(screen)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m model) status(detail *pager, chart *chartView, fetching bool, loadingMore string) string {
	switch {
	case m.cmdline != nil:
		return m.cmdline.View()
	case detail != nil && detail.searching:
		return detail.status()
	case m.dl != nil:
		return m.dlStatus()
	case loadingMore != "" && !m.loading && m.err == nil:
		return m.spinner.View() + loadingMore
	case m.pending != nil:
		return m.spinner.View() + " loading resources…"
	case m.loading || fetching:
		return m.spinner.View() + " loading…"
	case m.resourcesLoading && m.err == nil:
		return m.spinner.View() + " loading resources…"
	case m.err != nil:
		return m.st.err.Render("error: " + shortError(m.err))
	case m.info != "":
		return m.st.info.Render(m.info)
	case detail != nil && detail.query != "":
		return detail.status()
	}
	left := ""
	if it, ok := m.selected(); ok && detail == nil && chart == nil && len(actionKeys(it)) > 0 {
		left = m.st.muted.Render(strings.Join(actionKeys(it), " · "))
	}
	gap := max(0, m.width-lipgloss.Width(left)-lipgloss.Width(helpHint)-1)
	if left != "" {
		gap = max(1, gap)
	}
	return left + strings.Repeat(" ", gap) + m.st.muted.Render(helpHint)
}

func actionKeys(it item) []string {
	switch {
	case it.kind.isResource():
		return []string{"i info", "f favorite"}
	case it.kind == kindSubscription, it.kind == kindResourceGroup:
		return []string{"i info"}
	case it.kind == kindBlob:
		return []string{"p preview", "i properties", "d download"}
	case it.kind == kindContainer, it.kind == kindFolder:
		return []string{"d download"}
	case it.kind == kindSecret, it.kind == kindSetting:
		return []string{"v reveal"}
	case it.kind == kindKey:
		return []string{"v json"}
	}
	return nil
}
