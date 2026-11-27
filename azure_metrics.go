package main

import (
	"context"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
)

type metricValues map[string]map[time.Time]float64

func (az *azure) metrics(ctx context.Context, namespaceID, metricNamespace string, names []string, interval string, start, end time.Time) (map[string]metricValues, error) {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return nil, err
	}
	client, err := armmonitor.NewMetricsClient(id.SubscriptionID, az.cred, armOptions())
	if err != nil {
		return nil, err
	}
	resp, err := client.List(ctx, namespaceID, &armmonitor.MetricsClientListOptions{
		Timespan:        to.Ptr(start.UTC().Format(time.RFC3339) + "/" + end.UTC().Format(time.RFC3339)),
		Interval:        to.Ptr(interval),
		Metricnames:     to.Ptr(strings.Join(names, ",")),
		Aggregation:     to.Ptr("Total"),
		Metricnamespace: to.Ptr(metricNamespace),
		Filter:          to.Ptr("EntityName eq '*'"),
		Top:             to.Ptr[int32](1000),
	})
	if err != nil {
		return nil, err
	}
	data := map[string]metricValues{}
	for _, metric := range resp.Value {
		if metric.Name == nil {
			continue
		}
		name := deref(metric.Name.Value)
		for _, ts := range metric.Timeseries {
			entity := entityName(ts.Metadatavalues)
			if data[entity] == nil {
				data[entity] = metricValues{}
			}
			if data[entity][name] == nil {
				data[entity][name] = map[time.Time]float64{}
			}
			for _, v := range ts.Data {
				if v.TimeStamp != nil {
					data[entity][name][*v.TimeStamp] = deref(v.Total)
				}
			}
		}
	}
	return data, nil
}

func entityName(values []*armmonitor.MetadataValue) string {
	entity := ""
	for _, md := range values {
		if md.Name != nil && strings.EqualFold(deref(md.Name.Value), "EntityName") {
			entity = deref(md.Value)
		}
	}
	return entity
}
