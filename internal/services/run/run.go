package run

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"

	runapi "google.golang.org/api/run/v2"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

type Provider struct {
	factory *auth.ClientFactory
}

func New(factory *auth.ClientFactory) *Provider {
	return &Provider{factory: factory}
}

func (p *Provider) ID() string        { return "run" }
func (p *Provider) Name() string      { return "Cloud Run" }
func (p *Provider) Aliases() []string { return []string{"cloudrun", "cr", "services"} }

func (p *Provider) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "SERVICE", MinWidth: 16, Weight: 3},
		{Title: "REGION", MinWidth: 13, Weight: 2},
		{Title: "REVISION", MinWidth: 16, Weight: 2},
		{Title: "URL", MinWidth: 24, Weight: 4},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
}

func (p *Provider) client(ctx context.Context, scope auth.Scope) (*runapi.Service, error) {
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	return runapi.NewService(ctx, opts...)
}

func (p *Provider) List(ctx context.Context, scope auth.Scope, _ string) ([]resource.Item, error) {
	if scope.Project == "" {
		return nil, fmt.Errorf("no active GCP project; press `p` to select a project")
	}
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}

	parent := fmt.Sprintf("projects/%s/locations/-", scope.Project)
	var items []resource.Item
	err = svc.Projects.Locations.Services.List(parent).Pages(ctx, func(resp *runapi.GoogleCloudRunV2ListServicesResponse) error {
		for _, s := range resp.Services {
			items = append(items, serviceToItem(scope, s))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].Location < items[j].Location
	})
	return items, nil
}

func (p *Provider) Describe(ctx context.Context, scope auth.Scope, item resource.Item) (any, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		if item.Raw != nil {
			return item.Raw, nil
		}
		return nil, err
	}
	return svc.Projects.Locations.Services.Get(item.ID).Context(ctx).Do()
}

func (p *Provider) Actions(_ auth.Scope, item resource.Item) []resource.Action {
	var actions []resource.Action
	if uri := item.Meta["uri"]; uri != "" {
		actions = append(actions, resource.Action{
			Key:   "o",
			Label: "Open URL in browser",
			Kind:  resource.ActionRead,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "run", "services", "describe", it.Name, "--region=" + it.Location, "--project=" + sc.Project, "--format=value(status.url)"}
			},
			Run: func(_ context.Context, _ auth.Scope, it resource.Item) (resource.ActionResult, error) {
				if err := openBrowser(it.Meta["uri"]); err != nil {
					return resource.ActionResult{Clipboard: it.Meta["uri"], Message: "Copied URL (browser open failed)"}, nil
				}
				return resource.ActionResult{Message: "Opened " + it.Meta["uri"]}, nil
			},
		})
	}

	actions = append(actions, resource.Action{
		Key:   "D",
		Label: "Delete service",
		Kind:  resource.ActionDestructive,
		GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
			return []string{"gcloud", "run", "services", "delete", it.Name, "--region=" + it.Location, "--project=" + sc.Project}
		},
		Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
			svc, err := p.client(ctx, sc)
			if err != nil {
				return resource.ActionResult{}, err
			}
			if _, err := svc.Projects.Locations.Services.Delete(it.ID).Context(ctx).Do(); err != nil {
				return resource.ActionResult{}, err
			}
			return resource.ActionResult{Message: "Deleting Cloud Run service " + it.Name, Refresh: true}, nil
		},
	})
	return actions
}

func serviceToItem(scope auth.Scope, s *runapi.GoogleCloudRunV2Service) resource.Item {
	name := resource.ShortName(s.Name)
	region := parseLocation(s.Name)
	rev := resource.ShortName(s.LatestReadyRevision)
	if rev == "" {
		rev = "-"
	}
	uri := s.Uri
	if uri == "" {
		uri = "-"
	}

	status, tone := "READY", resource.ToneOK
	if s.Reconciling {
		status, tone = "DEPLOYING", resource.ToneWarn
	} else if s.TerminalCondition != nil && s.TerminalCondition.State != "CONDITION_SUCCEEDED" {
		status = strings.TrimPrefix(s.TerminalCondition.State, "CONDITION_")
		if status == "" {
			status = "DEGRADED"
		}
		tone = resource.ToneErr
	}

	trafficParts := make([]string, 0, len(s.TrafficStatuses))
	for _, t := range s.TrafficStatuses {
		r := resource.ShortName(t.Revision)
		if r == "" {
			r = "latest"
		}
		trafficParts = append(trafficParts, fmt.Sprintf("%d%% %s", t.Percent, r))
	}
	traffic := "-"
	if len(trafficParts) > 0 {
		traffic = strings.Join(trafficParts, ", ")
	}

	ingress := strings.TrimPrefix(s.Ingress, "INGRESS_TRAFFIC_")
	if ingress == "" {
		ingress = "-"
	}

	return resource.Item{
		ID:         s.Name,
		Name:       name,
		Location:   region,
		Status:     status,
		StatusTone: tone,
		Columns:    []string{name, region, rev, uri, status},
		Summary: []resource.Field{
			{Key: "Region", Value: region},
			{Key: "URL", Value: uri},
			{Key: "Ready Rev", Value: rev},
			{Key: "Traffic", Value: traffic},
			{Key: "Ingress", Value: ingress},
			{Key: "Updated", Value: trimTime(s.UpdateTime)},
			{Key: "Modifier", Value: nonEmpty(s.LastModifier, "-")},
		},
		CopyFields: extractRunCopyFields(s),
		LogFilter:  fmt.Sprintf(`resource.type="cloud_run_revision" AND resource.labels.service_name="%s" AND resource.labels.location="%s"`, name, region),
		GcloudCmd:  []string{"gcloud", "run", "services", "describe", name, "--region=" + region, "--project=" + scope.Project},
		Raw:        s,
		Meta:       map[string]string{"uri": s.Uri},
	}
}

func extractRunCopyFields(s *runapi.GoogleCloudRunV2Service) []resource.Field {
	var fields []resource.Field
	if s.Template != nil {
		multi := len(s.Template.Containers) > 1
		for _, c := range s.Template.Containers {
			prefix := ""
			if multi && c.Name != "" {
				prefix = c.Name + ":"
			}
			if c.Image != "" {
				fields = append(fields, resource.Field{Key: prefix + "image", Value: c.Image})
			}
			for _, e := range c.Env {
				if e.Name == "" {
					continue
				}
				if e.ValueSource != nil && e.ValueSource.SecretKeyRef != nil {
					ref := e.ValueSource.SecretKeyRef
					ver := ref.Version
					if ver == "" {
						ver = "latest"
					}
					fields = append(fields, resource.Field{
						Key:   fmt.Sprintf("%senv:%s (secret)", prefix, e.Name),
						Value: fmt.Sprintf("secret:%s:%s", ref.Secret, ver),
					})
					continue
				}
				fields = append(fields, resource.Field{
					Key:       fmt.Sprintf("%senv:%s", prefix, e.Name),
					Value:     e.Value,
					Sensitive: resource.IsSensitiveKey(e.Name),
				})
			}
		}
		if s.Template.ServiceAccount != "" {
			fields = append(fields, resource.Field{Key: "Service Acct", Value: s.Template.ServiceAccount})
		}
	}
	if len(s.Labels) > 0 {
		keys := make([]string, 0, len(s.Labels))
		for k := range s.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fields = append(fields, resource.Field{Key: "label:" + k, Value: s.Labels[k]})
		}
	}
	return fields
}

func parseLocation(fullName string) string {
	parts := strings.Split(fullName, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "locations" {
			return parts[i+1]
		}
	}
	return "-"
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

func trimTime(ts string) string {
	if len(ts) >= 19 {
		return strings.ReplaceAll(ts[:19], "T", " ")
	}
	return nonEmpty(ts, "-")
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
