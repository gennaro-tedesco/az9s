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
		{kind: kindKeyVault, title: "kv-pay", typ: "microsoft.keyvault/vaults", group: "rg-pay", subscription: "s1", tags: []string{"env=prod", "team=pay"}},
		{kind: kindResource, title: "law-shared", typ: "microsoft.operationalinsights/workspaces", group: "rg-shared", subscription: "s1", tags: []string{"env=prod"}},
		{kind: kindServiceBus, title: "sb-pay", typ: "microsoft.servicebus/namespaces", group: "RG-PAY", subscription: "s1", tags: []string{"env=dev"}},
		{kind: kindKeyVault, title: "kv-shared", typ: "Microsoft.KeyVault/vaults", group: "rg-shared", subscription: "s1"},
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
	m := newModel(nil, newStyles(themes[defaultTheme]))
	m.width, m.height = 80, 40
	m.loading, m.resourcesLoading = false, false
	m.resources = map[string][]item{"s1": testResources()}
	m.subs = []item{{kind: kindSubscription, title: "sub", subscription: "s1"}}
	m.subNames = map[string]string{"s1": "sub"}
	m.indexResources()
	m.stack = []level{{list: m.newList(m.subscriptionItems(), "Subscriptions"), crumb: "Subscriptions"}}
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

func TestGroupItems(t *testing.T) {
	items := groupItems("s1", testResources())
	if got, want := titles(items), []string{"All resources", "rg-pay", "rg-shared"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if items[0].desc != "4 resources across 2 resource groups" || items[1].right != "2 resources" || items[1].desc != "" {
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

func TestHelpToggles(t *testing.T) {
	m := homeModel()
	m = press(m, '?')
	if m.top().crumb != helpCrumb || m.top().detail == nil {
		t.Fatalf("help not opened, top crumb %q", m.top().crumb)
	}
	m = press(m, '?')
	if len(m.stack) != 1 {
		t.Fatalf("? did not close help, depth %d", len(m.stack))
	}
	m = press(m, '?')
	m = press(m, tea.KeyEscape)
	if len(m.stack) != 1 {
		t.Fatalf("esc did not close help, depth %d", len(m.stack))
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

func TestFooterShowsOnlyHelpHint(t *testing.T) {
	m := openRow(t, homeModel(), "sub")
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if got := strings.TrimSpace(lines[len(lines)-1]); got != helpHint {
		t.Fatalf("footer %q", got)
	}
	if strings.Contains(ansi.Strip(m.View().Content), "filter type") || m.top().list.ShowHelp() {
		t.Fatal("list key legend still shown")
	}
	m = press(m, '?')
	if m.top().detail.numbers {
		t.Fatal("pager shows line numbers by default")
	}
	if got := ansi.Strip(m.status(m.top().detail, nil, false, "")); got != helpHint {
		t.Fatalf("pager footer %q", got)
	}
}
