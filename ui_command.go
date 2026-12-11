package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

var typeAliases = map[string]string{
	"kv":  "microsoft.keyvault/vaults",
	"sb":  "microsoft.servicebus/namespaces",
	"eh":  "microsoft.eventhub/namespaces",
	"st":  "microsoft.storage/storageaccounts",
	"app": "microsoft.web/sites",
}

func commandType(name string) (string, bool) {
	if name == "all" {
		return "", true
	}
	if typ, ok := typeAliases[name]; ok {
		return typ, true
	}
	return name, strings.Contains(name, "/")
}

func (m model) commandSuggestions() []string {
	seen := map[string]bool{"all": true, "fav": true, "recent": true, "sub": true}
	for alias := range typeAliases {
		seen[alias] = true
	}
	for _, it := range m.allItems {
		seen[strings.ToLower(it.typ)] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

func (m model) newInput(prompt string) textinput.Model {
	ti := textinput.New()
	ti.Prompt = prompt
	s := textinput.DefaultStyles(!m.st.light)
	s.Focused.Prompt = s.Focused.Prompt.Foreground(col(m.st.Accent))
	s.Focused.Suggestion = s.Focused.Suggestion.Foreground(col(m.st.Muted))
	s.Cursor.Color = col(m.st.Accent)
	ti.SetStyles(s)
	ti.SetWidth(max(1, m.width-len(prompt)-2))
	return ti
}

func (m model) openCommand() (model, tea.Cmd) {
	ti := m.newInput(":")
	ti.ShowSuggestions = true
	ti.SetSuggestions(m.commandSuggestions())
	m.cmdline, m.submit = &ti, nil
	m.err, m.info = nil, ""
	return m, m.cmdline.Focus()
}

func (m model) openPrompt(prompt string, submit func(model, string) (model, tea.Cmd)) (model, tea.Cmd) {
	ti := m.newInput(prompt)
	m.cmdline, m.submit = &ti, submit
	m.err, m.info = nil, ""
	return m, m.cmdline.Focus()
}

func (m model) commandKey(msg tea.KeyPressMsg) (model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.cmdline, m.submit = nil, nil
		return m, nil
	case "enter":
		input, submit := m.cmdline.Value(), m.submit
		m.cmdline, m.submit = nil, nil
		if submit != nil {
			return submit(m, input)
		}
		return m.runCommand(input)
	}
	var cmd tea.Cmd
	*m.cmdline, cmd = m.cmdline.Update(msg)
	return m, cmd
}

func (m model) runCommand(input string) (model, tea.Cmd) {
	name := strings.ToLower(strings.TrimSpace(input))
	if name == "" {
		return m, nil
	}
	if name == "sub" {
		m.abort()
		m.stack = m.stack[:1]
		return m.setHomeTab(false)
	}
	if name == "fav" || name == "recent" {
		if m.resources == nil {
			cmd := m.flash("resources still loading")
			return m, cmd
		}
		if name == "fav" {
			return m.openSaved("Favorites", m.state.Favorites)
		}
		return m.openSaved("Recent resources", m.state.Recent)
	}
	typ, ok := commandType(name)
	if !ok {
		m.err = fmt.Errorf("unknown command %q", name)
		return m, nil
	}
	if m.resources == nil {
		cmd := m.flash("resources still loading")
		return m, cmd
	}
	m.abort()
	tag := ""
	if m.resourcesLevel() >= 0 && m.group == "" && name != "all" {
		tag = m.tagFilter
	}
	if len(m.stack) == 1 || m.subscription == allSubscriptions || m.stack[1].view != viewGroups {
		m.stack = m.stack[:1]
		m.subscription, m.subscriptionName = allSubscriptions, "All resources"
	} else {
		m.stack = m.stack[:2]
	}
	m.group = ""
	m.stack = append(m.stack, level{view: viewResources, list: m.newList(nil, ""), crumb: "All resources"})
	return m.applyFilters(typ, tag)
}
