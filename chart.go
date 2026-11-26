package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	tslc "github.com/NimbleMarkets/ntcharts/v2/linechart/timeserieslinechart"
)

const (
	metricActive   = "ActiveMessages"
	metricDead     = "DeadletteredMessages"
	metricIncoming = "IncomingMessages"
	metricOutgoing = "OutgoingMessages"
)

type chartRange struct {
	label    string
	span     time.Duration
	interval string
	layout   string
}

var chartRanges = []chartRange{
	{label: "last hour", span: time.Hour, interval: "PT1M", layout: "15:04"},
	{label: "last 24 hours", span: 24 * time.Hour, interval: "PT15M", layout: "15:04"},
	{label: "last 7 days", span: 7 * 24 * time.Hour, interval: "PT1H", layout: "01/02"},
}

type metricSeries map[string][]tslc.TimePoint

type chartView struct {
	target   item
	entity   string
	note     string
	rangeIdx int
	from, to time.Time
	data     metricSeries
}

type chartMsg struct {
	cv   *chartView
	data metricSeries
	from time.Time
	to   time.Time
	push bool
	err  error
}

func (az *azure) sbMetrics(ctx context.Context, namespaceID, entity string, r chartRange, start, end time.Time) (metricSeries, error) {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return nil, err
	}
	client, err := armmonitor.NewMetricsClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return nil, err
	}
	opts := &armmonitor.MetricsClientListOptions{
		Timespan:        to.Ptr(start.UTC().Format(time.RFC3339) + "/" + end.UTC().Format(time.RFC3339)),
		Interval:        to.Ptr(r.interval),
		Metricnames:     to.Ptr(strings.Join([]string{metricActive, metricDead, metricIncoming, metricOutgoing}, ",")),
		Aggregation:     to.Ptr("Average,Total"),
		Metricnamespace: to.Ptr("Microsoft.ServiceBus/namespaces"),
	}
	if entity != "" {
		opts.Filter = to.Ptr(fmt.Sprintf("EntityName eq '%s'", entity))
	}
	resp, err := client.List(ctx, namespaceID, opts)
	if err != nil {
		return nil, err
	}
	data := metricSeries{}
	for _, metric := range resp.Value {
		if metric.Name == nil {
			continue
		}
		name := deref(metric.Name.Value)
		sums := map[time.Time]float64{}
		for _, ts := range metric.Timeseries {
			for _, v := range ts.Data {
				if v.TimeStamp == nil {
					continue
				}
				switch name {
				case metricActive, metricDead:
					if v.Average != nil {
						sums[*v.TimeStamp] += *v.Average
					}
				default:
					sums[*v.TimeStamp] += deref(v.Total)
				}
			}
		}
		points := make([]tslc.TimePoint, 0, len(sums))
		for t, v := range sums {
			points = append(points, tslc.TimePoint{Time: t, Value: v})
		}
		slices.SortFunc(points, func(a, b tslc.TimePoint) int { return a.Time.Compare(b.Time) })
		data[name] = points
	}
	return data, nil
}

func (m model) loadChart(cv *chartView, push bool) tea.Cmd {
	r := chartRanges[cv.rangeIdx]
	now := time.Now().Truncate(time.Minute)
	from := now.Add(-r.span)
	namespaceID, entity := cv.target.id, cv.entity
	return func() tea.Msg {
		data, err := m.az.sbMetrics(context.Background(), namespaceID, entity, r, from, now)
		return chartMsg{cv: cv, data: data, from: from, to: now, push: push, err: err}
	}
}

func newChartView(it item) *chartView {
	cv := &chartView{target: it, rangeIdx: 1}
	switch it.kind {
	case kindQueue, kindTopic:
		cv.entity = it.container
	case kindSBSubscription:
		cv.entity = it.container
		cv.note = "Azure has no per-subscription metrics, showing topic " + it.container
	}
	return cv
}

func (cv *chartView) title() string {
	name := cv.target.title
	if cv.target.kind == kindServiceBus {
		name += " (whole namespace)"
	}
	return name + " · " + chartRanges[cv.rangeIdx].label
}

func last(points []tslc.TimePoint) float64 {
	if len(points) == 0 {
		return 0
	}
	return points[len(points)-1].Value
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

func legend(c, label string) string {
	return lipgloss.NewStyle().Foreground(col(c)).Render("■ ") + label
}

func (cv *chartView) panel(width, height int, names []string, colors []string) string {
	r := chartRanges[cv.rangeIdx]
	top := 1.0
	for _, n := range names {
		top = max(top, peak(cv.data[n]))
	}
	axis := lipgloss.NewStyle().Foreground(col(theme.Muted))
	label := lipgloss.NewStyle().Foreground(col(theme.Subtext))
	c := tslc.New(width, height,
		tslc.WithTimeRange(cv.from, cv.to),
		tslc.WithYRange(0, top*1.1),
		tslc.WithAxesStyles(axis, label),
		tslc.WithXYSteps(4, 2),
		tslc.WithXLabelFormatter(func(_ int, v float64) string { return time.Unix(int64(v), 0).Format(r.layout) }),
		tslc.WithYLabelFormatter(func(_ int, v float64) string { return fmt.Sprintf("%.0f", v) }),
	)
	for i, n := range names {
		c.SetDataSetStyle(n, lipgloss.NewStyle().Foreground(col(colors[i])))
		for _, p := range cv.data[n] {
			c.PushDataSet(n, p)
		}
	}
	c.DrawBrailleAll()
	return c.View()
}

func (cv *chartView) view(width, height int) string {
	header := titleStyle.Render(cv.title())
	if cv.note != "" {
		header += "  " + rightStyle.Render(cv.note)
	}
	depth := fmt.Sprintf("%s   %s   %s",
		lipgloss.NewStyle().Bold(true).Render("Messages in queue"),
		legend(theme.Accent, fmt.Sprintf("active now %.0f, peak %.0f", last(cv.data[metricActive]), peak(cv.data[metricActive]))),
		legend(theme.Error, fmt.Sprintf("dead-lettered now %.0f, peak %.0f", last(cv.data[metricDead]), peak(cv.data[metricDead]))))
	flow := fmt.Sprintf("%s   %s   %s",
		lipgloss.NewStyle().Bold(true).Render("Throughput per interval"),
		legend(theme.Success, fmt.Sprintf("incoming %.0f total", sum(cv.data[metricIncoming]))),
		legend(theme.Warning, fmt.Sprintf("outgoing %.0f total", sum(cv.data[metricOutgoing]))))
	panelHeight := max((height-6)/2, 4)
	return strings.Join([]string{
		header,
		"",
		depth,
		cv.panel(width-2, panelHeight, []string{metricActive, metricDead}, []string{theme.Accent, theme.Error}),
		flow,
		cv.panel(width-2, panelHeight, []string{metricIncoming, metricOutgoing}, []string{theme.Success, theme.Warning}),
	}, "\n")
}
