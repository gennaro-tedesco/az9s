package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"charm.land/bubbles/v2/list"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v4"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
)

const (
	iconSecret     = ""
	iconQueue      = ""
	iconTopic      = ""
	iconSBSub      = ""
	iconEventHub   = ""
	iconSlot       = ""
	iconSetting    = ""
	maskedValue    = "••••••••"
	timeLayout     = "2006-01-02 15:04"
	productionSlot = "production"
)

func (az *azure) vaultClient(vault string) (*azsecrets.Client, error) {
	az.mu.Lock()
	defer az.mu.Unlock()
	if client, ok := az.vaults[vault]; ok {
		return client, nil
	}
	client, err := azsecrets.NewClient("https://"+vault+".vault.azure.net/", az.cred, nil)
	if err != nil {
		return nil, err
	}
	az.vaults[vault] = client
	return client, nil
}

func (az *azure) secrets(ctx context.Context, vault, vaultID string) ([]list.Item, error) {
	client, err := az.vaultClient(vault)
	if err != nil {
		return nil, err
	}
	var items []list.Item
	pager := client.NewListSecretPropertiesPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range page.Value {
			if s.ID == nil {
				continue
			}
			var parts []string
			if a := s.Attributes; a != nil {
				if !deref(a.Enabled) {
					parts = append(parts, "disabled")
				}
				if a.Updated != nil {
					parts = append(parts, "updated "+a.Updated.Format(timeLayout))
				}
				if a.Expires != nil {
					parts = append(parts, "expires "+a.Expires.Format(timeLayout))
				}
			}
			if ct := deref(s.ContentType); ct != "" {
				parts = append(parts, ct)
			}
			items = append(items, item{kind: kindSecret, icon: iconSecret, title: s.ID.Name(), desc: strings.Join(parts, " · "), id: vaultID, account: vault})
		}
	}
	return sortItems(items), nil
}

func (az *azure) secretValue(ctx context.Context, vault, name string) (string, error) {
	client, err := az.vaultClient(vault)
	if err != nil {
		return "", err
	}
	resp, err := client.GetSecret(ctx, name, "", nil)
	if err != nil {
		return "", err
	}
	return deref(resp.Value), nil
}

func countsText(c *armservicebus.MessageCountDetails) string {
	if c == nil {
		return ""
	}
	return fmt.Sprintf("%d active · %d DLQ", deref(c.ActiveMessageCount), deref(c.DeadLetterMessageCount))
}

type pageFunc func(context.Context) ([]list.Item, bool, error)

func failed(err error) pageFunc {
	return func(context.Context) ([]list.Item, bool, error) { return nil, false, err }
}

func pagesOf[T any](p *runtime.Pager[T], conv func(T) []list.Item) pageFunc {
	return func(ctx context.Context) ([]list.Item, bool, error) {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, false, err
		}
		return conv(page), p.More(), nil
	}
}

func chain(fs ...pageFunc) pageFunc {
	return func(ctx context.Context) ([]list.Item, bool, error) {
		items, more, err := fs[0](ctx)
		if err == nil && !more && len(fs) > 1 {
			fs, more = fs[1:], true
		}
		return items, more, err
	}
}

func drain(ctx context.Context, next pageFunc) ([]list.Item, error) {
	var all []list.Item
	for {
		items, more, err := next(ctx)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if !more {
			return sortItems(all), nil
		}
	}
}

func (az *azure) sbEntityPages(namespaceID string) pageFunc {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return failed(err)
	}
	queues, err := armservicebus.NewQueuesClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return failed(err)
	}
	topics, err := armservicebus.NewTopicsClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return failed(err)
	}
	return chain(
		pagesOf(queues.NewListByNamespacePager(id.ResourceGroupName, id.Name, nil), func(page armservicebus.QueuesClientListByNamespaceResponse) []list.Item {
			var items []list.Item
			for _, q := range page.Value {
				it := item{kind: kindQueue, icon: iconQueue, title: deref(q.Name), desc: "queue", id: namespaceID, account: id.Name, container: deref(q.Name)}
				if q.Properties != nil {
					it.right = countsText(q.Properties.CountDetails)
				}
				items = append(items, it)
			}
			return items
		}),
		pagesOf(topics.NewListByNamespacePager(id.ResourceGroupName, id.Name, nil), func(page armservicebus.TopicsClientListByNamespaceResponse) []list.Item {
			var items []list.Item
			for _, t := range page.Value {
				it := item{kind: kindTopic, icon: iconTopic, title: deref(t.Name), desc: "topic", id: namespaceID, account: id.Name, container: deref(t.Name)}
				if t.Properties != nil {
					it.right = fmt.Sprintf("%d subscriptions", deref(t.Properties.SubscriptionCount))
				}
				items = append(items, it)
			}
			return items
		}),
	)
}

func (az *azure) sbEntities(ctx context.Context, namespaceID string) ([]list.Item, error) {
	return drain(ctx, az.sbEntityPages(namespaceID))
}

func (az *azure) sbSubscriptionPages(namespaceID, topic string) pageFunc {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return failed(err)
	}
	client, err := armservicebus.NewSubscriptionsClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return failed(err)
	}
	return pagesOf(client.NewListByTopicPager(id.ResourceGroupName, id.Name, topic, nil), func(page armservicebus.SubscriptionsClientListByTopicResponse) []list.Item {
		var items []list.Item
		for _, s := range page.Value {
			it := item{kind: kindSBSubscription, icon: iconSBSub, title: deref(s.Name), desc: "subscription of " + topic, id: namespaceID, account: id.Name, container: topic, prefix: deref(s.Name)}
			if s.Properties != nil {
				it.right = countsText(s.Properties.CountDetails)
			}
			items = append(items, it)
		}
		return items
	})
}

func (az *azure) eventHubPages(namespaceID string) pageFunc {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return failed(err)
	}
	client, err := armeventhub.NewEventHubsClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return failed(err)
	}
	return pagesOf(client.NewListByNamespacePager(id.ResourceGroupName, id.Name, nil), func(page armeventhub.EventHubsClientListByNamespaceResponse) []list.Item {
		var items []list.Item
		for _, h := range page.Value {
			it := item{kind: kindEventHub, icon: iconEventHub, title: deref(h.Name), desc: "event hub", id: namespaceID, account: id.Name, container: deref(h.Name)}
			if h.Properties != nil {
				it.right = fmt.Sprintf("%d partitions", deref(h.Properties.PartitionCount))
			}
			items = append(items, it)
		}
		return items
	})
}

func (az *azure) eventHubs(ctx context.Context, namespaceID string) ([]list.Item, error) {
	return drain(ctx, az.eventHubPages(namespaceID))
}

func (az *azure) slots(ctx context.Context, siteID string) ([]list.Item, error) {
	id, err := arm.ParseResourceID(siteID)
	if err != nil {
		return nil, err
	}
	client, err := armappservice.NewWebAppsClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return nil, err
	}
	items := []list.Item{item{kind: kindSlot, icon: iconSlot, title: productionSlot, desc: "production slot", id: siteID, account: id.Name}}
	pager := client.NewListSlotsPager(id.ResourceGroupName, id.Name, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range page.Value {
			slot := path.Base(deref(s.Name))
			desc := "deployment slot"
			if s.Properties != nil && s.Properties.State != nil {
				desc += " · " + strings.ToLower(*s.Properties.State)
			}
			items = append(items, item{kind: kindSlot, icon: iconSlot, title: slot, desc: desc, id: siteID, account: id.Name, container: slot})
		}
	}
	return items, nil
}

func (az *azure) appSettings(ctx context.Context, slot item) ([]list.Item, error) {
	id, err := arm.ParseResourceID(slot.id)
	if err != nil {
		return nil, err
	}
	client, err := armappservice.NewWebAppsClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return nil, err
	}
	var settings map[string]*string
	if slot.container == "" {
		resp, err := client.ListApplicationSettings(ctx, id.ResourceGroupName, id.Name, nil)
		if err != nil {
			return nil, err
		}
		settings = resp.Properties
	} else {
		resp, err := client.ListApplicationSettingsSlot(ctx, id.ResourceGroupName, id.Name, slot.container, nil)
		if err != nil {
			return nil, err
		}
		settings = resp.Properties
	}
	var items []list.Item
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		items = append(items, item{kind: kindSetting, icon: iconSetting, title: name, desc: "app setting · " + cmp.Or(slot.container, productionSlot), id: slot.id, account: slot.account, container: slot.container, value: deref(settings[name])})
	}
	return items, nil
}
