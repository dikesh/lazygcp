package storage

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	storageapi "google.golang.org/api/storage/v1"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

const maxPreviewBytes = 64 * 1024

type Provider struct {
	factory *auth.ClientFactory
}

func New(factory *auth.ClientFactory) *Provider {
	return &Provider{factory: factory}
}

func (p *Provider) ID() string        { return "gcs" }
func (p *Provider) Name() string      { return "Cloud Storage" }
func (p *Provider) Aliases() []string { return []string{"storage", "buckets", "gs"} }

func (p *Provider) Columns(path string) []resource.Column {
	if path == "" {
		return []resource.Column{
			{Title: "BUCKET", MinWidth: 20, Weight: 4},
			{Title: "LOCATION", MinWidth: 12, Weight: 2},
			{Title: "CLASS", MinWidth: 12, Weight: 2},
			{Title: "CREATED", MinWidth: 16, Weight: 2},
			{Title: "ACCESS", MinWidth: 10, Weight: 1},
		}
	}
	return []resource.Column{
		{Title: "OBJECT / PREFIX", MinWidth: 24, Weight: 5},
		{Title: "TYPE", MinWidth: 14, Weight: 2},
		{Title: "SIZE", MinWidth: 10, Weight: 1},
		{Title: "UPDATED", MinWidth: 18, Weight: 2},
	}
}

func (p *Provider) client(ctx context.Context, scope auth.Scope) (*storageapi.Service, error) {
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	return storageapi.NewService(ctx, opts...)
}

func (p *Provider) List(ctx context.Context, scope auth.Scope, path string) ([]resource.Item, error) {
	if scope.Project == "" {
		return nil, fmt.Errorf("no active GCP project; press `p` to select a project")
	}
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}

	if path == "" {
		return p.listBuckets(ctx, svc, scope)
	}
	bucket, prefix := splitPath(path)
	return p.listObjects(ctx, svc, scope, bucket, prefix)
}

func (p *Provider) listBuckets(ctx context.Context, svc *storageapi.Service, scope auth.Scope) ([]resource.Item, error) {
	var items []resource.Item
	err := svc.Buckets.List(scope.Project).Pages(ctx, func(resp *storageapi.Buckets) error {
		for _, b := range resp.Items {
			access := "fine"
			tone := resource.ToneWarn
			if b.IamConfiguration != nil && b.IamConfiguration.UniformBucketLevelAccess != nil && b.IamConfiguration.UniformBucketLevelAccess.Enabled {
				access = "uniform"
				tone = resource.ToneOK
			}
			uri := "gs://" + b.Name
			items = append(items, resource.Item{
				ID:          b.Name,
				Name:        b.Name,
				Location:    b.Location,
				Status:      access,
				StatusTone:  tone,
				Columns:     []string{b.Name, b.Location, b.StorageClass, trimDate(b.TimeCreated), access},
				IsContainer: true,
				NextPath:    b.Name + "/",
				Summary: []resource.Field{
					{Key: "URI", Value: uri},
					{Key: "Location", Value: fmt.Sprintf("%s (%s)", b.Location, strings.ToLower(b.LocationType))},
					{Key: "Class", Value: b.StorageClass},
					{Key: "Access", Value: access},
					{Key: "Created", Value: trimTime(b.TimeCreated)},
				},
				LogFilter: fmt.Sprintf(`resource.type="gcs_bucket" AND resource.labels.bucket_name="%s"`, b.Name),
				GcloudCmd: []string{"gcloud", "storage", "ls", uri},
				Raw:       b,
				Meta:      map[string]string{"uri": uri, "kind": "bucket", "bucket": b.Name},
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (p *Provider) listObjects(ctx context.Context, svc *storageapi.Service, _ auth.Scope, bucket, prefix string) ([]resource.Item, error) {
	var folders, files []resource.Item
	req := svc.Objects.List(bucket).Delimiter("/").Prefix(prefix).MaxResults(500)
	err := req.Pages(ctx, func(resp *storageapi.Objects) error {
		for _, pref := range resp.Prefixes {
			display := strings.TrimPrefix(pref, prefix)
			uri := "gs://" + bucket + "/" + pref
			folders = append(folders, resource.Item{
				ID:          uri,
				Name:        display,
				Location:    bucket,
				Status:      "DIR",
				StatusTone:  resource.ToneMuted,
				Columns:     []string{display, "prefix/", "-", "-"},
				IsContainer: true,
				NextPath:    bucket + "/" + pref,
				Summary: []resource.Field{
					{Key: "URI", Value: uri},
					{Key: "Bucket", Value: bucket},
					{Key: "Prefix", Value: pref},
				},
				GcloudCmd: []string{"gcloud", "storage", "ls", uri},
				Meta:      map[string]string{"uri": uri, "kind": "prefix", "bucket": bucket, "prefix": pref},
			})
		}
		for _, obj := range resp.Items {
			if obj.Name == prefix {
				continue
			}
			display := strings.TrimPrefix(obj.Name, prefix)
			uri := "gs://" + bucket + "/" + obj.Name
			ct := obj.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			files = append(files, resource.Item{
				ID:         uri,
				Name:       display,
				Location:   bucket,
				Status:     formatBytes(obj.Size),
				StatusTone: resource.ToneOK,
				Columns:    []string{display, shortContentType(ct), formatBytes(obj.Size), trimTime(obj.Updated)},
				Summary: []resource.Field{
					{Key: "URI", Value: uri},
					{Key: "Size", Value: formatBytes(obj.Size)},
					{Key: "Type", Value: ct},
					{Key: "Class", Value: obj.StorageClass},
					{Key: "Updated", Value: trimTime(obj.Updated)},
					{Key: "MD5", Value: obj.Md5Hash},
				},
				GcloudCmd: []string{"gcloud", "storage", "cat", uri},
				Raw:       obj,
				Meta:      map[string]string{"uri": uri, "kind": "object", "bucket": bucket, "object": obj.Name},
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].Name < folders[j].Name })
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return append(folders, files...), nil
}

func (p *Provider) Describe(ctx context.Context, scope auth.Scope, item resource.Item) (any, error) {
	if item.Meta["kind"] != "object" {
		if item.Raw != nil {
			return item.Raw, nil
		}
		return item.Summary, nil
	}
	svc, err := p.client(ctx, scope)
	if err != nil {
		return item.Raw, nil
	}
	bucket := item.Meta["bucket"]
	objName := item.Meta["object"]

	out := map[string]any{"metadata": item.Raw}
	if obj, ok := item.Raw.(*storageapi.Object); ok && obj.Size <= maxPreviewBytes {
		resp, err := svc.Objects.Get(bucket, objName).Context(ctx).Download()
		if err == nil {
			defer resp.Body.Close()
			data, _ := io.ReadAll(io.LimitReader(resp.Body, maxPreviewBytes))
			if utf8.Valid(data) {
				out["preview"] = string(data)
			} else {
				out["preview"] = fmt.Sprintf("<binary content, %d bytes>", len(data))
			}
		}
	}
	return out, nil
}

func (p *Provider) Actions(_ auth.Scope, item resource.Item) []resource.Action {
	uri := item.Meta["uri"]
	actions := []resource.Action{
		{
			Key:   "c",
			Label: "Copy gs:// URI",
			Kind:  resource.ActionRead,
			GcloudCmd: func(_ auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "storage", "ls", it.Meta["uri"]}
			},
			Run: func(_ context.Context, _ auth.Scope, _ resource.Item) (resource.ActionResult, error) {
				return resource.ActionResult{Clipboard: uri, Message: "Copied " + uri}, nil
			},
		},
	}

	if item.Meta["kind"] == "object" {
		actions = append(actions, resource.Action{
			Key:   "D",
			Label: "Delete object",
			Kind:  resource.ActionDestructive,
			GcloudCmd: func(_ auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "storage", "rm", it.Meta["uri"]}
			},
			Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
				svc, err := p.client(ctx, sc)
				if err != nil {
					return resource.ActionResult{}, err
				}
				if err := svc.Objects.Delete(it.Meta["bucket"], it.Meta["object"]).Context(ctx).Do(); err != nil {
					return resource.ActionResult{}, err
				}
				return resource.ActionResult{Message: "Deleted " + it.Name, Refresh: true}, nil
			},
		})
	}
	return actions
}

// ParentPath steps up one prefix level within a GCS path ("bucket/a/b/" -> "bucket/a/" -> "").
func ParentPath(path string) string {
	trimmed := strings.TrimSuffix(path, "/")
	if trimmed == "" {
		return ""
	}
	idx := strings.LastIndex(trimmed, "/")
	if idx < 0 {
		return ""
	}
	return trimmed[:idx+1]
}

func splitPath(path string) (bucket, prefix string) {
	b, rest, ok := strings.Cut(path, "/")
	if !ok {
		return b, ""
	}
	return b, rest
}

func formatBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func shortContentType(ct string) string {
	ct = strings.TrimPrefix(ct, "application/")
	ct = strings.TrimPrefix(ct, "text/")
	if idx := strings.Index(ct, ";"); idx > 0 {
		ct = ct[:idx]
	}
	return ct
}

func trimDate(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}

func trimTime(ts string) string {
	if len(ts) >= 19 {
		return strings.ReplaceAll(ts[:19], "T", " ")
	}
	return ts
}
