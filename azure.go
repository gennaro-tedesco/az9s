package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/list"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armsubscriptions"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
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
	kindMessage
	kindSlot
	kindSetting
)

var resourceKinds = map[string]kind{
	"microsoft.storage/storageaccounts": kindStorageAccount,
	"microsoft.keyvault/vaults":         kindKeyVault,
	"microsoft.servicebus/namespaces":   kindServiceBus,
	"microsoft.web/sites":               kindWebApp,
}

func (k kind) isResource() bool {
	return k == kindResource || k == kindStorageAccount || k == kindKeyVault || k == kindServiceBus || k == kindWebApp
}

const allSubscriptions = "*"

const (
	iconSubscription = ""
	iconContainer    = ""
	iconFolder       = ""
	iconBlob         = ""
	iconFilter       = ""
	iconDefault      = ""
	iconAll          = "\uf03a"
)

var typeIcons = map[string]string{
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

type item struct {
	kind         kind
	icon         string
	title        string
	desc         string
	typ          string
	right        string
	id           string
	etag         string
	access       string
	value        string
	subscription string
	account      string
	container    string
	prefix       string
}

func (i item) countKey() string { return i.account + "/" + i.container + "/" + i.prefix }

func (i item) Title() string       { return i.icon + "  " + i.title }
func (i item) Description() string { return i.desc }
func (i item) FilterValue() string { return i.title }

type azure struct {
	cred    azcore.TokenCredential
	mu      sync.Mutex
	clients map[string]*azblob.Client
	vaults  map[string]*azsecrets.Client
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func sortItems(items []list.Item) []list.Item {
	sort.SliceStable(items, func(a, b int) bool {
		return strings.ToLower(items[a].(item).title) < strings.ToLower(items[b].(item).title)
	})
	return items
}

func (az *azure) subscriptions(ctx context.Context) ([]list.Item, error) {
	client, err := armsubscriptions.NewClient(az.cred, nil)
	if err != nil {
		return nil, err
	}
	var items []list.Item
	pager := client.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range page.Value {
			id := deref(s.SubscriptionID)
			items = append(items, item{kind: kindSubscription, icon: iconSubscription, title: deref(s.DisplayName), desc: id, id: "/subscriptions/" + id, subscription: id})
		}
	}
	return sortItems(items), nil
}

func (az *azure) allResources(ctx context.Context) (map[string][]list.Item, error) {
	client, err := armresourcegraph.NewClient(az.cred, nil)
	if err != nil {
		return nil, err
	}
	req := armresourcegraph.QueryRequest{
		Query:   to.Ptr("Resources | order by id asc | project id, name, type, resourceGroup, location, subscriptionId"),
		Options: &armresourcegraph.QueryRequestOptions{ResultFormat: to.Ptr(armresourcegraph.ResultFormatObjectArray)},
	}
	bySubscription := map[string][]list.Item{}
	for {
		resp, err := client.Resources(ctx, req, nil)
		if err != nil {
			return nil, err
		}
		rows, _ := resp.Data.([]any)
		for _, row := range rows {
			r, ok := row.(map[string]any)
			if !ok {
				continue
			}
			field := func(name string) string {
				s, _ := r[name].(string)
				return s
			}
			name, typ, sub := field("name"), field("type"), field("subscriptionId")
			k, ok := resourceKinds[strings.ToLower(typ)]
			if !ok {
				k = kindResource
			}
			bySubscription[sub] = append(bySubscription[sub], item{
				kind:         k,
				icon:         typeIcon(typ),
				title:        name,
				desc:         fmt.Sprintf("%s · %s · %s", typ, field("resourceGroup"), field("location")),
				typ:          typ,
				id:           field("id"),
				subscription: sub,
				account:      name,
			})
		}
		if resp.SkipToken == nil {
			break
		}
		req.Options.SkipToken = resp.SkipToken
	}
	for sub := range bySubscription {
		sortItems(bySubscription[sub])
	}
	return bySubscription, nil
}

func (az *azure) details(ctx context.Context, id string) (string, error) {
	client, err := armresourcegraph.NewClient(az.cred, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Resources(ctx, armresourcegraph.QueryRequest{
		Query:   to.Ptr(fmt.Sprintf("Resources | where id =~ '%s'", id)),
		Options: &armresourcegraph.QueryRequestOptions{ResultFormat: to.Ptr(armresourcegraph.ResultFormatObjectArray)},
	}, nil)
	if err != nil {
		return "", err
	}
	rows, _ := resp.Data.([]any)
	if len(rows) == 0 {
		return "", fmt.Errorf("resource not found: %s", id)
	}
	out, err := json.MarshalIndent(rows[0], "", "  ")
	return string(out), err
}

const previewLimit = 256 << 10

type preview struct {
	data        []byte
	total       int64
	contentType string
}

func (az *azure) preview(ctx context.Context, account, containerName, name string) (preview, error) {
	client, err := az.blobClient(account)
	if err != nil {
		return preview{}, err
	}
	resp, err := client.ServiceClient().NewContainerClient(containerName).NewBlobClient(name).DownloadStream(ctx, &blob.DownloadStreamOptions{Range: blob.HTTPRange{Count: previewLimit}})
	if err != nil {
		var re *azcore.ResponseError
		if errors.As(err, &re) && re.ErrorCode == "InvalidRange" {
			return preview{}, nil
		}
		return preview{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	p := preview{data: data, total: int64(len(data)), contentType: deref(resp.ContentType)}
	if _, total, ok := strings.Cut(deref(resp.ContentRange), "/"); ok {
		if n, perr := strconv.ParseInt(total, 10, 64); perr == nil {
			p.total = n
		}
	}
	return p, err
}

func (az *azure) blobProperties(ctx context.Context, account, containerName, name string) (string, error) {
	client, err := az.blobClient(account)
	if err != nil {
		return "", err
	}
	p, err := client.ServiceClient().NewContainerClient(containerName).NewBlobClient(name).GetProperties(ctx, nil)
	if err != nil {
		return "", err
	}
	size := deref(p.ContentLength)
	rows := [][2]string{
		{"name", name},
		{"container", containerName},
		{"blob type", string(deref(p.BlobType))},
		{"content type", deref(p.ContentType)},
		{"content encoding", deref(p.ContentEncoding)},
		{"size", fmt.Sprintf("%s (%d bytes)", humanSize(size), size)},
		{"access tier", deref(p.AccessTier)},
		{"lease state", string(deref(p.LeaseState))},
		{"lease status", string(deref(p.LeaseStatus))},
		{"created", deref(p.CreationTime).Format(time.RFC3339)},
		{"last modified", deref(p.LastModified).Format(time.RFC3339)},
		{"etag", string(deref(p.ETag))},
		{"content md5", base64.StdEncoding.EncodeToString(p.ContentMD5)},
	}
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "%-17s %s\n", r[0]+":", r[1])
	}
	b.WriteString("metadata:")
	if len(p.Metadata) == 0 {
		b.WriteString(" {}\n")
	} else {
		b.WriteString("\n")
		for _, k := range slices.Sorted(maps.Keys(p.Metadata)) {
			fmt.Fprintf(&b, "  %s: %s\n", k, deref(p.Metadata[k]))
		}
	}
	return b.String(), nil
}

func portalURL(id string) string {
	return "https://portal.azure.com/#resource" + id
}

func containerPortalURL(accountID, containerName, etag, access string) string {
	return "https://portal.azure.com/#view/Microsoft_Azure_Storage/ContainerMenuBlade/~/overview/storageAccountId/" + url.PathEscape(accountID) +
		"/path/" + url.PathEscape(containerName) + "/etag/" + url.PathEscape(etag) + "/defaultId//publicAccessVal/" + access
}

func blobURL(account, containerName, name string) string {
	return (&url.URL{Scheme: "https", Host: account + ".blob.core.windows.net", Path: "/" + containerName + "/" + name}).String()
}

func (az *azure) blobClient(account string) (*azblob.Client, error) {
	az.mu.Lock()
	defer az.mu.Unlock()
	if client, ok := az.clients[account]; ok {
		return client, nil
	}
	opts := &azblob.ClientOptions{ClientOptions: azcore.ClientOptions{Retry: policy.RetryOptions{MaxRetries: 1}}}
	client, err := azblob.NewClient(fmt.Sprintf("https://%s.blob.core.windows.net/", account), az.cred, opts)
	if err != nil {
		return nil, err
	}
	az.clients[account] = client
	return client, nil
}

func nextMarker(marker *string) *string {
	if deref(marker) == "" {
		return nil
	}
	return marker
}

func (az *azure) page(ctx context.Context, account, containerName, prefix string, marker *string) ([]list.Item, *string, error) {
	client, err := az.blobClient(account)
	if err != nil {
		return nil, nil, err
	}
	if containerName == "" {
		page, err := client.NewListContainersPager(&azblob.ListContainersOptions{Marker: marker}).NextPage(ctx)
		if err != nil {
			return nil, nil, err
		}
		var items []list.Item
		for _, c := range page.ContainerItems {
			desc := "container"
			if c.Properties != nil && c.Properties.LastModified != nil {
				desc = "modified " + c.Properties.LastModified.Format("2006-01-02 15:04")
			}
			it := item{kind: kindContainer, icon: iconContainer, title: deref(c.Name), desc: desc, account: account, container: deref(c.Name), access: "None"}
			if c.Properties != nil {
				it.etag = string(deref(c.Properties.ETag))
				if a := string(deref(c.Properties.PublicAccess)); a != "" {
					it.access = strings.ToUpper(a[:1]) + a[1:]
				}
			}
			items = append(items, it)
		}
		return items, nextMarker(page.NextMarker), nil
	}
	page, err := client.ServiceClient().NewContainerClient(containerName).NewListBlobsHierarchyPager("/", &container.ListBlobsHierarchyOptions{Prefix: &prefix, Marker: marker}).NextPage(ctx)
	if err != nil {
		return nil, nil, err
	}
	var items []list.Item
	for _, p := range page.Segment.BlobPrefixes {
		name := deref(p.Name)
		items = append(items, item{kind: kindFolder, icon: iconFolder, title: strings.TrimPrefix(name, prefix), desc: "folder", account: account, container: containerName, prefix: name})
	}
	for _, b := range page.Segment.BlobItems {
		it := item{kind: kindBlob, icon: iconBlob, title: strings.TrimPrefix(deref(b.Name), prefix), account: account, container: containerName, prefix: deref(b.Name)}
		if b.Properties != nil {
			it.right = humanSize(deref(b.Properties.ContentLength))
			if b.Properties.LastModified != nil {
				it.desc = "modified " + b.Properties.LastModified.Format("2006-01-02 15:04")
			}
		}
		items = append(items, it)
	}
	return items, nextMarker(page.NextMarker), nil
}

func (az *azure) countChildren(ctx context.Context, account, containerName, prefix string) string {
	client, err := az.blobClient(account)
	if err != nil {
		return "–"
	}
	page, err := client.ServiceClient().NewContainerClient(containerName).NewListBlobsHierarchyPager("/", &container.ListBlobsHierarchyOptions{Prefix: &prefix}).NextPage(ctx)
	if err != nil {
		return "–"
	}
	folders, files := len(page.Segment.BlobPrefixes), len(page.Segment.BlobItems)
	if nextMarker(page.NextMarker) != nil {
		return fmt.Sprintf("%d+ items", folders+files)
	}
	if folders+files == 0 {
		return "empty"
	}
	return fmt.Sprintf("%d folders · %d files", folders, files)
}

func localPath(containerName, blobName string) (string, error) {
	name := filepath.FromSlash(blobName)
	if name != "" && !filepath.IsLocal(name) {
		return "", fmt.Errorf("unsafe blob name %q", blobName)
	}
	return filepath.Join(containerName, name), nil
}

type dlFile struct {
	name string
	size int64
}

func (az *azure) planDownload(ctx context.Context, account, containerName, prefix string, single bool) ([]dlFile, error) {
	client, err := az.blobClient(account)
	if err != nil {
		return nil, err
	}
	if single {
		p, err := client.ServiceClient().NewContainerClient(containerName).NewBlobClient(prefix).GetProperties(ctx, nil)
		if err != nil {
			return nil, err
		}
		return []dlFile{{name: prefix, size: deref(p.ContentLength)}}, nil
	}
	var files []dlFile
	pager := client.NewListBlobsFlatPager(containerName, &azblob.ListBlobsFlatOptions{Prefix: &prefix})
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, b := range page.Segment.BlobItems {
			if name := deref(b.Name); !strings.HasSuffix(name, "/") {
				var size int64
				if b.Properties != nil {
					size = deref(b.Properties.ContentLength)
				}
				files = append(files, dlFile{name: name, size: size})
			}
		}
	}
	return files, nil
}

func (az *azure) downloadFiles(ctx context.Context, account, containerName string, files []dlFile, progress func(done int, bytes int64)) error {
	client, err := az.blobClient(account)
	if err != nil {
		return err
	}
	var completed int64
	for i, file := range files {
		path, err := localPath(containerName, file.name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		base := completed
		_, err = client.DownloadFile(ctx, containerName, file.name, f, &blob.DownloadFileOptions{
			Progress: func(n int64) { progress(i, base+n) },
		})
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
			return err
		}
		completed += file.size
		progress(i+1, completed)
	}
	return nil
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

var errorHints = map[string]string{
	"AuthorizationPermissionMismatch": "no data access, needs the 'Storage Blob Data Reader' role",
	"AuthorizationFailure":            "blocked by the storage account's network rules, connect to the VPN or ask for access",
	"AuthorizationFailed":             "your Azure role doesn't allow this action",
	"Forbidden":                       "access denied",
	"ContainerNotFound":               "container no longer exists, press r to refresh",
	"BlobNotFound":                    "blob no longer exists, press r to refresh",
	"ResourceNotFound":                "resource no longer exists, press r to refresh",
}

func shortError(err error) string {
	var re *azcore.ResponseError
	if errors.As(err, &re) {
		if re.StatusCode == 403 && re.RawResponse != nil && strings.HasSuffix(re.RawResponse.Request.URL.Host, ".vault.azure.net") {
			return fmt.Sprintf("no secret access, needs the 'Key Vault Secrets User' role, an access policy, or network access (%d %s)", re.StatusCode, re.ErrorCode)
		}
		if hint, ok := errorHints[re.ErrorCode]; ok {
			return fmt.Sprintf("%s (%d %s)", hint, re.StatusCode, re.ErrorCode)
		}
		return fmt.Sprintf("%d %s", re.StatusCode, re.ErrorCode)
	}
	var sbErr *azservicebus.Error
	if errors.As(err, &sbErr) && sbErr.Code == azservicebus.CodeUnauthorizedAccess {
		return "no message access, needs the 'Azure Service Bus Data Receiver' role"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out, the resource may only be reachable through a private network or VPN"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return fmt.Sprintf("can't resolve %s, private endpoint? connect to the VPN", dnsErr.Name)
	}
	var authErr *azidentity.AuthenticationFailedError
	if errors.As(err, &authErr) || strings.Contains(err.Error(), "DefaultAzureCredential") {
		return "not logged in to Azure, run 'az login' and restart"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "network timeout, check your connection or VPN"
	}
	msg, _, _ := strings.Cut(err.Error(), "\n")
	return msg
}
