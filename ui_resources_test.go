package main

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func testResources() []item {
	return []item{
		{kind: kindKeyVault, id: "/r/kv-pay", title: "kv-pay", typ: "microsoft.keyvault/vaults", group: "rg-pay", subscription: "s1", tags: []string{"env=prod", "team=pay"}},
		{kind: kindResource, id: "/r/law-shared", title: "law-shared", typ: "microsoft.operationalinsights/workspaces", group: "rg-shared", subscription: "s1", tags: []string{"env=prod"}},
		{kind: kindServiceBus, id: "/r/sb-pay", title: "sb-pay", typ: "microsoft.servicebus/namespaces", group: "RG-PAY", subscription: "s1", tags: []string{"env=dev"}},
		{kind: kindKeyVault, id: "/r/kv-shared", title: "kv-shared", typ: "Microsoft.KeyVault/vaults", group: "rg-shared", subscription: "s1"},
	}
}

func titles(items []item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.title
	}
	return out
}

func TestFilterResourcesCombinesTypeAndTag(t *testing.T) {
	cases := []struct {
		typ, tag string
		want     []string
	}{
		{"", "", []string{"kv-pay", "law-shared", "sb-pay", "kv-shared"}},
		{"microsoft.keyvault/vaults", "", []string{"kv-pay", "kv-shared"}},
		{"", "env=prod", []string{"kv-pay", "law-shared"}},
		{"microsoft.keyvault/vaults", "env=prod", []string{"kv-pay"}},
		{"", "env=staging", nil},
	}
	for _, c := range cases {
		if got := titles(filterResources(testResources(), c.typ, c.tag)); !slices.Equal(got, c.want) {
			t.Errorf("filter(%q, %q) = %v, want %v", c.typ, c.tag, got, c.want)
		}
	}
}

func TestTagPairs(t *testing.T) {
	got := tagPairs(map[string]any{"team": "pay", "env": "prod"})
	if want := []string{"env=prod", "team=pay"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := tagPairs(nil); len(got) != 0 {
		t.Fatalf("got %v for nil tags", got)
	}
}

func TestCommandType(t *testing.T) {
	cases := []struct {
		in   string
		typ  string
		isOK bool
	}{
		{"kv", "microsoft.keyvault/vaults", true},
		{"all", "", true},
		{"microsoft.sql/servers", "microsoft.sql/servers", true},
		{"nope", "nope", false},
	}
	for _, c := range cases {
		if typ, ok := commandType(c.in); typ != c.typ || ok != c.isOK {
			t.Errorf("commandType(%q) = %q, %v", c.in, typ, ok)
		}
	}
}

func homeModel() model {
	m := newModel(nil, newStyles(themes[defaultTheme]), localState{})
	m.width, m.height = 80, 40
	m.loading, m.resourcesLoading = false, false
	m.resources = map[string][]item{"s1": testResources()}
	m.subs = []item{{kind: kindSubscription, title: "sub", subscription: "s1"}}
	m.subNames = map[string]string{"s1": "sub"}
	m.indexResources()
	home := m.newList(m.homeItems(), "")
	m.sizeHomeList(&home)
	m.stack = []level{{list: home, title: m.homeCrumb(), crumb: m.homeCrumb()}}
	return m
}

func press(m model, code rune) model {
	next, _ := m.Update(tea.KeyPressMsg{Code: code})
	return next.(model)
}

func openRow(t *testing.T, m model, title string) model {
	t.Helper()
	for _, li := range m.top().list.Items() {
		if it := li.(item); it.title == title {
			next, cmd := m.enter(it, true)
			done, _ := next.Update(cmd())
			return done.(model)
		}
	}
	t.Fatalf("no row %q in %q", title, m.top().crumb)
	return m
}

func rowTitles(m model) []string {
	var out []string
	for _, li := range m.top().list.Items() {
		out = append(out, li.(item).title)
	}
	return out
}

func TestEnterAfterFailedResourcesReloads(t *testing.T) {
	m := homeModel()
	m.resources = nil
	m.top().list.Select(1)
	it := m.top().list.SelectedItem().(item)
	next, cmd := m.enter(it, true)
	if next.pending == nil || !next.resourcesLoading || cmd == nil {
		t.Fatalf("pending %v, resourcesLoading %v, cmd nil %v: enter must reload resources", next.pending != nil, next.resourcesLoading, cmd == nil)
	}
	next, _ = next.onResources(resourcesMsg{resources: map[string][]item{"s1": testResources()}, refresh: true})
	if next.pending != nil || !next.loading {
		t.Fatalf("pending %v, loading %v: the subscription must open after the reload", next.pending != nil, next.loading)
	}
}

func TestGroupItems(t *testing.T) {
	items := groupItems("s1", testResources())
	if got, want := titles(items), []string{"All resources", "rg-pay", "rg-shared"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if items[0].desc != "4 resources across 2 resource groups" || items[1].desc != "2 resources" || items[1].right != "" {
		t.Fatalf("all row %q, group row desc %q right %q", items[0].desc, items[1].desc, items[1].right)
	}
	m := homeModel()
	if got := m.subscriptionItems()[1].(item).right; got != "2 resource groups" {
		t.Fatalf("subscription right %q", got)
	}
	if items[1].id != "/subscriptions/s1/resourceGroups/rg-pay" {
		t.Fatalf("id %q", items[1].id)
	}
}

func TestNavigateSubscriptionGroupsAndResources(t *testing.T) {
	m := openRow(t, homeModel(), "sub")
	if got, want := rowTitles(m), []string{"All resources", "rg-pay", "rg-shared"}; !slices.Equal(got, want) || m.top().view != viewGroups {
		t.Fatalf("groups level %v", got)
	}
	m = openRow(t, m, "rg-pay")
	if got, want := rowTitles(m), []string{"kv-pay", "sb-pay"}; !slices.Equal(got, want) {
		t.Fatalf("rg-pay resources %v", got)
	}
	if m.top().list.Title != "sub · rg-pay" || m.top().crumb != "rg-pay" {
		t.Fatalf("title %q crumb %q", m.top().list.Title, m.top().crumb)
	}
	m = press(m, tea.KeyEscape)
	m = openRow(t, m, "All resources")
	if got := rowTitles(m); len(got) != 4 || m.top().list.Title != "sub" {
		t.Fatalf("subscription all resources %v, title %q", got, m.top().list.Title)
	}
	m = press(press(m, tea.KeyEscape), tea.KeyEscape)
	m = openRow(t, m, "All resources")
	if got := rowTitles(m); len(got) != 4 || len(m.stack) != 2 || m.subscription != allSubscriptions {
		t.Fatalf("global all resources %v, depth %d", got, len(m.stack))
	}
}

func TestGlobalResourcesIncludeGroups(t *testing.T) {
	m := homeModel()
	m.resources["s1"] = append(m.resources["s1"],
		item{kind: kindResourceGroup, id: "/subscriptions/s1/resourceGroups/rg-pay", title: "rg-pay", typ: resourceGroupType, group: "rg-pay", subscription: "s1"},
		item{kind: kindResourceGroup, id: "/subscriptions/s1/resourceGroups/rg-empty", title: "rg-empty", typ: resourceGroupType, group: "rg-empty", subscription: "s1"},
	)
	m.indexResources()
	m.stack[0].list.SetItems(m.homeItems())
	if got := m.subscriptionItems()[0].(item).desc; got != "4 resources across 1 subscriptions" {
		t.Fatalf("home all row %q", got)
	}
	groups := groupItems("s1", m.resources["s1"])
	if got, want := titles(groups), []string{"All resources", "rg-empty", "rg-pay", "rg-shared"}; !slices.Equal(got, want) {
		t.Fatalf("groups %v", got)
	}
	if groups[0].desc != "4 resources across 3 resource groups" || groups[1].desc != "0 resources" || groups[2].desc != "2 resources" {
		t.Fatalf("all row %q, rg-empty %q, rg-pay %q", groups[0].desc, groups[1].desc, groups[2].desc)
	}
	m = openRow(t, m, "All resources")
	if got := rowTitles(m); len(got) != 6 || !slices.Contains(got, "rg-pay") {
		t.Fatalf("global rows %v", got)
	}
	m = openRow(t, m, "rg-pay")
	if got, want := rowTitles(m), []string{"kv-pay", "sb-pay"}; !slices.Equal(got, want) || m.subscription != "s1" || m.top().list.Title != "sub · rg-pay" {
		t.Fatalf("rg-pay rows %v, subscription %q, title %q", got, m.subscription, m.top().list.Title)
	}
	m = press(m, tea.KeyEscape)
	if m.subscription != allSubscriptions || m.group != "" || len(m.resourceItems()) != 6 {
		t.Fatalf("after back: subscription %q group %q", m.subscription, m.group)
	}
	m = openRow(t, m, "rg-pay")
	m, _ = m.runCommand("kv")
	if got, want := rowTitles(m), []string{"kv-pay", "kv-shared"}; !slices.Equal(got, want) || len(m.stack) != 2 || m.subscription != allSubscriptions {
		t.Fatalf(":kv from group: %v depth %d subscription %q", got, len(m.stack), m.subscription)
	}
}

func TestFiltersAreScopedToGroup(t *testing.T) {
	m := openRow(t, openRow(t, homeModel(), "sub"), "rg-shared")
	m, _ = m.applyFilters("microsoft.keyvault/vaults", "")
	if got, want := rowTitles(m), []string{"kv-shared"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if title := m.top().list.Title; title != "sub · rg-shared · microsoft.keyvault/vaults" {
		t.Fatalf("title %q", title)
	}
	if got := titles(m.tagChoices()); !slices.Equal(got, []string{"All tags"}) {
		t.Fatalf("tag choices %v", got)
	}
}

func TestCommandsOpenAllResources(t *testing.T) {
	m := openRow(t, openRow(t, homeModel(), "sub"), "rg-pay")
	m, _ = m.runCommand("kv")
	if got, want := rowTitles(m), []string{"kv-pay", "kv-shared"}; !slices.Equal(got, want) || len(m.stack) != 3 || m.top().crumb != "All resources" {
		t.Fatalf("in subscription: %v depth %d", got, len(m.stack))
	}
	m, _ = m.runCommand("all")
	if n := len(rowTitles(m)); n != 4 || m.typeFilter != "" || m.tagFilter != "" {
		t.Fatalf("after :all %d rows", n)
	}
	m, _ = m.runCommand("sub")
	if len(m.stack) != 1 {
		t.Fatalf("after :sub depth %d", len(m.stack))
	}
	m, _ = m.runCommand("sb")
	if got := rowTitles(m); !slices.Equal(got, []string{"sb-pay"}) || len(m.stack) != 2 || m.subscription != allSubscriptions {
		t.Fatalf("from home: %v depth %d", got, len(m.stack))
	}
	m, _ = m.runCommand("bogus")
	if m.err == nil {
		t.Fatal("expected error for unknown command")
	}
}

func TestHomeTabsShowFavorites(t *testing.T) {
	m := homeModel()
	m.state.Favorites = []string{"/r/sb-pay"}
	tabs := ansi.Strip(m.homeTabs())
	if strings.ContainsAny(tabs, "╭╮╰╯─│") || strings.Contains(tabs, "\n") {
		t.Fatalf("tabs contain borders:\n%s", tabs)
	}
	if !strings.Contains(tabs, "Subscriptions  Favorites") {
		t.Fatalf("tabs are not adjacent:\n%s", tabs)
	}
	if strings.Count(ansi.Strip(m.View().Content), "Subscriptions") != 1 {
		t.Fatalf("home renders duplicate tab labels:\n%s", ansi.Strip(m.View().Content))
	}
	m = press(m, '\t')
	if !m.homeFavorites {
		t.Fatal("home did not switch to favorites")
	}
	if got, want := rowTitles(m), []string{"sb-pay"}; !slices.Equal(got, want) {
		t.Fatalf("favorite rows = %v, want %v", got, want)
	}
	m = press(m, '\t')
	if m.homeFavorites {
		t.Fatal("home did not switch back to subscriptions")
	}
	if got, want := rowTitles(m), []string{"All resources", "sub"}; !slices.Equal(got, want) {
		t.Fatalf("subscription rows = %v, want %v", got, want)
	}
}

func TestEmptyListShowsOneEmptyState(t *testing.T) {
	m := homeModel()
	m = press(m, '\t')
	content := ansi.Strip(m.View().Content)
	if got := strings.Count(strings.ToLower(content), "no items"); got != 1 {
		t.Fatalf("empty-state count = %d, want 1:\n%s", got, content)
	}
}

func TestFavoriteAndRecentCommands(t *testing.T) {
	m := homeModel()
	m.state.Favorites = []string{"/r/kv-pay"}
	m.state.Recent = []string{"/r/sb-pay", "/r/law-shared"}
	m, _ = m.runCommand("fav")
	if got, want := rowTitles(m), []string{"kv-pay"}; !slices.Equal(got, want) {
		t.Fatalf("favorite command rows = %v, want %v", got, want)
	}

	m = homeModel()
	m.state.Recent = []string{"/r/sb-pay", "/r/law-shared"}
	m, _ = m.runCommand("recent")
	if got, want := rowTitles(m), []string{"sb-pay", "law-shared"}; !slices.Equal(got, want) {
		t.Fatalf("recent command rows = %v, want %v", got, want)
	}
}

func TestToggleFavoritePersistsResourceID(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := homeModel()
	m.stack = append(m.stack, level{view: viewResources, list: m.newList(rows(testResources()), "resources")})
	m, _ = m.toggleFavorite()
	if !m.state.isFavorite("/r/kv-pay") {
		t.Fatal("selected resource was not favorited")
	}
	state, err := loadLocalState()
	if err != nil {
		t.Fatal(err)
	}
	if !state.isFavorite("/r/kv-pay") {
		t.Fatal("favorite was not persisted")
	}
}

func TestHelpToggles(t *testing.T) {
	m := homeModel()
	m = press(m, '?')
	if m.help == nil || len(m.stack) != 1 {
		t.Fatalf("help not opened, depth %d", len(m.stack))
	}
	m = press(m, '?')
	if m.help != nil {
		t.Fatal("? did not close help")
	}
	m = press(m, '?')
	m = press(m, tea.KeyEscape)
	if m.help != nil || len(m.stack) != 1 {
		t.Fatalf("esc did not close help, depth %d", len(m.stack))
	}
}

func TestHelpPageTabsAndScroll(t *testing.T) {
	m := homeModel()
	m.height = 20
	m = press(m, '?')
	page := func(m model) []string { return strings.Split(ansi.Strip(m.View().Content), "\n") }
	lines := page(m)
	if len(lines) != m.height {
		t.Fatalf("help has %d lines, want %d", len(lines), m.height)
	}
	if !strings.Contains(lines[0], "About  Keys  Commands") || lines[len(lines)-1] != helpLegend {
		t.Fatalf("tabs or legend missing:\n%s", strings.Join(lines, "\n"))
	}
	about := strings.Join(page(m), "\n")
	if m.help.tab != 0 || !strings.Contains(about, "A terminal browser for Azure subscriptions") {
		t.Fatalf("help does not open on About:\n%s", about)
	}
	if strings.Contains(about, "`") || strings.Contains(about, "**") {
		t.Fatalf("about markdown not rendered:\n%s", about)
	}
	m = press(m, tea.KeyRight)
	lines = page(m)
	if m.help.tab != 1 || !strings.Contains(lines[len(lines)-3], "more lines") {
		t.Fatalf("right did not open a scrollable keys tab: tab %d, %q", m.help.tab, lines[len(lines)-3])
	}
	first := lines[2]
	m = press(m, 'j')
	if page(m)[2] == first {
		t.Fatal("j did not scroll")
	}
	m = press(m, 'G')
	if strings.Contains(strings.Join(page(m), "\n"), "more lines") || !strings.Contains(strings.Join(page(m), "\n"), "top / bottom") {
		t.Fatal("G did not reach the end of the keys")
	}
	m = press(m, tea.KeyRight)
	if m.help.tab != 2 || m.help.scroll != 0 || !strings.Contains(strings.Join(page(m), "\n"), ":kv") {
		t.Fatalf("right did not open the commands tab: tab %d scroll %d", m.help.tab, m.help.scroll)
	}
	m = press(m, '1')
	if m.help.tab != 0 {
		t.Fatalf("1 went to tab %d, want About", m.help.tab)
	}
	m = press(m, tea.KeyLeft)
	if m.help.tab != 2 {
		t.Fatalf("left from About went to tab %d, want Commands", m.help.tab)
	}
}

func TestHelpSearch(t *testing.T) {
	m := press(homeModel(), '?')
	page := func() string { return ansi.Strip(m.View().Content) }
	typed := func(s string) {
		for _, r := range s {
			next, _ := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			m = next.(model)
		}
	}
	typed("/")
	if m.help.search != nil {
		t.Fatal("search opened on About")
	}
	typed("2/TAG filter")
	if got := page(); m.help.tab != 1 || !strings.Contains(got, "filter by tag") || strings.Contains(got, ":all") || strings.Contains(got, "filter by resource type") {
		t.Fatalf("search does not match every word in keys only:\n%s", got)
	}
	m = press(m, tea.KeyEnter)
	if !strings.Contains(page(), helpSearchLegend) || !strings.Contains(page(), "filter by tag") {
		t.Fatalf("enter did not keep the results:\n%s", page())
	}
	m = press(m, tea.KeyEscape)
	if m.help == nil || m.help.search != nil || !strings.Contains(page(), helpEntriesLegend) {
		t.Fatal("esc did not clear only the search")
	}
	typed("/q?hljk1")
	if m.help == nil || m.help.tab != 1 || m.help.search.Value() != "q?hljk1" || !strings.Contains(page(), "no matches") {
		t.Fatalf("shortcuts were not typed into the search:\n%s", page())
	}
	m = press(m, tea.KeyEscape)
	typed("/")
	next, _ := m.Update(tea.PasteMsg{Content: "storage"})
	m = next.(model)
	if !strings.Contains(page(), "blob properties") || strings.Contains(page(), ":st") {
		t.Fatalf("pasted group title not searched:\n%s", page())
	}
	m = press(press(m, tea.KeyEnter), tea.KeyRight)
	if m.help.search != nil || m.help.tab != 2 {
		t.Fatal("switching tab did not leave the search")
	}
	typed("/tag")
	if !strings.Contains(page(), ":all") || strings.Contains(page(), "filter by tag") {
		t.Fatalf("search does not match commands only:\n%s", page())
	}
	m = press(m, tea.KeyEscape)
	m = press(m, tea.KeyEscape)
	if m.help != nil {
		t.Fatal("esc did not close help")
	}
}

func TestPagingKeysHaveNoLetterAliases(t *testing.T) {
	l := homeModel().top().list
	if got := l.KeyMap.PrevPage.Keys(); !slices.Equal(got, []string{"left", "pgup"}) {
		t.Fatalf("prev page keys %v", got)
	}
	if got := l.KeyMap.NextPage.Keys(); !slices.Equal(got, []string{"right", "pgdown"}) {
		t.Fatalf("next page keys %v", got)
	}
}

func footer(m model) string {
	return ansi.Strip(m.status(m.top().detail, m.top().chart, false, ""))
}

func TestFooterShowsActionKeysAndHelpHint(t *testing.T) {
	m := homeModel()
	check := func(name, actions string) {
		t.Helper()
		got := footer(m)
		if !strings.HasPrefix(got, actions) || !strings.HasSuffix(got, helpHint) || ansi.StringWidth(got) != max(m.width-1, ansi.StringWidth(actions)+1+len(helpHint)) {
			t.Fatalf("%s: %q", name, got)
		}
	}
	check("home", "")
	m = openRow(t, m, "sub")
	m.top().list.Select(1)
	check("resource group row", "i info")
	m = openRow(t, m, "rg-pay")
	check("resource row", "i info · f favorite")
	m.stack = append(m.stack, level{list: m.newList(rows([]item{
		{kind: kindSecret, id: "/r/secret", title: "pw", vault: "kv"},
	}), "mixed"), crumb: "mixed"})
	check("secret row", "v reveal")
	if m.top().list.ShowHelp() {
		t.Fatal("list key legend still shown")
	}
}

func TestSpinnerTicksOnlyWhileBusy(t *testing.T) {
	m := homeModel()
	next, cmd := m.Update(m.spinner.Tick())
	m = next.(model)
	if m.spinning || cmd != nil {
		t.Fatalf("idle tick: spinning=%v cmd=%v, want stopped with no command", m.spinning, cmd != nil)
	}

	m.loading = true
	next, cmd = m.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
	m = next.(model)
	if !m.spinning || cmd == nil {
		t.Fatalf("busy update: spinning=%v cmd=%v, want restarted", m.spinning, cmd != nil)
	}

	next, cmd = m.Update(m.spinner.Tick())
	m = next.(model)
	if !m.spinning || cmd == nil {
		t.Fatalf("busy tick: spinning=%v cmd=%v, want next tick scheduled", m.spinning, cmd != nil)
	}
}

func TestEscOnHomeDoesNotQuit(t *testing.T) {
	m := homeModel()
	_, cmd := m.onKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatal("esc on the home screen quit the app")
		}
	}
}
