package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"golang.org/x/sync/errgroup"
)

const (
	previewLimit    = 256 << 10
	countLimit      = 100
	downloadWorkers = 8
)

func (az *azure) blobClient(account string) (*azblob.Client, error) {
	return cached(&az.mu, az.clients, account, func() (*azblob.Client, error) {
		opts := &azblob.ClientOptions{ClientOptions: azcore.ClientOptions{Retry: policy.RetryOptions{MaxRetries: 1}}}
		return azblob.NewClient(fmt.Sprintf("https://%s.blob.core.windows.net/", account), az.cred, opts)
	})
}

func blobURL(b blobRef) string {
	return (&url.URL{Scheme: "https", Host: b.account + ".blob.core.windows.net", Path: "/" + b.container + "/" + b.path}).String()
}

func containerPortalURL(accountID string, b blobRef) string {
	return "https://portal.azure.com/#view/Microsoft_Azure_Storage/ContainerMenuBlade/~/overview/storageAccountId/" + url.PathEscape(accountID) +
		"/path/" + url.PathEscape(b.container) + "/etag/" + url.PathEscape(b.etag) + "/defaultId//publicAccessVal/" + b.access
}

type preview struct {
	data        []byte
	total       int64
	contentType string
}

func (az *azure) preview(ctx context.Context, b blobRef) (preview, error) {
	client, err := az.blobClient(b.account)
	if err != nil {
		return preview{}, err
	}
	resp, err := client.ServiceClient().NewContainerClient(b.container).NewBlobClient(b.path).DownloadStream(ctx, &blob.DownloadStreamOptions{Range: blob.HTTPRange{Count: previewLimit}})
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

func (az *azure) blobProperties(ctx context.Context, b blobRef) (string, error) {
	client, err := az.blobClient(b.account)
	if err != nil {
		return "", err
	}
	p, err := client.ServiceClient().NewContainerClient(b.container).NewBlobClient(b.path).GetProperties(ctx, nil)
	if err != nil {
		return "", err
	}
	size := deref(p.ContentLength)
	rows := [][2]string{
		{"name", b.path},
		{"container", b.container},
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
	var sb strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&sb, "%-17s %s\n", r[0]+":", r[1])
	}
	sb.WriteString("metadata:")
	if len(p.Metadata) == 0 {
		sb.WriteString(" {}\n")
	} else {
		sb.WriteString("\n")
		for _, k := range slices.Sorted(maps.Keys(p.Metadata)) {
			fmt.Fprintf(&sb, "  %s: %s\n", k, deref(p.Metadata[k]))
		}
	}
	return sb.String(), nil
}

func nextMarker(marker *string) *string {
	if deref(marker) == "" {
		return nil
	}
	return marker
}

func (az *azure) page(ctx context.Context, at blobRef, marker *string) ([]item, *string, error) {
	client, err := az.blobClient(at.account)
	if err != nil {
		return nil, nil, err
	}
	if at.container == "" {
		return az.containerPage(ctx, client, at.account, marker)
	}
	page, err := client.ServiceClient().NewContainerClient(at.container).NewListBlobsHierarchyPager("/", &container.ListBlobsHierarchyOptions{Prefix: &at.path, Marker: marker}).NextPage(ctx)
	if err != nil {
		return nil, nil, err
	}
	var items []item
	for _, p := range page.Segment.BlobPrefixes {
		ref := at
		ref.path = deref(p.Name)
		items = append(items, item{kind: kindFolder, icon: iconFolder, title: strings.TrimPrefix(ref.path, at.path), desc: "folder", blob: ref})
	}
	for _, b := range page.Segment.BlobItems {
		ref := at
		ref.path = deref(b.Name)
		it := item{kind: kindBlob, icon: iconBlob, title: strings.TrimPrefix(ref.path, at.path), blob: ref}
		if b.Properties != nil {
			it.right = humanSize(deref(b.Properties.ContentLength))
			if b.Properties.LastModified != nil {
				it.desc = "modified " + b.Properties.LastModified.Format(timeLayout)
			}
		}
		items = append(items, it)
	}
	return items, nextMarker(page.NextMarker), nil
}

func (az *azure) containerPage(ctx context.Context, client *azblob.Client, account string, marker *string) ([]item, *string, error) {
	page, err := client.NewListContainersPager(&azblob.ListContainersOptions{Marker: marker}).NextPage(ctx)
	if err != nil {
		return nil, nil, err
	}
	var items []item
	for _, c := range page.ContainerItems {
		ref := blobRef{account: account, container: deref(c.Name), access: "None"}
		desc := "container"
		if c.Properties != nil {
			ref.etag = string(deref(c.Properties.ETag))
			if a := string(deref(c.Properties.PublicAccess)); a != "" {
				ref.access = strings.ToUpper(a[:1]) + a[1:]
			}
			if c.Properties.LastModified != nil {
				desc = "modified " + c.Properties.LastModified.Format(timeLayout)
			}
		}
		items = append(items, item{kind: kindContainer, icon: iconContainer, title: ref.container, desc: desc, blob: ref})
	}
	return items, nextMarker(page.NextMarker), nil
}

func (az *azure) blobPages(accountID string, at blobRef) pageFunc {
	var marker *string
	return func(ctx context.Context) ([]item, bool, error) {
		items, next, err := az.page(ctx, at, marker)
		if err != nil {
			return nil, false, err
		}
		for i := range items {
			items[i].id = accountID
		}
		marker = next
		return items, next != nil, nil
	}
}

func (az *azure) countChildren(ctx context.Context, b blobRef) string {
	client, err := az.blobClient(b.account)
	if err != nil {
		return "–"
	}
	page, err := client.ServiceClient().NewContainerClient(b.container).NewListBlobsHierarchyPager("/", &container.ListBlobsHierarchyOptions{Prefix: &b.path, MaxResults: to.Ptr[int32](countLimit)}).NextPage(ctx)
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

func (az *azure) planDownload(ctx context.Context, b blobRef, single bool) ([]dlFile, error) {
	client, err := az.blobClient(b.account)
	if err != nil {
		return nil, err
	}
	if single {
		p, err := client.ServiceClient().NewContainerClient(b.container).NewBlobClient(b.path).GetProperties(ctx, nil)
		if err != nil {
			return nil, err
		}
		return []dlFile{{name: b.path, size: deref(p.ContentLength)}}, nil
	}
	var files []dlFile
	pager := client.NewListBlobsFlatPager(b.container, &azblob.ListBlobsFlatOptions{Prefix: &b.path})
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, bi := range page.Segment.BlobItems {
			if name := deref(bi.Name); !strings.HasSuffix(name, "/") {
				var size int64
				if bi.Properties != nil {
					size = deref(bi.Properties.ContentLength)
				}
				files = append(files, dlFile{name: name, size: size})
			}
		}
	}
	return files, nil
}

func (az *azure) downloadFiles(ctx context.Context, b blobRef, files []dlFile, progress func(done int, bytes int64)) error {
	client, err := az.blobClient(b.account)
	if err != nil {
		return err
	}
	var done, total atomic.Int64
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(downloadWorkers)
	for _, file := range files {
		g.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var got atomic.Int64
			err := downloadFile(ctx, client, b.container, file.name, func(n int64) {
				progress(int(done.Load()), total.Add(n-got.Swap(n)))
			})
			if err != nil {
				return err
			}
			progress(int(done.Add(1)), total.Add(file.size-got.Load()))
			return nil
		})
	}
	return g.Wait()
}

func downloadFile(ctx context.Context, client *azblob.Client, containerName, name string, progress func(int64)) error {
	path, err := localPath(containerName, name)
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
	_, err = client.DownloadFile(ctx, containerName, name, f, &blob.DownloadFileOptions{Progress: progress})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}
