package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v4"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
)

const (
	iconSecret       = ""
	iconQueue        = ""
	iconTopic        = ""
	iconSBSub        = ""
	iconMessage      = ""
	iconSlot         = ""
	iconSetting      = ""
	peekLimit        = 50
	peekTimeout      = 30 * time.Second
	maskedValue      = "••••••••"
	timeLayout       = "2006-01-02 15:04"
	productionSlot   = "production"
	serviceBusSuffix = ".servicebus.windows.net"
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

func (az *azure) sbEntities(ctx context.Context, namespaceID string) ([]list.Item, error) {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return nil, err
	}
	queues, err := armservicebus.NewQueuesClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return nil, err
	}
	topics, err := armservicebus.NewTopicsClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return nil, err
	}
	var items []list.Item
	qp := queues.NewListByNamespacePager(id.ResourceGroupName, id.Name, nil)
	for qp.More() {
		page, err := qp.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, q := range page.Value {
			it := item{kind: kindQueue, icon: iconQueue, title: deref(q.Name), desc: "queue", id: namespaceID, account: id.Name, container: deref(q.Name)}
			if q.Properties != nil {
				it.right = countsText(q.Properties.CountDetails)
			}
			items = append(items, it)
		}
	}
	tp := topics.NewListByNamespacePager(id.ResourceGroupName, id.Name, nil)
	for tp.More() {
		page, err := tp.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, t := range page.Value {
			it := item{kind: kindTopic, icon: iconTopic, title: deref(t.Name), desc: "topic", id: namespaceID, account: id.Name, container: deref(t.Name)}
			if t.Properties != nil {
				it.right = fmt.Sprintf("%d subscriptions", deref(t.Properties.SubscriptionCount))
			}
			items = append(items, it)
		}
	}
	return sortItems(items), nil
}

func (az *azure) sbSubscriptions(ctx context.Context, namespaceID, topic string) ([]list.Item, error) {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return nil, err
	}
	client, err := armservicebus.NewSubscriptionsClient(id.SubscriptionID, az.cred, nil)
	if err != nil {
		return nil, err
	}
	var items []list.Item
	pager := client.NewListByTopicPager(id.ResourceGroupName, id.Name, topic, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range page.Value {
			it := item{kind: kindSBSubscription, icon: iconSBSub, title: deref(s.Name), desc: "subscription of " + topic, id: namespaceID, account: id.Name, container: topic, prefix: deref(s.Name)}
			if s.Properties != nil {
				it.right = countsText(s.Properties.CountDetails)
			}
			items = append(items, it)
		}
	}
	return sortItems(items), nil
}

func (az *azure) peek(ctx context.Context, entity item, deadLetter bool) ([]list.Item, error) {
	ctx, cancel := context.WithTimeout(ctx, peekTimeout)
	defer cancel()
	client, err := azservicebus.NewClient(entity.account+serviceBusSuffix, az.cred, nil)
	if err != nil {
		return nil, err
	}
	defer client.Close(ctx)
	opts := &azservicebus.ReceiverOptions{}
	if deadLetter {
		opts.SubQueue = azservicebus.SubQueueDeadLetter
	}
	var receiver *azservicebus.Receiver
	if entity.kind == kindSBSubscription {
		receiver, err = client.NewReceiverForSubscription(entity.container, entity.prefix, opts)
	} else {
		receiver, err = client.NewReceiverForQueue(entity.container, opts)
	}
	if err != nil {
		return nil, err
	}
	defer receiver.Close(ctx)
	msgs, err := receiver.PeekMessages(ctx, peekLimit, nil)
	if err != nil {
		return nil, err
	}
	var items []list.Item
	for _, msg := range msgs {
		title := fmt.Sprintf("#%d %s", deref(msg.SequenceNumber), cmp.Or(deref(msg.Subject), msg.MessageID))
		preview := strings.Join(strings.Fields(string(msg.Body)), " ")
		desc := ""
		if msg.EnqueuedTime != nil {
			desc = msg.EnqueuedTime.Format(timeLayout) + " · "
		}
		desc += preview
		items = append(items, item{kind: kindMessage, icon: iconMessage, title: title, desc: desc, id: entity.id, value: messageJSON(msg)})
	}
	return items, nil
}

func messageJSON(msg *azservicebus.ReceivedMessage) string {
	var body any = string(msg.Body)
	if json.Valid(msg.Body) {
		body = json.RawMessage(msg.Body)
	}
	out, err := json.MarshalIndent(map[string]any{
		"sequenceNumber":        msg.SequenceNumber,
		"messageId":             msg.MessageID,
		"subject":               msg.Subject,
		"contentType":           msg.ContentType,
		"correlationId":         msg.CorrelationID,
		"enqueuedTime":          msg.EnqueuedTime,
		"deliveryCount":         msg.DeliveryCount,
		"deadLetterReason":      msg.DeadLetterReason,
		"applicationProperties": msg.ApplicationProperties,
		"body":                  body,
	}, "", "  ")
	if err != nil {
		return string(msg.Body)
	}
	return string(out)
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
