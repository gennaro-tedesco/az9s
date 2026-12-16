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

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v4"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/keyvault/armkeyvault"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
)

func (az *azure) vaultClient(vault string) (*azsecrets.Client, error) {
	return cached(&az.mu, az.vaults, vault, func() (*azsecrets.Client, error) {
		return azsecrets.NewClient("https://"+vault+".vault.azure.net/", az.cred, &azsecrets.ClientOptions{ClientOptions: clientOptions()})
	})
}

func (az *azure) certClient(vault string) (*azcertificates.Client, error) {
	return cached(&az.mu, az.certs, vault, func() (*azcertificates.Client, error) {
		return azcertificates.NewClient("https://"+vault+".vault.azure.net/", az.cred, &azcertificates.ClientOptions{ClientOptions: clientOptions()})
	})
}

func vaultDesc(enabled *bool, updated, expires *time.Time, extra string) string {
	var parts []string
	if !deref(enabled) {
		parts = append(parts, "disabled")
	}
	if updated != nil {
		parts = append(parts, "updated "+updated.Format(timeLayout))
	}
	if expires != nil {
		parts = append(parts, "expires "+expires.Format(timeLayout))
	}
	if extra != "" {
		parts = append(parts, extra)
	}
	return strings.Join(parts, " · ")
}

func secretDesc(a *azsecrets.SecretAttributes, contentType string) string {
	if a == nil {
		return contentType
	}
	return vaultDesc(a.Enabled, a.Updated, a.Expires, contentType)
}

func unixTime(sec *int64) *time.Time {
	if sec == nil {
		return nil
	}
	t := time.Unix(*sec, 0)
	return &t
}

func (az *azure) keysClient(vaultID string) (*armkeyvault.KeysClient, *arm.ResourceID, error) {
	id, err := arm.ParseResourceID(vaultID)
	if err != nil {
		return nil, nil, err
	}
	client, err := armkeyvault.NewKeysClient(id.SubscriptionID, az.cred, armOptions())
	return client, id, err
}

func (az *azure) key(ctx context.Context, vault, name string) (azkeys.KeyBundle, error) {
	client, err := cached(&az.mu, az.keys, vault, func() (*azkeys.Client, error) {
		return azkeys.NewClient("https://"+vault+".vault.azure.net/", az.cred, &azkeys.ClientOptions{ClientOptions: clientOptions()})
	})
	if err != nil {
		return azkeys.KeyBundle{}, err
	}
	resp, err := client.GetKey(ctx, name, "", nil)
	return resp.KeyBundle, err
}

func cliTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05-07:00")
}

func keyJSON(k azkeys.KeyBundle) (string, error) {
	a, jwk := deref(k.Attributes), deref(k.Key)
	out := map[string]any{
		"attributes": map[string]any{
			"created":         cliTime(a.Created),
			"enabled":         a.Enabled,
			"expires":         cliTime(a.Expires),
			"exportable":      a.Exportable,
			"hsmPlatform":     a.HSMPlatform,
			"keySize":         a.KeySize,
			"notBefore":       cliTime(a.NotBefore),
			"recoverableDays": a.RecoverableDays,
			"recoveryLevel":   a.RecoveryLevel,
			"updated":         cliTime(a.Updated),
		},
		"key": map[string]any{
			"crv":    jwk.Crv,
			"d":      jwk.D,
			"dp":     jwk.DP,
			"dq":     jwk.DQ,
			"e":      jwk.E,
			"k":      jwk.K,
			"keyOps": jwk.KeyOps,
			"kid":    jwk.KID,
			"kty":    jwk.Kty,
			"n":      jwk.N,
			"p":      jwk.P,
			"q":      jwk.Q,
			"qi":     jwk.QI,
			"t":      jwk.T,
			"x":      jwk.X,
			"y":      jwk.Y,
		},
		"managed":       k.Managed,
		"releasePolicy": nil,
		"tags":          k.Tags,
	}
	if p := k.ReleasePolicy; p != nil {
		out["releasePolicy"] = map[string]any{
			"contentType":   p.ContentType,
			"encodedPolicy": string(p.EncodedPolicy),
			"immutable":     p.Immutable,
		}
	}
	if a.ExternalKey != nil && a.ExternalKey.ID != nil {
		out["externalKeyId"] = a.ExternalKey.ID
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(out)
	return strings.TrimSpace(b.String()), err
}

func (az *azure) keyPages(vault, vaultID string) pageFunc {
	client, id, err := az.keysClient(vaultID)
	if err != nil {
		return failed(err)
	}
	return pagesOf(client.NewListPager(id.ResourceGroupName, id.Name, nil), func(page armkeyvault.KeysClientListResponse) []item {
		var items []item
		for _, k := range page.Value {
			if k.Name == nil {
				continue
			}
			desc := ""
			if p := k.Properties; p != nil && p.Attributes != nil {
				desc = vaultDesc(p.Attributes.Enabled, unixTime(p.Attributes.Updated), unixTime(p.Attributes.Expires), "")
			}
			items = append(items, item{kind: kindKey, icon: iconKey, title: *k.Name, desc: desc, id: vaultID, vault: vault})
		}
		return items
	})
}

func (az *azure) certificatePages(vault, vaultID string) pageFunc {
	client, err := az.certClient(vault)
	if err != nil {
		return failed(err)
	}
	return pagesOf(client.NewListCertificatePropertiesPager(nil), func(page azcertificates.ListCertificatePropertiesResponse) []item {
		var items []item
		for _, c := range page.Value {
			if c.ID == nil {
				continue
			}
			desc := ""
			if a := c.Attributes; a != nil {
				desc = vaultDesc(a.Enabled, a.Updated, a.Expires, "")
			}
			items = append(items, item{kind: kindCertificate, icon: iconCertificate, title: c.ID.Name(), desc: desc, id: vaultID, vault: vault})
		}
		return items
	})
}

func (az *azure) secretPages(vault, vaultID string) pageFunc {
	client, err := az.vaultClient(vault)
	if err != nil {
		return failed(err)
	}
	return pagesOf(client.NewListSecretPropertiesPager(nil), func(page azsecrets.ListSecretPropertiesResponse) []item {
		var items []item
		for _, s := range page.Value {
			if s.ID == nil {
				continue
			}
			items = append(items, item{kind: kindSecret, icon: iconSecret, title: s.ID.Name(), desc: secretDesc(s.Attributes, deref(s.ContentType)), id: vaultID, vault: vault})
		}
		return items
	})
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

func (az *azure) sbEntityPages(namespaceID string) pageFunc {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return failed(err)
	}
	queues, err := armservicebus.NewQueuesClient(id.SubscriptionID, az.cred, armOptions())
	if err != nil {
		return failed(err)
	}
	topics, err := armservicebus.NewTopicsClient(id.SubscriptionID, az.cred, armOptions())
	if err != nil {
		return failed(err)
	}
	return parallel(
		pagesOf(queues.NewListByNamespacePager(id.ResourceGroupName, id.Name, nil), func(page armservicebus.QueuesClientListByNamespaceResponse) []item {
			var items []item
			for _, q := range page.Value {
				it := item{kind: kindQueue, icon: iconQueue, title: deref(q.Name), desc: "queue", id: namespaceID, entity: entityRef{namespace: id.Name, name: deref(q.Name)}}
				if q.Properties != nil {
					it.right = countsText(q.Properties.CountDetails)
				}
				items = append(items, it)
			}
			return items
		}),
		pagesOf(topics.NewListByNamespacePager(id.ResourceGroupName, id.Name, nil), func(page armservicebus.TopicsClientListByNamespaceResponse) []item {
			var items []item
			for _, t := range page.Value {
				it := item{kind: kindTopic, icon: iconTopic, title: deref(t.Name), desc: "topic", id: namespaceID, entity: entityRef{namespace: id.Name, name: deref(t.Name)}}
				if t.Properties != nil {
					it.right = fmt.Sprintf("%d subscriptions", deref(t.Properties.SubscriptionCount))
				}
				items = append(items, it)
			}
			return items
		}),
	)
}

func (az *azure) sbEntities(ctx context.Context, namespaceID string) ([]item, error) {
	return drain(ctx, az.sbEntityPages(namespaceID))
}

func (az *azure) sbSubscriptionPages(namespaceID, topic string) pageFunc {
	id, err := arm.ParseResourceID(namespaceID)
	if err != nil {
		return failed(err)
	}
	client, err := armservicebus.NewSubscriptionsClient(id.SubscriptionID, az.cred, armOptions())
	if err != nil {
		return failed(err)
	}
	return pagesOf(client.NewListByTopicPager(id.ResourceGroupName, id.Name, topic, nil), func(page armservicebus.SubscriptionsClientListByTopicResponse) []item {
		var items []item
		for _, s := range page.Value {
			it := item{kind: kindSBSubscription, icon: iconSBSub, title: deref(s.Name), desc: "subscription of " + topic, id: namespaceID, entity: entityRef{namespace: id.Name, name: deref(s.Name), topic: topic}}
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
	client, err := armeventhub.NewEventHubsClient(id.SubscriptionID, az.cred, armOptions())
	if err != nil {
		return failed(err)
	}
	return pagesOf(client.NewListByNamespacePager(id.ResourceGroupName, id.Name, nil), func(page armeventhub.EventHubsClientListByNamespaceResponse) []item {
		var items []item
		for _, h := range page.Value {
			it := item{kind: kindEventHub, icon: iconEventHub, title: deref(h.Name), desc: "event hub", id: namespaceID, entity: entityRef{namespace: id.Name, name: deref(h.Name)}}
			if h.Properties != nil {
				it.right = fmt.Sprintf("%d partitions", deref(h.Properties.PartitionCount))
			}
			items = append(items, it)
		}
		return items
	})
}

func (az *azure) eventHubs(ctx context.Context, namespaceID string) ([]item, error) {
	return drain(ctx, az.eventHubPages(namespaceID))
}

func (az *azure) slotPages(siteID string) pageFunc {
	id, err := arm.ParseResourceID(siteID)
	if err != nil {
		return failed(err)
	}
	client, err := armappservice.NewWebAppsClient(id.SubscriptionID, az.cred, armOptions())
	if err != nil {
		return failed(err)
	}
	return chain(
		fixed(item{kind: kindSlot, icon: iconSlot, title: productionSlot, desc: "production slot", id: siteID, site: siteRef{name: id.Name}}),
		pagesOf(client.NewListSlotsPager(id.ResourceGroupName, id.Name, nil), func(page armappservice.WebAppsClientListSlotsResponse) []item {
			var items []item
			for _, s := range page.Value {
				slot := path.Base(deref(s.Name))
				desc := "deployment slot"
				if s.Properties != nil && s.Properties.State != nil {
					desc += " · " + strings.ToLower(*s.Properties.State)
				}
				items = append(items, item{kind: kindSlot, icon: iconSlot, title: slot, desc: desc, id: siteID, site: siteRef{name: id.Name, slot: slot}})
			}
			return items
		}),
	)
}

func (az *azure) appSettings(ctx context.Context, slot item) ([]item, error) {
	id, err := arm.ParseResourceID(slot.id)
	if err != nil {
		return nil, err
	}
	client, err := armappservice.NewWebAppsClient(id.SubscriptionID, az.cred, armOptions())
	if err != nil {
		return nil, err
	}
	var settings map[string]*string
	if slot.site.slot == "" {
		resp, err := client.ListApplicationSettings(ctx, id.ResourceGroupName, id.Name, nil)
		if err != nil {
			return nil, err
		}
		settings = resp.Properties
	} else {
		resp, err := client.ListApplicationSettingsSlot(ctx, id.ResourceGroupName, id.Name, slot.site.slot, nil)
		if err != nil {
			return nil, err
		}
		settings = resp.Properties
	}
	var items []item
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		ref := slot.site
		ref.value = deref(settings[name])
		items = append(items, item{kind: kindSetting, icon: iconSetting, title: name, desc: "app setting · " + cmp.Or(slot.site.slot, productionSlot), id: slot.id, site: ref})
	}
	return items, nil
}
