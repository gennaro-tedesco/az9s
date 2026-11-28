package main

import (
	"context"

	tea "charm.land/bubbletea/v2"
)

type refreshMsg struct {
	key string
	msg tea.Msg
}

func openCacheKey(it item) string {
	switch it.kind {
	case kindSubscription, kindAllResources, kindResourceGroup, kindTypeChoice, kindSetting, kindQueue, kindSBSubscription, kindEventHub:
		return ""
	case kindResource:
		return "details|" + it.key()
	case kindBlob:
		return "preview|" + it.key()
	}
	return "open|" + it.key()
}

func (m model) runCached(key string, j job) (model, tea.Cmd) {
	if lv, ok := m.cache[key]; ok && key != "" {
		m.abort()
		m.err, m.info = nil, ""
		m.stack = append(m.stack, m.sized(lv))
		return m, m.refreshLevel(lv)
	}
	next, cmd := m.run(j)
	next.openKey, next.openJob = key, j
	return next, cmd
}

func (m model) sized(lv level) level {
	switch {
	case lv.detail != nil:
		lv.detail.setSize(m.width, m.listHeight()-2)
	case lv.chart == nil:
		lv.list.SetSize(m.width, m.listHeight())
	}
	return lv
}

func (m model) remember(lv level) {
	if lv.key != "" {
		m.cache[lv.key] = lv
	}
}

func (m model) refreshLevel(lv level) tea.Cmd {
	if lv.feed != nil {
		return background(lv.feed.refresh())
	}
	if lv.again == nil {
		return nil
	}
	key, again := lv.key, lv.again
	return background(func(ctx context.Context) tea.Msg {
		return refreshMsg{key: key, msg: again(ctx)}
	})
}

func (m model) levelByKey(key string) *level {
	for i := range m.stack {
		if m.stack[i].key == key {
			return &m.stack[i]
		}
	}
	return nil
}

func (m model) onRefresh(msg refreshMsg) (model, tea.Cmd) {
	if lv := m.levelByKey(msg.key); lv != nil {
		if err := applyRefresh(lv, msg.msg); err != nil {
			m.err = err
		}
		return m, nil
	}
	if lv, ok := m.cache[msg.key]; ok && applyRefresh(&lv, msg.msg) == nil {
		m.cache[msg.key] = lv
	}
	return m, nil
}

func applyRefresh(lv *level, msg tea.Msg) error {
	switch r := msg.(type) {
	case loadedMsg:
		if r.err != nil {
			return r.err
		}
		current := selectedKey(lv.list)
		setItemsNow(&lv.list, rows(r.items))
		selectKey(&lv.list, current)
	case textMsg:
		if r.err != nil {
			return r.err
		}
		lv.detail.setContent(r.header, r.content)
	}
	return nil
}
