package main

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"
)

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

func downloadable(it item) bool {
	return it.kind == kindContainer || it.kind == kindFolder || it.kind == kindBlob
}

func (m model) download() (model, tea.Cmd) {
	it, ok := m.selected()
	if !ok || !downloadable(it) {
		return m, nil
	}
	m.err = nil
	if m.dl != nil {
		cmd := m.flash("a download is already running")
		return m, cmd
	}
	m.info = ""
	cmd := m.startDownload(it)
	return m, cmd
}

func (m *model) startDownload(it item) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	path, _ := localPath(it.blob.container, it.blob.path)
	m.dl = &dlState{it: it, path: path, ctx: ctx, cancel: cancel, scanning: true}
	az := m.az
	return func() tea.Msg {
		files, err := az.planDownload(ctx, it.blob, it.kind == kindBlob)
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
	ctx, ref, files := dl.ctx, dl.it.blob, dl.files
	go func() {
		err := m.az.downloadFiles(ctx, ref, files, func(done int, bytes int64) {
			select {
			case dl.ch <- dlProgressMsg{done: done, bytes: bytes}:
			default:
			}
		})
		dl.ch <- dlDoneMsg{err: err}
	}()
	return listen(dl.ch)
}

func (m model) downloadKey(msg tea.KeyPressMsg) (model, tea.Cmd, bool) {
	switch {
	case m.dl.confirm:
		switch msg.String() {
		case "y", "enter":
			cmd := m.runDownload()
			return m, cmd, true
		case "n", "esc":
			m.dl.cancel()
			m.dl = nil
			cmd := m.flash("download cancelled")
			return m, cmd, true
		}
		return m, nil, true
	case msg.String() == "esc":
		m.dl.cancel()
		return m, nil, true
	}
	return m, nil, false
}

func (m model) onPlan(msg planMsg) (model, tea.Cmd) {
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
		cmd := m.runDownload()
		return m, cmd
	}
	m.dl.confirm = true
	return m, nil
}

func (m model) onProgress(msg dlProgressMsg) (model, tea.Cmd) {
	if m.dl == nil {
		return m, nil
	}
	m.dl.done = max(m.dl.done, msg.done)
	m.dl.bytes = max(m.dl.bytes, msg.bytes)
	return m, listen(m.dl.ch)
}

func (m model) onDownloaded(msg dlDoneMsg) (model, tea.Cmd) {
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
}

func (m model) dlStatus() string {
	dl := m.dl
	switch {
	case dl.scanning:
		return m.spinner.View() + " scanning ./" + dl.path + "… · esc cancel"
	case dl.confirm:
		return m.st.warn.Render(fmt.Sprintf("download %d file(s), %s to ./%s ?", len(dl.files), humanSize(dl.total), dl.path)) + m.st.muted.Render("  y/enter yes · n/esc no")
	}
	pct := 0.0
	if dl.total > 0 {
		pct = float64(dl.bytes) / float64(dl.total)
	} else if len(dl.files) > 0 {
		pct = float64(dl.done) / float64(len(dl.files))
	}
	return fmt.Sprintf("%s %d/%d files · %s / %s", m.bar.ViewAs(min(pct, 1)), dl.done, len(dl.files), humanSize(dl.bytes), humanSize(dl.total)) + m.st.muted.Render(" · esc cancel")
}
