package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func msgsOf(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	select {
	case msg := <-ch:
		if batch, ok := msg.(tea.BatchMsg); ok {
			var out []tea.Msg
			for _, c := range batch {
				out = append(out, msgsOf(c)...)
			}
			return out
		}
		return []tea.Msg{msg}
	case <-time.After(20 * time.Millisecond):
		return nil
	}
}

func send(m model, msg tea.Msg) model {
	next, cmd := m.Update(msg)
	m = next.(model)
	for _, out := range msgsOf(cmd) {
		if fm, ok := out.(list.FilterMatchesMsg); ok {
			next, _ := m.Update(fm)
			m = next.(model)
		}
	}
	return m
}

func typeKeys(m model, text string) model {
	for _, r := range text {
		m = send(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func visibleTitles(m model) []string {
	var out []string
	for _, li := range m.top().list.VisibleItems() {
		out = append(out, li.(item).title)
	}
	return out
}

func selectRow(t *testing.T, m model, title string) model {
	t.Helper()
	if !selectKeyByTitle(&m.top().list, title) {
		t.Fatalf("no visible row %q in %v", title, visibleTitles(m))
	}
	return m
}

func selectKeyByTitle(l *list.Model, title string) bool {
	for i, li := range l.VisibleItems() {
		if li.(item).title == title {
			l.Select(i)
			return true
		}
	}
	return false
}

func TestTreeRows(t *testing.T) {
	src := append(testResources(), item{kind: kindResourceGroup, title: "rg-pay", group: "rg-pay", subscription: "s1"})
	got := treeRows(groupItems("s1", src), src, func(g string) bool { return g == "rg-pay" })
	if want := []string{"All resources", "rg-pay", "kv-pay", "sb-pay", "rg-shared"}; !slices.Equal(titles(got), want) {
		t.Fatalf("rows %v, want %v", titles(got), want)
	}
	if got[0].tree != treeTop || got[1].tree != treeGroup || got[2].tree != treeLeaf || got[4].tree != treeGroup {
		t.Fatalf("tree rows %v %v %v %v", got[0].tree, got[1].tree, got[2].tree, got[4].tree)
	}
	if testResources()[0].tree != treeNone {
		t.Fatalf("source items must stay untouched")
	}
}

func TestExpandCollapseGroups(t *testing.T) {
	m := selectRow(t, openRow(t, homeModel(), "sub"), "rg-pay")
	m = press(m, tea.KeyRight)
	if got, want := visibleTitles(m), []string{"All resources", "rg-pay", "kv-pay", "sb-pay", "rg-shared"}; !slices.Equal(got, want) {
		t.Fatalf("expanded %v", got)
	}
	screen := ansi.Strip(m.View().Content)
	for _, want := range []string{"▾ ", "▸ ", "├── ", "╰── ", "│   "} {
		if !strings.Contains(screen, want) {
			t.Fatalf("missing %q in\n%s", want, screen)
		}
	}
	lines := strings.Split(screen, "\n")
	top := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "▾ ") })
	bottom := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "╰── ") })
	if top < 0 || bottom <= top {
		t.Fatalf("no expanded group in\n%s", screen)
	}
	for _, l := range lines[top+1 : bottom] {
		if c := ansi.Cut(l, rowIndent, rowIndent+1); c != "│" && c != "├" {
			t.Fatalf("connector broken at %q in\n%s", l, screen)
		}
	}
	m = press(selectRow(t, m, "sb-pay"), tea.KeyLeft)
	if got := visibleTitles(m); len(got) != 3 || m.top().list.SelectedItem().(item).title != "rg-pay" {
		t.Fatalf("collapse from a resource: rows %v, selected %q", got, m.top().list.SelectedItem().(item).title)
	}
	next, _ := selectRow(t, m, "rg-shared").Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = next.(model)
	if got := visibleTitles(m); !slices.Equal(got, []string{"All resources", "rg-pay", "rg-shared", "kv-shared", "law-shared"}) {
		t.Fatalf("space expand %v", got)
	}
}

func TestTreeSearch(t *testing.T) {
	m := openRow(t, homeModel(), "sub")
	m = typeKeys(m, "/kv")
	if got, want := visibleTitles(m), []string{"rg-pay", "kv-pay", "rg-shared", "kv-shared"}; !slices.Equal(got, want) {
		t.Fatalf("search kv %v, want %v", got, want)
	}
	if ranks := m.top().list.MatchesForItem(1); !slices.Equal(ranks, []int{2, 3}) {
		t.Fatalf("kv-pay highlight %v", ranks)
	}
	m = press(m, tea.KeyEscape)
	m = typeKeys(m, "/rg-shared")
	if got, want := visibleTitles(m), []string{"rg-shared", "kv-shared", "law-shared"}; !slices.Equal(got, want) {
		t.Fatalf("search group %v, want %v", got, want)
	}
	m = press(m, tea.KeyEscape)
	m = typeKeys(m, "/pay namespaces")
	if got, want := visibleTitles(m), []string{"rg-pay", "sb-pay"}; !slices.Equal(got, want) {
		t.Fatalf("search by type %v, want %v", got, want)
	}
	m = press(m, tea.KeyEnter)
	m = press(selectRow(t, m, "sb-pay"), tea.KeyEscape)
	if m.top().list.FilterState() != list.Unfiltered || len(m.stack) != 2 {
		t.Fatalf("esc must clear the search and stay on the groups page")
	}
	if got := visibleTitles(m); !slices.Equal(got, []string{"All resources", "rg-pay", "kv-pay", "sb-pay", "rg-shared"}) || m.top().list.SelectedItem().(item).title != "sb-pay" {
		t.Fatalf("after search %v, selected %q", got, m.top().list.SelectedItem().(item).title)
	}
}

func TestRefreshKeepsTreeSearch(t *testing.T) {
	m := typeKeys(openRow(t, homeModel(), "sub"), "/kv")
	m, _ = m.onResources(resourcesMsg{resources: map[string][]item{"s1": append(testResources(), item{kind: kindKeyVault, title: "kv-new", typ: "microsoft.keyvault/vaults", group: "rg-new", subscription: "s1"})}, refresh: true})
	m = send(typeKeys(m, "x"), tea.KeyPressMsg{Code: tea.KeyBackspace})
	if got, want := visibleTitles(m), []string{"rg-new", "kv-new", "rg-pay", "kv-pay", "rg-shared", "kv-shared"}; !slices.Equal(got, want) {
		t.Fatalf("after refresh %v, want %v", got, want)
	}
}

func selectedTitle(m model) string {
	return m.top().list.SelectedItem().(item).title
}

func TestArrowsThroughNestedResources(t *testing.T) {
	m := selectRow(t, openRow(t, homeModel(), "sub"), "rg-pay")
	m = press(m, tea.KeyRight)
	var walked []string
	for range 3 {
		m = press(m, tea.KeyDown)
		walked = append(walked, selectedTitle(m))
	}
	if want := []string{"kv-pay", "sb-pay", "rg-shared"}; !slices.Equal(walked, want) {
		t.Fatalf("down walked %v, want %v", walked, want)
	}
	m = press(press(m, tea.KeyUp), 'k')
	if got := selectedTitle(m); got != "kv-pay" {
		t.Fatalf("up landed on %q", got)
	}
	m = typeKeys(m, "/sb")
	if m.top().list.FilterState() != list.Filtering {
		t.Fatalf("/ on a resource row must start a search")
	}
}

func TestLeftGoesBack(t *testing.T) {
	m := selectRow(t, openRow(t, homeModel(), "sub"), "rg-pay")
	m = press(selectRow(t, press(m, tea.KeyRight), "sb-pay"), tea.KeyLeft)
	if got := visibleTitles(m); len(got) != 3 || selectedTitle(m) != "rg-pay" || len(m.stack) != 2 {
		t.Fatalf("left on a resource: rows %v, selected %q, depth %d", got, selectedTitle(m), len(m.stack))
	}
	if m = press(m, tea.KeyLeft); len(m.stack) != 1 {
		t.Fatalf("left on a group must go back to the subscriptions, depth %d", len(m.stack))
	}
	m = selectRow(t, openRow(t, m, "sub"), "All resources")
	if m = press(m, tea.KeyLeft); len(m.stack) != 1 {
		t.Fatalf("left on All resources must go back, depth %d", len(m.stack))
	}
	m = press(typeKeys(openRow(t, m, "sub"), "/kv"), tea.KeyEnter)
	if m = press(m, tea.KeyLeft); m.top().list.FilterState() != list.Unfiltered || len(m.stack) != 2 {
		t.Fatalf("left with a search applied must clear it like esc, depth %d", len(m.stack))
	}
}

func TestSpaceToggles(t *testing.T) {
	m := selectRow(t, openRow(t, homeModel(), "sub"), "rg-pay")
	space := tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	if m = send(m, space); len(visibleTitles(m)) != 5 {
		t.Fatalf("space must expand: %v", visibleTitles(m))
	}
	if m = send(m, space); len(visibleTitles(m)) != 3 || selectedTitle(m) != "rg-pay" {
		t.Fatalf("space must collapse: %v", visibleTitles(m))
	}
}

func TestLeftFoldsBeforeGoingBack(t *testing.T) {
	m := selectRow(t, openRow(t, homeModel(), "sub"), "rg-pay")
	m = press(press(m, tea.KeyRight), tea.KeyLeft)
	if got := visibleTitles(m); len(got) != 3 || len(m.stack) != 2 || selectedTitle(m) != "rg-pay" {
		t.Fatalf("first left must fold: rows %v, depth %d", got, len(m.stack))
	}
	if m = press(m, tea.KeyLeft); len(m.stack) != 1 {
		t.Fatalf("second left must go back, depth %d", len(m.stack))
	}
}

func TestRightOpensSubscription(t *testing.T) {
	m := homeModel()
	m.top().list.Select(1)
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(model)
	for _, msg := range msgsOf(cmd) {
		if lm, ok := msg.(resultMsg); ok {
			next, _ = m.Update(lm)
			m = next.(model)
		}
	}
	if len(m.stack) != 2 || m.top().view != viewGroups {
		t.Fatalf("right on a subscription must open it, depth %d", len(m.stack))
	}
}

func TestGroupRowsLookLikeResourceRows(t *testing.T) {
	m := selectRow(t, openRow(t, homeModel(), "sub"), "rg-pay")
	m = press(m, tea.KeyRight)
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	group := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "▾ ") })
	if group < 0 || !strings.Contains(lines[group+1], "│ 2 resources") || !strings.Contains(lines[group+3], "├── ") || !strings.Contains(lines[group+6], "╰── ") || !strings.Contains(lines[group+9], "▸ ") {
		t.Fatalf("rows must be name, description, gap:\n%s", strings.Join(lines, "\n"))
	}
}

func TestEnterTogglesGroups(t *testing.T) {
	m := selectRow(t, openRow(t, homeModel(), "sub"), "rg-pay")
	if m = press(m, tea.KeyEnter); len(m.stack) != 2 || len(visibleTitles(m)) != 5 {
		t.Fatalf("enter must expand in place: depth %d, rows %v", len(m.stack), visibleTitles(m))
	}
	if m = press(m, tea.KeyEnter); len(visibleTitles(m)) != 3 || selectedTitle(m) != "rg-pay" {
		t.Fatalf("enter must collapse: %v", visibleTitles(m))
	}
	opened := press(selectRow(t, press(selectRow(t, m, "rg-shared"), tea.KeyEnter), "law-shared"), tea.KeyEnter)
	if !opened.loading {
		t.Fatalf("enter on a resource must still open it")
	}
	m = press(typeKeys(m, "/shared"), tea.KeyEnter)
	m = press(selectRow(t, m, "rg-shared"), tea.KeyEnter)
	if m.top().list.FilterState() != list.Unfiltered || selectedTitle(m) != "rg-shared" || !slices.Contains(visibleTitles(m), "law-shared") || len(m.stack) != 2 {
		t.Fatalf("enter on a group in a search must clear it and keep the group open: %v, selected %q", visibleTitles(m), selectedTitle(m))
	}
}

func pick(t *testing.T, m model, title string) model {
	t.Helper()
	for _, li := range m.top().list.Items() {
		if it := li.(item); it.title == title {
			next, _ := m.enter(it, true)
			return next
		}
	}
	t.Fatalf("no choice %q in %v", title, rowTitles(m))
	return m
}

func TestTypeAndTagFiltersOnTree(t *testing.T) {
	m := homeModel()
	m.resources["s1"] = append(m.resources["s1"], item{kind: kindResourceGroup, title: "rg-empty", typ: resourceGroupType, group: "rg-empty", subscription: "s1", tags: []string{"env=prod"}})
	m.indexResources()
	m = openRow(t, m, "sub")
	m = press(m, 't')
	if got := rowTitles(m); slices.Contains(got, resourceGroupType) || !slices.Contains(got, "microsoft.keyvault/vaults") {
		t.Fatalf("type choices %v", got)
	}
	m = pick(t, m, "microsoft.keyvault/vaults")
	if got, want := visibleTitles(m), []string{"All resources", "rg-pay", "kv-pay", "rg-shared", "kv-shared"}; !slices.Equal(got, want) || m.top().view != viewGroups {
		t.Fatalf("type filter %v, want %v", got, want)
	}
	if m.top().list.Title != "sub · microsoft.keyvault/vaults" || m.top().list.Items()[1].(item).desc != "1 resources" {
		t.Fatalf("title %q, group desc %q", m.top().list.Title, m.top().list.Items()[1].(item).desc)
	}
	m = pick(t, press(m, 'T'), "env=prod")
	if got, want := visibleTitles(m), []string{"All resources", "rg-pay", "kv-pay"}; !slices.Equal(got, want) {
		t.Fatalf("type and tag %v, want %v", got, want)
	}
	m = pick(t, press(m, 't'), "All types")
	if got, want := visibleTitles(m), []string{"All resources", "rg-pay", "kv-pay", "rg-shared", "law-shared"}; !slices.Equal(got, want) {
		t.Fatalf("tag only %v, want %v", got, want)
	}
	m = press(openRow(t, selectRow(t, m, "All resources"), "All resources"), tea.KeyEscape)
	if got := visibleTitles(m); len(got) != 5 || m.tagFilter != "env=prod" {
		t.Fatalf("filter lost after All resources and back: %v, tag %q", got, m.tagFilter)
	}
	m, _ = m.onResources(resourcesMsg{resources: map[string][]item{"s1": testResources()}, refresh: true})
	if got := visibleTitles(m); len(got) != 5 {
		t.Fatalf("filter lost after refresh: %v", got)
	}
	m = pick(t, press(m, 'T'), "All tags")
	if got := visibleTitles(m); !slices.Equal(got, []string{"All resources", "rg-pay", "rg-shared"}) || m.top().list.Title != "sub" {
		t.Fatalf("cleared filters %v, title %q", got, m.top().list.Title)
	}
}

func TestInfoOnSubscriptionAndGroup(t *testing.T) {
	m := selectRow(t, homeModel(), "sub")
	if got := press(m, 'i').openKey; got != "details|"+m.top().list.SelectedItem().(item).key() {
		t.Fatalf("i on subscription opened %q", got)
	}
	m = selectRow(t, openRow(t, m, "sub"), "rg-pay")
	if got := press(m, 'i').openKey; got != "details|"+m.top().list.SelectedItem().(item).key() {
		t.Fatalf("i on group opened %q", got)
	}
}
