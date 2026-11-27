package main

import (
	"context"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

type feed struct {
	title    string
	crumb    string
	help     []key.Binding
	restart  func() pageFunc
	next     pageFunc
	items    []item
	lazy     bool
	sorted   bool
	done     bool
	fetching bool
	gen      int
}

type feedMsg struct {
	f     *feed
	gen   int
	items []item
	more  bool
	push  bool
	reset bool
	err   error
}

func openFeed(title, crumb string, help []key.Binding, lazy, sorted bool, restart func() pageFunc) job {
	f := &feed{title: title, crumb: crumb, help: help, lazy: lazy, sorted: sorted, restart: restart, next: restart()}
	return f.pull(true, false)
}

func (f *feed) pull(push, reset bool) job {
	f.fetching = true
	next, gen := f.next, f.gen
	return func(ctx context.Context) tea.Msg {
		items, more, err := next(ctx)
		return feedMsg{f: f, gen: gen, items: items, more: more, push: push, reset: reset, err: err}
	}
}

func (f *feed) refresh() job {
	f.gen++
	f.next, f.done = f.restart(), false
	if f.lazy {
		return f.pull(false, true)
	}
	f.fetching = true
	next, gen := f.next, f.gen
	return func(ctx context.Context) tea.Msg {
		items, err := collect(ctx, next)
		return feedMsg{f: f, gen: gen, items: items, reset: true, err: err}
	}
}

func (f *feed) follow() tea.Cmd {
	if f.lazy || f.done {
		return nil
	}
	return background(f.pull(false, false))
}

func (f *feed) merge(items []item, reset bool) []list.Item {
	if reset {
		f.items = nil
	}
	f.items = append(f.items, items...)
	if f.sorted {
		sortItems(f.items)
	}
	return rows(f.items)
}

func (m model) feedLevel(f *feed) *level {
	for i := range m.stack {
		if m.stack[i].feed == f {
			return &m.stack[i]
		}
	}
	return nil
}

func (m model) onFeed(msg feedMsg) (model, tea.Cmd) {
	f := msg.f
	if msg.gen != f.gen {
		return m, nil
	}
	f.fetching = false
	if msg.push {
		m.loading = false
	}
	if msg.err != nil {
		f.done, m.err = true, msg.err
		return m, nil
	}
	f.done = !msg.more
	items := f.merge(msg.items, msg.reset)
	if msg.push {
		m.stack = append(m.stack, level{list: m.newList(items, f.title, f.help...), feed: f, title: f.title, crumb: f.crumb})
		return m, f.follow()
	}
	lv := m.feedLevel(f)
	if lv == nil {
		f.done = true
		return m, nil
	}
	current := selectedKey(lv.list)
	if msg.reset && lv.restore != "" {
		current = lv.restore
	}
	setItemsNow(&lv.list, items)
	if !selectKey(&lv.list, current) && msg.reset {
		lv.list.ResetSelected()
	}
	lv.restore = ""
	return m, f.follow()
}
