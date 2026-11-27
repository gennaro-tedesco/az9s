package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	tslc "github.com/NimbleMarkets/ntcharts/v2/linechart/timeserieslinechart"
)

const (
	metricIncoming = "IncomingMessages"
	metricOutgoing = "OutgoingMessages"
	allEntities    = "all (whole namespace)"
	selectorTop    = 5
	boxRows        = 9
)

type chartRange struct {
	label    string
	span     time.Duration
	interval string
	layout   string
}

const (
	day              = 24 * time.Hour
	metricsRetention = 93 * day
	defaultRange     = 4
)

var chartRanges = []chartRange{
	{label: "last 5 minutes", span: 5 * time.Minute, interval: "PT1M", layout: "15:04"},
	{label: "last 30 minutes", span: 30 * time.Minute, interval: "PT1M", layout: "15:04"},
	{label: "last 1 hour", span: time.Hour, interval: "PT1M", layout: "15:04"},
	{label: "last 5 hours", span: 5 * time.Hour, interval: "PT5M", layout: "15:04"},
	{label: "last 24 hours", span: day, interval: "PT15M", layout: "15:04"},
	{label: "last 7 days", span: 7 * day, interval: "PT1H", layout: "01/02"},
	{label: "last 30 days", span: 30 * day, interval: "PT6H", layout: "01/02"},
}

type metricSeries map[string][]tslc.TimePoint

type chartView struct {
	st        styles
	target    item
	entity    string
	note      string
	rangeIdx  int
	offset    time.Duration
	timeFocus bool
	from, to  time.Time
	data      map[string]metricSeries
	entities  []string
	known     []string
}

type chartMsg struct {
	cv    *chartView
	data  map[string]metricSeries
	known []string
	from  time.Time
	to    time.Time
	push  bool
	err   error
}

func newChartView(it item, st styles) *chartView {
	cv := &chartView{st: st, target: it, rangeIdx: defaultRange, entity: it.entity.name}
	if it.kind == kindSBSubscription {
		cv.entity = it.entity.topic
		cv.note = "Azure has no per-subscription metrics, showing topic " + it.entity.topic
	}
	return cv
}

func (cv *chartView) eventHub() bool {
	return cv.target.kind == kindEventHub
}

func (cv *chartView) setData(data map[string]metricSeries) {
	cv.data = data
	cv.entities = slices.Sorted(maps.Keys(data))
	if i := slices.IndexFunc(cv.entities, func(e string) bool { return strings.EqualFold(e, cv.entity) }); i >= 0 {
		cv.entity = cv.entities[i]
	} else {
		cv.entity = ""
	}
}

func (cv *chartView) names() []string {
	return append([]string{""}, cv.entities...)
}

func (cv *chartView) index() int {
	return max(slices.Index(cv.names(), cv.entity), 0)
}

func (cv *chartView) move(delta int) bool {
	if cv.timeFocus {
		return cv.setRange(cv.rangeIdx + delta)
	}
	names := cv.names()
	cv.entity = names[min(max(cv.index()+delta, 0), len(names)-1)]
	return false
}

func (cv *chartView) setRange(i int) bool {
	i = min(max(i, 0), len(chartRanges)-1)
	if i == cv.rangeIdx {
		return false
	}
	cv.rangeIdx, cv.offset = i, 0
	return true
}

func (cv *chartView) pan(direction int) bool {
	r := chartRanges[cv.rangeIdx]
	offset := cv.offset - time.Duration(direction)*r.span/2
	offset = min(max(offset, 0), metricsRetention-r.span)
	changed := offset != cv.offset
	cv.offset = offset
	return changed
}

func (cv *chartView) layout(height int) (rows, start, panelHeight int) {
	n := len(cv.entities) + 1
	rows = boxRows
	start = min(max(cv.index()-rows/2, 0), max(n-rows, 0))
	return rows, start, max(height-rows-10, 4)
}

func (cv *chartView) click(x, y, height int) bool {
	rows, start, _ := cv.layout(height)
	i := y - selectorTop
	if x >= lipgloss.Width(cv.entityBox(rows, start)) {
		cv.timeFocus = true
		return i >= 0 && i < len(chartRanges) && cv.setRange(i)
	}
	cv.timeFocus = false
	if names := cv.names(); i >= 0 && i < rows && start+i < len(names) {
		cv.entity = names[start+i]
	}
	return false
}

func (m model) chartKey(msg tea.KeyPressMsg, cv *chartView) (model, tea.Cmd) {
	if m.loading {
		return m, nil
	}
	reload := false
	switch msg.String() {
	case "tab":
		cv.timeFocus = !cv.timeFocus
	case "up", "k":
		reload = cv.move(-1)
	case "down", "j":
		reload = cv.move(1)
	case "left", "h":
		reload = cv.pan(-1)
	case "right", "l":
		reload = cv.pan(1)
	case "r":
		reload = true
	}
	return m.reloadChart(cv, reload)
}

func (m model) chartMouse(msg tea.Msg, cv *chartView) (model, tea.Cmd) {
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
	return m.reloadChart(cv, reload)
}

func (m model) reloadChart(cv *chartView, reload bool) (model, tea.Cmd) {
	if !reload {
		return m, nil
	}
	return m.run(m.loadChart(cv, false))
}

func (m model) loadChart(cv *chartView, push bool) job {
	r := chartRanges[cv.rangeIdx]
	end := time.Now().Truncate(time.Minute).Add(-cv.offset)
	from := end.Add(-r.span)
	namespaceID := cv.target.id
	metricNamespace, entities := "Microsoft.ServiceBus/namespaces", m.az.sbEntities
	if cv.eventHub() {
		metricNamespace, entities = "Microsoft.EventHub/namespaces", m.az.eventHubs
	}
	known := cv.known
	return func(ctx context.Context) tea.Msg {
		var listErr error
		var wg sync.WaitGroup
		if known == nil {
			wg.Go(func() {
				var items []item
				items, listErr = entities(ctx, namespaceID)
				known = []string{}
				for _, it := range items {
					known = append(known, it.entity.name)
				}
			})
		}
		raw, err := m.az.metrics(ctx, namespaceID, metricNamespace, []string{metricIncoming, metricOutgoing}, r.interval, from, end)
		wg.Wait()
		if err := cmp.Or(err, listErr); err != nil {
			return chartMsg{cv: cv, err: err}
		}
		return chartMsg{cv: cv, data: withKnown(raw, known), known: known, from: from, to: end, push: push}
	}
}

func withKnown(raw map[string]metricValues, known []string) map[string]metricSeries {
	data := map[string]metricSeries{}
	seen := map[string]bool{}
	for entity, values := range raw {
		data[entity] = toSeries(values)
		seen[strings.ToLower(entity)] = true
	}
	for _, name := range known {
		if lower := strings.ToLower(name); !seen[lower] {
			data[name] = metricSeries{}
			seen[lower] = true
		}
	}
	return data
}

func (cv *chartView) series() metricSeries {
	if cv.entity != "" {
		return cv.data[cv.entity]
	}
	sums := metricValues{}
	for _, s := range cv.data {
		for name, points := range s {
			if sums[name] == nil {
				sums[name] = map[time.Time]float64{}
			}
			for _, p := range points {
				sums[name][p.Time] += p.Value
			}
		}
	}
	return toSeries(sums)
}

func toSeries(values metricValues) metricSeries {
	data := metricSeries{}
	for name, byTime := range values {
		points := make([]tslc.TimePoint, 0, len(byTime))
		for t, v := range byTime {
			points = append(points, tslc.TimePoint{Time: t, Value: v})
		}
		slices.SortFunc(points, func(a, b tslc.TimePoint) int { return a.Time.Compare(b.Time) })
		data[name] = points
	}
	return data
}

func (st styles) box(label string, labels []string, sel int, focused bool, width int) string {
	out := []string{st.title.Render(label), ""}
	for i := range boxRows {
		if i >= len(labels) {
			out = append(out, "")
			continue
		}
		style := lipgloss.NewStyle().Foreground(col(st.Text))
		marker := "  "
		if i == sel {
			style = lipgloss.NewStyle().Foreground(col(st.Accent)).Bold(true)
			marker = "▸ "
		}
		out = append(out, style.Render(marker+labels[i]))
	}
	border := st.Muted
	if focused {
		border = st.Accent
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(col(border)).Padding(0, 2).
		Render(lipgloss.NewStyle().Width(width).Render(strings.Join(out, "\n")))
}

func (st styles) boxWidth(label string, labels []string) int {
	w := lipgloss.Width(st.title.Render(label))
	for _, l := range labels {
		w = max(w, 2+lipgloss.Width(l))
	}
	return w
}

func (st styles) legend(c, label string) string {
	return lipgloss.NewStyle().Foreground(col(c)).Render("■ ") + label
}

func (cv *chartView) entityLabel() string {
	if cv.eventHub() {
		return "Event hubs"
	}
	return "Queues and topics"
}

func (cv *chartView) entityBox(rows, start int) string {
	var labels []string
	for _, n := range cv.names() {
		labels = append(labels, cmp.Or(n, allEntities))
	}
	return cv.st.box(cv.entityLabel(), labels[start:min(start+rows, len(labels))], cv.index()-start, !cv.timeFocus, cv.st.boxWidth(cv.entityLabel(), labels))
}

func (cv *chartView) timeBox() string {
	var labels []string
	for _, r := range chartRanges {
		labels = append(labels, r.label)
	}
	return cv.st.box("Time range", labels, cv.rangeIdx, cv.timeFocus, cv.st.boxWidth("Time range", labels))
}

func (cv *chartView) title() string {
	name := cv.target.entity.namespace
	if cv.offset == 0 || cv.from.IsZero() {
		return name + " · " + chartRanges[cv.rangeIdx].label
	}
	return name + " · " + cv.from.Local().Format("01/02 15:04") + " – " + cv.to.Local().Format("01/02 15:04")
}

func peak(points []tslc.TimePoint) float64 {
	top := 0.0
	for _, p := range points {
		top = max(top, p.Value)
	}
	return top
}

func sum(points []tslc.TimePoint) float64 {
	total := 0.0
	for _, p := range points {
		total += p.Value
	}
	return total
}

func (cv *chartView) panel(width, height int, data metricSeries, names []string, colors []string) string {
	r := chartRanges[cv.rangeIdx]
	top := 1.0
	for _, n := range names {
		top = max(top, peak(data[n]))
	}
	axis := lipgloss.NewStyle().Foreground(col(cv.st.Muted))
	label := lipgloss.NewStyle().Foreground(col(cv.st.Subtext))
	step := niceStep(top * 1.05 / 5)
	yMax := math.Ceil(top*1.05/step) * step
	half := yMax / float64(max(height-2, 1)) / 2
	c := tslc.New(width, height,
		tslc.WithTimeRange(cv.from, cv.to),
		tslc.WithYRange(0, yMax),
		tslc.WithAxesStyles(axis, label),
		tslc.WithXYSteps(4, 1),
		tslc.WithXLabelFormatter(func(_ int, v float64) string { return time.Unix(int64(v), 0).Format(r.layout) }),
		tslc.WithYLabelFormatter(func(_ int, v float64) string {
			tick := math.Round(v/step) * step
			if math.Abs(v-tick) > half {
				return ""
			}
			return compact(tick)
		}),
	)
	for i, n := range names {
		c.SetDataSetStyle(n, lipgloss.NewStyle().Foreground(col(colors[i])))
		for _, p := range data[n] {
			c.PushDataSet(n, p)
		}
	}
	c.DrawBrailleAll()
	return c.View()
}

func (cv *chartView) view(width, height int) string {
	header := cv.st.title.Render(cv.title())
	if cv.note != "" && strings.EqualFold(cv.entity, cv.target.entity.topic) {
		header += "  " + cv.st.muted.Render(cv.note)
	}
	data := cv.series()
	rows, start, panelHeight := cv.layout(height)
	chart := lipgloss.Place(width-2, panelHeight, lipgloss.Center, lipgloss.Center, cv.st.muted.Render("no messages in this time range"))
	if sum(data[metricIncoming])+sum(data[metricOutgoing]) > 0 {
		chart = cv.panel(width-2, panelHeight, data, []string{metricIncoming, metricOutgoing}, []string{cv.st.Success, cv.st.Warning})
	}
	return strings.Join([]string{
		header,
		"",
		lipgloss.JoinHorizontal(lipgloss.Top, cv.entityBox(rows, start), "  ", cv.timeBox()),
		"",
		fmt.Sprintf("%s   %s   %s",
			lipgloss.NewStyle().Bold(true).Render("Messages per interval"),
			cv.st.legend(cv.st.Success, fmt.Sprintf("incoming %.0f total", sum(data[metricIncoming]))),
			cv.st.legend(cv.st.Warning, fmt.Sprintf("outgoing %.0f total", sum(data[metricOutgoing])))),
		chart,
	}, "\n")
}

func niceStep(raw float64) float64 {
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, f := range []float64{1, 2, 5} {
		if raw <= f*mag {
			return max(f*mag, 1)
		}
	}
	return max(10*mag, 1)
}

func compact(v float64) string {
	switch {
	case v >= 1e6:
		return strconv.FormatFloat(v/1e6, 'f', -1, 64) + "M"
	case v >= 1e3:
		return strconv.FormatFloat(v/1e3, 'f', -1, 64) + "k"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}
