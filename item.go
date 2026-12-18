package main

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/list"
)

type kind int

const (
	kindSubscription kind = iota
	kindResource
	kindStorageAccount
	kindContainer
	kindFolder
	kindBlob
	kindTypeChoice
	kindAllResources
	kindKeyVault
	kindServiceBus
	kindWebApp
	kindSecret
	kindQueue
	kindTopic
	kindSBSubscription
	kindSlot
	kindSetting
	kindEventHubs
	kindEventHub
	kindTagChoice
	kindResourceGroup
	kindRole
	kindKey
	kindCertificate
)

type treeRow uint8

const (
	treeNone treeRow = iota
	treeTop
	treeGroup
	treeEmpty
	treeLeaf
)

const resourceGroupType = "microsoft.resources/subscriptions/resourcegroups"

var resourceKinds = map[string]kind{
	resourceGroupType:                   kindResourceGroup,
	"microsoft.storage/storageaccounts": kindStorageAccount,
	"microsoft.keyvault/vaults":         kindKeyVault,
	"microsoft.servicebus/namespaces":   kindServiceBus,
	"microsoft.eventhub/namespaces":     kindEventHubs,
	"microsoft.web/sites":               kindWebApp,
}

func (k kind) isResource() bool {
	return k == kindResource || k == kindStorageAccount || k == kindKeyVault || k == kindServiceBus || k == kindEventHubs || k == kindWebApp
}

const allSubscriptions = "*"

const (
	iconSubscription = ""
	iconContainer    = ""
	iconFolder       = ""
	iconBlob         = ""
	iconFilter       = ""
	iconDefault      = ""
	iconAll          = ""
	iconSecret       = ""
	iconKey          = ""
	iconCertificate  = ""
	iconQueue        = ""
	iconTopic        = ""
	iconSBSub        = ""
	iconEventHub     = ""
	iconSlot         = ""
	iconSetting      = ""
	iconTag          = ""
	iconGroup        = ""
	maskedValue      = "••••••••"
	timeLayout       = "2006-01-02 15:04"
	productionSlot   = "production"
)

var typeIcons = map[string]string{
	resourceGroupType:                                  iconGroup,
	"microsoft.storage/storageaccounts":                "",
	"microsoft.keyvault/vaults":                        "",
	"microsoft.containerservice/managedclusters":       "",
	"microsoft.containerregistry/registries":           "",
	"microsoft.compute/virtualmachines":                "",
	"microsoft.compute/disks":                          "",
	"microsoft.web/sites":                              "",
	"microsoft.web/serverfarms":                        "",
	"microsoft.managedidentity/userassignedidentities": "",
}

var providerIcons = map[string]string{
	"microsoft.network":             "",
	"microsoft.sql":                 "",
	"microsoft.documentdb":          "",
	"microsoft.dbforpostgresql":     "",
	"microsoft.dbformysql":          "",
	"microsoft.insights":            "",
	"microsoft.operationalinsights": "",
	"microsoft.servicebus":          "",
	"microsoft.eventhub":            "",
	"microsoft.cognitiveservices":   "",
}

func typeIcon(typ string) string {
	typ = strings.ToLower(typ)
	if icon, ok := typeIcons[typ]; ok {
		return icon
	}
	provider, _, _ := strings.Cut(typ, "/")
	if icon, ok := providerIcons[provider]; ok {
		return icon
	}
	return iconDefault
}

type blobRef struct {
	account   string
	container string
	path      string
	etag      string
	access    string
}

func (b blobRef) key() string { return b.account + "/" + b.container + "/" + b.path }

type entityRef struct {
	namespace string
	name      string
	topic     string
}

type siteRef struct {
	name  string
	slot  string
	value string
}

type item struct {
	kind         kind
	icon         string
	title        string
	desc         string
	typ          string
	right        string
	id           string
	subscription string
	group        string
	tags         []string
	tenant       string
	vault        string
	blob         blobRef
	entity       entityRef
	site         siteRef
	role         roleRef
	tree         treeRow
}

func (i item) Title() string       { return i.icon + "  " + i.title }
func (i item) Description() string { return i.desc }
func (i item) FilterValue() string {
	if i.kind == kindRole {
		return i.title + " " + i.desc
	}
	return i.title
}

func (i item) key() string {
	return fmt.Sprint(i.kind, "|", i.id, "|", i.subscription, "|", i.group, "|", i.vault, "|", i.blob.key(), "|", i.entity, "|", i.site.name, "|", i.site.slot, "|", i.typ, "|", i.title)
}

type sortEntry struct {
	key string
	it  item
}

func sortItems(items []item) []item {
	entries := make([]sortEntry, len(items))
	for i, it := range items {
		entries[i] = sortEntry{key: strings.ToLower(it.title), it: it}
	}
	slices.SortStableFunc(entries, func(a, b sortEntry) int { return strings.Compare(a.key, b.key) })
	for i, e := range entries {
		items[i] = e.it
	}
	return items
}

func rows(items []item) []list.Item {
	out := make([]list.Item, len(items))
	for i, it := range items {
		out[i] = it
	}
	return out
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
