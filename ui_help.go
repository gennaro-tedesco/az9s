package main

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	helpHint          = "? help"
	helpLegend        = "↑↓ scroll · ←→ switch tab · esc close"
	helpEntriesLegend = "↑↓ scroll · ←→ switch tab · / search · esc close"
	helpSearchLegend  = "/ edit search · esc clear"
)

var helpTabs = []string{"About", "Keys", "Commands"}

type helpEntry struct {
	key  string
	text string
}

type helpGroup struct {
	title   string
	entries []helpEntry
}

type helpView struct {
	tab        int
	scroll     int
	about      []string
	aboutWidth int
	search     *textinput.Model
}

func (h *helpView) typing() bool {
	return h.search != nil && h.search.Focused()
}

func (h *helpView) words() []string {
	if h.search == nil {
		return nil
	}
	return strings.Fields(strings.ToLower(h.search.Value()))
}

var helpKeys = []helpGroup{
	{"Navigation", []helpEntry{
		{"enter · double-click", "open the selected item"},
		{"→", "open the selected subscription"},
		{"esc", "go back · clear a search · cancel a request"},
		{"↑ ↓ / k j", "move the cursor · mouse wheel scrolls"},
		{"← → / pgup pgdown", "previous / next page"},
		{"g G / home end", "first / last item"},
		{"tab", "switch subscriptions and favorites · switch panes"},
		{"?", "open / close this help"},
		{"q / ctrl+c", "quit"},
	}},
	{"Resources", []helpEntry{
		{"/", "fuzzy search, every word must appear in the name"},
		{"enter · space · →", "expand a resource group in the group list · enter and space collapse it again"},
		{"←", "in the group list: fold the open group (or a resource's group), otherwise back like esc"},
		{"t", "filter by resource type"},
		{"T", "filter by tag (key=value)"},
		{":", "open the command bar"},
		{"i", "show the full JSON of a resource, resource group or subscription"},
		{"f", "favorite / unfavorite the resource"},
		{"o", "open in the Azure portal"},
		{"y", "copy the resource ID"},
		{"r", "reload subscriptions and resources"},
	}},
	{"PIM roles", []helpEntry{
		{"p", "open / close all your PIM roles"},
		{"tab", "switch between subscriptions and roles"},
		{"space", "select / unselect an eligible role"},
		{"a", "select / unselect every eligible role shown"},
		{"/", "search the roles"},
		{"enter", "activate the selected roles for 8h, asks for a justification"},
		{"r", "reload the roles"},
		{"esc", "clear the search · close the panel (p closes it too)"},
	}},
	{"PIM icons", []helpEntry{
		{iconRoleOn, "active"},
		{iconRoleOff, "eligible"},
		{iconRoleMark, "selected"},
		{iconRoleBusy, "activating"},
		{iconRoleWait, "waiting for approval"},
		{iconRoleFail, "failed"},
	}},
	{"Storage accounts", []helpEntry{
		{"enter · p", "preview a blob"},
		{"i", "blob properties"},
		{"d", "download a blob, folder or container · esc stops"},
		{"y", "copy the blob URL"},
	}},
	{"Secrets, keys and app settings", []helpEntry{
		{"enter", "show the value (key: its JSON)"},
		{"v", "reveal / hide the value in the list (key: show its JSON)"},
		{"y", "copy the value (key: its URI)"},
	}},
	{"Charts", []helpEntry{
		{"tab", "switch between the entity and time-range panels"},
		{"↑ ↓ · click", "select an entity or time range"},
		{"← →", "move the window earlier / later"},
		{"r", "refresh"},
	}},
	{"Text views", []helpEntry{
		{"/", "search · n N next / previous match"},
		{"w", "toggle line wrapping"},
		{"l", "toggle line numbers"},
		{"g G", "top / bottom"},
	}},
}

var helpCommands = []helpGroup{
	{"Commands", []helpEntry{
		{":kv", "Key Vaults"},
		{":sb", "Service Bus namespaces"},
		{":eh", "Event Hubs namespaces"},
		{":st", "storage accounts"},
		{":app", "web apps"},
		{":fav", "favorite resources"},
		{":recent", "the 10 most recently opened resources"},
		{":<provider/type>", "any resource type, e.g. :microsoft.sql/servers"},
		{":all", "clear the type and tag filters"},
		{":sub", "back to the subscription list"},
	}},
	{"In the command bar", []helpEntry{
		{"tab", "accept a suggestion"},
		{"enter", "run the command"},
		{"esc", "cancel"},
	}},
}

const helpAbout = "# az9s\n\n" +
	"A terminal browser for Azure subscriptions. It uses your `az login` session and only reads from Azure, except when you activate a PIM role.\n\n" +
	"## Navigation\n\n" +
	"Every view is a level on a stack, shown in the breadcrumb at the top. " +
	"Views you open are cached: going back and opening them again shows them at once and refreshes them in the background.\n\n" +
	"## Subscriptions and resources\n\n" +
	"The first level lists your subscriptions, plus **All resources** across every subscription. " +
	"Opening a subscription lists its resource groups. " +
	"The **All resources** row at the top of the resource groups lists every resource in the subscription, so you can search them all at once.\n\n" +
	"Resource groups expand in place: `enter`, `space` or `→` shows a group's resources as a tree under it, and `enter` or `space` collapses it again. `←` folds the selected group, or the group of the selected resource; pressed again on a folded group, it goes back like `esc`. " +
	"Searching with `/` there looks through every resource and shows each match under its resource group; once the search is cleared, the group of the selected resource stays expanded.\n\n" +
	"`t` and `T` work in any list of resources and only cover that list. In the resource group tree they keep only the groups with matching resources, opened up to show them. " +
	"The type and tag filters combine, and the list title shows the active ones. Choose **All types** or **All tags** to clear one.\n\n" +
	"Type commands such as `:kv` open the **All resources** list of the current subscription, or the one across every subscription when run from the subscription list.\n\n" +
	"## Services\n\n" +
	"- **Storage accounts**: browse containers, folders and blobs.\n" +
	"- **Key Vaults**: list secrets (masked), keys and certificates.\n" +
	"- **Web apps**: list deployment slots; open a slot to see its app settings.\n" +
	"- **Service Bus and Event Hubs**: list queues, topics, topic subscriptions and event hubs; open one to see its message chart.\n" +
	"- **Any other resource**: `enter` shows its full JSON.\n\n" +
	"## PIM roles\n\n" +
	"`p` opens all your PIM roles, on any subscription, resource group or resource; `p` again closes the panel. " +
	"Search the panel by role, resource, resource group or subscription name. " +
	"Activation asks for a justification and lasts 8 hours.\n\n" +
	"## Configuration\n\n" +
	"Run `az9s --theme` to list themes and `az9s --theme <name>` to set one. " +
	"Settings live in `~/.config/az9s/config.toml` (or `$XDG_CONFIG_HOME/az9s/config.toml`); `AZ9S_THEME` overrides the theme for one run. " +
	"Favorites and recent resource IDs are stored in `state.json` in the same directory.\n"

func (m model) groupLines(groups []helpGroup) []string {
	width := 0
	for _, g := range groups {
		for _, e := range g.entries {
			width = max(width, lipgloss.Width(e.key))
		}
	}
	keyStyle := lipgloss.NewStyle().Foreground(col(m.st.Accent))
	var lines []string
	for i, g := range groups {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "  "+m.st.muted.Render(g.title))
		for _, e := range g.entries {
			lines = append(lines, "  "+keyStyle.Render(e.key+strings.Repeat(" ", width-lipgloss.Width(e.key)))+"  "+e.text)
		}
	}
	return lines
}

func (m model) aboutLines() []string {
	if m.help.about == nil || m.help.aboutWidth != m.width {
		rendered := strings.Trim(highlight(m.st, helpAbout, "about.md", "", m.width), "\n")
		m.help.about, m.help.aboutWidth = strings.Split(rendered, "\n"), m.width
	}
	return m.help.about
}

func matchHelp(groups []helpGroup, words []string) []helpGroup {
	var matched []helpGroup
	for _, g := range groups {
		var entries []helpEntry
		for _, e := range g.entries {
			if _, ok := matchWords(strings.ToLower(g.title+" "+e.key+" "+e.text), words); ok {
				entries = append(entries, e)
			}
		}
		if len(entries) > 0 {
			matched = append(matched, helpGroup{g.title, entries})
		}
	}
	return matched
}

func (m model) helpLines() []string {
	if m.help.tab == 0 {
		return m.aboutLines()
	}
	groups := helpKeys
	if m.help.tab == 2 {
		groups = helpCommands
	}
	if words := m.help.words(); len(words) > 0 {
		groups = matchHelp(groups, words)
	}
	if len(groups) == 0 {
		return []string{"  " + m.st.muted.Render("no matches")}
	}
	return m.groupLines(groups)
}

func (m model) helpBodyHeight() int {
	return max(1, m.height-4)
}

func (m model) helpPage() string {
	lines := m.helpLines()
	height := m.helpBodyHeight()
	start := min(m.help.scroll, max(0, len(lines)-height))
	visible := slices.Clone(lines[start:min(len(lines), start+height)])
	if hidden := len(lines) - start - height; hidden > 0 && len(visible) > 0 {
		visible[len(visible)-1] = "  " + m.st.muted.Render(fmt.Sprintf("↓ %d more lines", hidden+1))
	}
	for i := range visible {
		visible[i] = ansi.Truncate(visible[i], m.width, "…")
	}
	for len(visible) < height {
		visible = append(visible, "")
	}
	legend := helpEntriesLegend
	switch {
	case m.help.tab == 0:
		legend = helpLegend
	case m.help.search != nil:
		legend = helpSearchLegend
	}
	footer := m.st.muted.Render(legend)
	if m.help.typing() {
		footer = m.help.search.View()
	}
	return m.tabBar(helpTabs, m.help.tab) + "\n\n" + strings.Join(visible, "\n") + "\n\n" + ansi.Truncate(footer, m.width, "…")
}

func (m model) helpSearchKey(msg tea.KeyPressMsg) (model, tea.Cmd) {
	h := m.help
	switch msg.String() {
	case "esc":
		h.search, h.scroll = nil, 0
		return m, nil
	case "enter":
		h.search.Blur()
		if len(h.words()) == 0 {
			h.search = nil
		}
		return m, nil
	}
	return m, h.updateSearch(msg)
}

func (h *helpView) updateSearch(msg tea.Msg) tea.Cmd {
	before := h.search.Value()
	var cmd tea.Cmd
	*h.search, cmd = h.search.Update(msg)
	if h.search.Value() != before {
		h.scroll = 0
	}
	return cmd
}

func (m model) helpKey(msg tea.KeyPressMsg) (model, tea.Cmd) {
	h := m.help
	if h.typing() && !slices.Contains([]string{"up", "down", "pgup", "pgdown"}, msg.String()) {
		return m.helpSearchKey(msg)
	}
	last := max(0, len(m.helpLines())-m.helpBodyHeight())
	switch msg.String() {
	case "/":
		if h.tab == 0 {
			return m, nil
		}
		if h.search == nil {
			ti := m.newInput("/")
			h.search = &ti
		}
		return m, h.search.Focus()
	case "esc":
		if h.search == nil {
			m.help = nil
			return m, nil
		}
		h.search, h.scroll = nil, 0
	case "?":
		m.help = nil
	case "q":
		return m, tea.Quit
	case "left", "h", "shift+tab":
		h.tab, h.scroll, h.search = (h.tab+len(helpTabs)-1)%len(helpTabs), 0, nil
	case "right", "l", "tab":
		h.tab, h.scroll, h.search = (h.tab+1)%len(helpTabs), 0, nil
	case "1", "2", "3":
		h.tab, h.scroll, h.search = int(msg.String()[0]-'1'), 0, nil
	case "up", "k":
		h.scroll = max(0, min(h.scroll, last)-1)
	case "down", "j":
		h.scroll = min(last, h.scroll+1)
	case "pgup":
		h.scroll = max(0, min(h.scroll, last)-m.helpBodyHeight())
	case "pgdown", "space":
		h.scroll = min(last, h.scroll+m.helpBodyHeight())
	case "g", "home":
		h.scroll = 0
	case "G", "end":
		h.scroll = last
	}
	return m, nil
}

func (m model) helpMsg(msg tea.Msg) (model, tea.Cmd) {
	if w, ok := msg.(tea.MouseWheelMsg); ok {
		last := max(0, len(m.helpLines())-m.helpBodyHeight())
		switch w.Button {
		case tea.MouseWheelUp:
			m.help.scroll = max(0, min(m.help.scroll, last)-1)
		case tea.MouseWheelDown:
			m.help.scroll = min(last, m.help.scroll+1)
		}
		return m, nil
	}
	if m.help.typing() {
		return m, m.help.updateSearch(msg)
	}
	return m, nil
}
