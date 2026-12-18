package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armsubscriptions"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"golang.org/x/sync/errgroup"
)

const (
	maxRetries   = 2
	tokenSkew    = 5 * time.Minute
	vaultScope   = "https://vault.azure.net/.default"
	storageScope = "https://storage.azure.com/.default"
)

type azure struct {
	cred    azcore.TokenCredential
	mu      sync.Mutex
	clients map[string]*azblob.Client
	vaults  map[string]*azsecrets.Client
	certs   map[string]*azcertificates.Client
	keys    map[string]*azkeys.Client
}

func newAzure(cred azcore.TokenCredential) *azure {
	return &azure{
		cred:    &cachedCredential{cred: cred, tokens: map[string]*cachedToken{}},
		clients: map[string]*azblob.Client{},
		vaults:  map[string]*azsecrets.Client{},
		certs:   map[string]*azcertificates.Client{},
		keys:    map[string]*azkeys.Client{},
	}
}

type cachedToken struct {
	mu    sync.Mutex
	token azcore.AccessToken
}

type cachedCredential struct {
	cred   azcore.TokenCredential
	mu     sync.Mutex
	tokens map[string]*cachedToken
}

func (c *cachedCredential) entry(opts policy.TokenRequestOptions) *cachedToken {
	key := fmt.Sprint(opts.TenantID, "|", opts.EnableCAE, "|", strings.Join(opts.Scopes, " "))
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.tokens[key]
	if !ok {
		e = &cachedToken{}
		c.tokens[key] = e
	}
	return e
}

func (c *cachedCredential) GetToken(ctx context.Context, opts policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if opts.Claims != "" {
		return c.cred.GetToken(ctx, opts)
	}
	e := c.entry(opts)
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Until(e.token.ExpiresOn) > tokenSkew {
		return e.token, nil
	}
	t, err := c.cred.GetToken(ctx, opts)
	if err != nil {
		return t, err
	}
	e.token = t
	return t, nil
}

func (az *azure) warmTokens(ctx context.Context, tenants []string) {
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = az.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{storageScope}, EnableCAE: true})
	})
	for _, tenant := range tenants {
		wg.Go(func() {
			_, _ = az.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{vaultScope}, TenantID: tenant, EnableCAE: true})
		})
	}
	wg.Wait()
}

func (az *azure) checkLogin(ctx context.Context) error {
	if _, err := exec.LookPath("az"); err != nil {
		return errors.New("az CLI not found, install it and run 'az login'")
	}
	scope := cloud.AzurePublic.Services[cloud.ResourceManager].Audience + "/.default"
	if _, err := az.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{scope}, EnableCAE: true}); err != nil {
		return errors.New(shortError(err))
	}
	return nil
}

func clientOptions() azcore.ClientOptions {
	return azcore.ClientOptions{Retry: policy.RetryOptions{MaxRetries: maxRetries}}
}

func armOptions() *arm.ClientOptions {
	return &arm.ClientOptions{ClientOptions: clientOptions()}
}

func cached[T any](mu *sync.Mutex, clients map[string]*T, key string, create func() (*T, error)) (*T, error) {
	mu.Lock()
	defer mu.Unlock()
	if client, ok := clients[key]; ok {
		return client, nil
	}
	client, err := create()
	if err != nil {
		return nil, err
	}
	clients[key] = client
	return client, nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

type pageFunc func(context.Context) ([]item, bool, error)

func failed(err error) pageFunc {
	return func(context.Context) ([]item, bool, error) { return nil, false, err }
}

func skipForbidden(f pageFunc) pageFunc {
	return func(ctx context.Context) ([]item, bool, error) {
		items, more, err := f(ctx)
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) && respErr.StatusCode == http.StatusForbidden {
			return nil, false, nil
		}
		return items, more, err
	}
}

func fixed(items ...item) pageFunc {
	return func(context.Context) ([]item, bool, error) { return items, false, nil }
}

func pagesOf[T any](p *runtime.Pager[T], conv func(T) []item) pageFunc {
	return func(ctx context.Context) ([]item, bool, error) {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, false, err
		}
		return conv(page), p.More(), nil
	}
}

func chain(fs ...pageFunc) pageFunc {
	return func(ctx context.Context) ([]item, bool, error) {
		items, more, err := fs[0](ctx)
		if err == nil && !more && len(fs) > 1 {
			fs, more = fs[1:], true
		}
		return items, more, err
	}
}

func parallel(fs ...pageFunc) pageFunc {
	active := fs
	return func(ctx context.Context) ([]item, bool, error) {
		pages := make([][]item, len(active))
		more := make([]bool, len(active))
		g, gctx := errgroup.WithContext(ctx)
		for i, f := range active {
			g.Go(func() error {
				var err error
				pages[i], more[i], err = f(gctx)
				return err
			})
		}
		if err := g.Wait(); err != nil {
			return nil, false, err
		}
		var all []item
		var next []pageFunc
		for i, f := range active {
			all = append(all, pages[i]...)
			if more[i] {
				next = append(next, f)
			}
		}
		active = next
		return all, len(active) > 0, nil
	}
}

func collect(ctx context.Context, next pageFunc) ([]item, error) {
	var all []item
	for {
		items, more, err := next(ctx)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if !more {
			return all, nil
		}
	}
}

func drain(ctx context.Context, next pageFunc) ([]item, error) {
	all, err := collect(ctx, next)
	if err != nil {
		return nil, err
	}
	return sortItems(all), nil
}

func (az *azure) subscriptions(ctx context.Context) ([]item, error) {
	client, err := armsubscriptions.NewClient(az.cred, armOptions())
	if err != nil {
		return nil, err
	}
	return drain(ctx, pagesOf(client.NewListPager(nil), func(page armsubscriptions.ClientListResponse) []item {
		var items []item
		for _, s := range page.Value {
			id := deref(s.SubscriptionID)
			items = append(items, item{kind: kindSubscription, icon: iconSubscription, title: deref(s.DisplayName), desc: id, id: "/subscriptions/" + id, subscription: id, tenant: deref(s.TenantID)})
		}
		return items
	}))
}

func (az *azure) allResources(ctx context.Context) (map[string][]item, error) {
	client, err := armresourcegraph.NewClient(az.cred, armOptions())
	if err != nil {
		return nil, err
	}
	req := armresourcegraph.QueryRequest{
		Query:   to.Ptr("Resources | union (ResourceContainers | where type =~ '" + resourceGroupType + "') | order by id asc | project id, name, type, resourceGroup, location, subscriptionId, tags"),
		Options: &armresourcegraph.QueryRequestOptions{ResultFormat: to.Ptr(armresourcegraph.ResultFormatObjectArray)},
	}
	bySubscription := map[string][]item{}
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
				group:        field("resourceGroup"),
				tags:         tagPairs(r["tags"]),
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

func tagPairs(v any) []string {
	tags, _ := v.(map[string]any)
	pairs := make([]string, 0, len(tags))
	for k, val := range tags {
		pairs = append(pairs, fmt.Sprintf("%s=%v", k, val))
	}
	slices.Sort(pairs)
	return pairs
}

func (az *azure) details(ctx context.Context, id string) (string, error) {
	client, err := armresourcegraph.NewClient(az.cred, armOptions())
	if err != nil {
		return "", err
	}
	resp, err := client.Resources(ctx, armresourcegraph.QueryRequest{
		Query:   to.Ptr(fmt.Sprintf("Resources | union ResourceContainers | where id =~ '%s'", id)),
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

func portalURL(id string) string {
	return "https://portal.azure.com/#resource" + id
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
			if strings.HasPrefix(re.RawResponse.Request.URL.Path, "/keys/") {
				return fmt.Sprintf("no key access, needs the 'Key Vault Reader' role, an access policy, or network access (%d %s)", re.StatusCode, re.ErrorCode)
			}
			return fmt.Sprintf("no secret access, needs the 'Key Vault Secrets User' role, an access policy, or network access (%d %s)", re.StatusCode, re.ErrorCode)
		}
		if hint, ok := errorHints[re.ErrorCode]; ok {
			return fmt.Sprintf("%s (%d %s)", hint, re.StatusCode, re.ErrorCode)
		}
		return fmt.Sprintf("%d %s", re.StatusCode, re.ErrorCode)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return fmt.Sprintf("can't resolve %s, private endpoint? connect to the VPN", dnsErr.Name)
	}
	var authErr *azidentity.AuthenticationFailedError
	if errors.As(err, &authErr) || strings.Contains(err.Error(), "AzureCLICredential") {
		return "not logged in to Azure, run 'az login' and restart"
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
		return "network timeout, check your connection or VPN"
	}
	msg, _, _ := strings.Cut(err.Error(), "\n")
	return msg
}
