package cloudbuild

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	cbapi "google.golang.org/api/cloudbuild/v1"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

type Provider struct {
	factory *auth.ClientFactory
}

func New(factory *auth.ClientFactory) *Provider {
	return &Provider{factory: factory}
}

func (p *Provider) ID() string        { return "build" }
func (p *Provider) Name() string      { return "Cloud Build" }
func (p *Provider) Aliases() []string { return []string{"builds", "cb", "cloudbuild"} }

func (p *Provider) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "BUILD ID", MinWidth: 10, Weight: 1},
		{Title: "SOURCE / TARGET", MinWidth: 22, Weight: 4},
		{Title: "LOCATION", MinWidth: 12, Weight: 2},
		{Title: "DURATION", MinWidth: 9, Weight: 1},
		{Title: "CREATED", MinWidth: 18, Weight: 2},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
}

func (p *Provider) client(ctx context.Context, scope auth.Scope) (*cbapi.Service, error) {
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	return cbapi.NewService(ctx, opts...)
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
	resp, err := svc.Projects.Locations.Builds.List(parent).PageSize(60).Context(ctx).Do()
	if err != nil {
		// Fall back to global builds endpoint if wildcard locations/- isn't enabled.
		resp, err = svc.Projects.Builds.List(scope.Project).PageSize(60).Context(ctx).Do()
		if err != nil {
			return nil, err
		}
	}

	items := make([]resource.Item, 0, len(resp.Builds))
	for _, b := range resp.Builds {
		items = append(items, buildToItem(scope, b))
	}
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
	if fullName := item.Meta["resource_name"]; fullName != "" {
		if b, err := svc.Projects.Locations.Builds.Get(fullName).Context(ctx).Do(); err == nil {
			return b, nil
		}
	}
	return svc.Projects.Builds.Get(scope.Project, item.ID).Context(ctx).Do()
}

func (p *Provider) Actions(_ auth.Scope, item resource.Item) []resource.Action {
	var actions []resource.Action
	if logURL := item.Meta["log_url"]; logURL != "" {
		actions = append(actions, resource.Action{
			Key:   "o",
			Label: "Open build in console",
			Kind:  resource.ActionRead,
			Run: func(_ context.Context, _ auth.Scope, it resource.Item) (resource.ActionResult, error) {
				if err := openBrowser(it.Meta["log_url"]); err != nil {
					return resource.ActionResult{Clipboard: it.Meta["log_url"], Message: "Copied build URL (browser open failed)"}, nil
				}
				return resource.ActionResult{Message: "Opened build logs in browser"}, nil
			},
		})
	}

	actions = append(actions, resource.Action{
		Key:   "R",
		Label: "Retry build",
		Kind:  resource.ActionMutate,
		GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
			return buildGcloudCmd("retry", sc, it)
		},
		Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
			svc, err := p.client(ctx, sc)
			if err != nil {
				return resource.ActionResult{}, err
			}
			if fullName := it.Meta["resource_name"]; fullName != "" {
				_, err = svc.Projects.Locations.Builds.Retry(fullName, &cbapi.RetryBuildRequest{}).Context(ctx).Do()
			} else {
				_, err = svc.Projects.Builds.Retry(sc.Project, it.ID, &cbapi.RetryBuildRequest{}).Context(ctx).Do()
			}
			if err != nil {
				return resource.ActionResult{}, err
			}
			return resource.ActionResult{Message: "Retried build " + shortID(it.ID), Refresh: true}, nil
		},
	})

	if isActiveStatus(item.Status) {
		actions = append(actions, resource.Action{
			Key:   "x",
			Label: "Cancel build",
			Kind:  resource.ActionDestructive,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return buildGcloudCmd("cancel", sc, it)
			},
			Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
				svc, err := p.client(ctx, sc)
				if err != nil {
					return resource.ActionResult{}, err
				}
				if fullName := it.Meta["resource_name"]; fullName != "" {
					_, err = svc.Projects.Locations.Builds.Cancel(fullName, &cbapi.CancelBuildRequest{}).Context(ctx).Do()
				} else {
					_, err = svc.Projects.Builds.Cancel(sc.Project, it.ID, &cbapi.CancelBuildRequest{}).Context(ctx).Do()
				}
				if err != nil {
					return resource.ActionResult{}, err
				}
				return resource.ActionResult{Message: "Cancelled build " + shortID(it.ID), Refresh: true}, nil
			},
		})
	}
	return actions
}

func buildToItem(scope auth.Scope, b *cbapi.Build) resource.Item {
	loc := parseLocation(b.Name)
	sid := shortID(b.Id)
	src := summarizeSource(b)
	dur := formatDuration(b.StartTime, b.FinishTime, isActiveStatus(b.Status))
	created := trimTime(b.CreateTime)
	tone := buildTone(b.Status)

	steps := fmt.Sprintf("%d steps", len(b.Steps))
	images := "-"
	if len(b.Images) > 0 {
		images = strings.Join(b.Images, ", ")
	}
	trigger := "-"
	if name := b.Substitutions["TRIGGER_NAME"]; name != "" {
		trigger = name
	} else if b.BuildTriggerId != "" {
		trigger = b.BuildTriggerId
	}

	it := resource.Item{
		ID:         b.Id,
		Name:       sid,
		Location:   loc,
		Status:     b.Status,
		StatusTone: tone,
		Columns:    []string{sid, src, loc, dur, created, b.Status},
		Summary: []resource.Field{
			{Key: "Build ID", Value: b.Id},
			{Key: "Location", Value: loc},
			{Key: "Source", Value: src},
			{Key: "Trigger", Value: trigger},
			{Key: "Duration", Value: dur},
			{Key: "Steps", Value: steps},
			{Key: "Images", Value: images},
			{Key: "Log URL", Value: nonEmpty(b.LogUrl, "-")},
		},
		LogFilter: fmt.Sprintf(`resource.type="build" AND resource.labels.build_id="%s"`, b.Id),
		Raw:       b,
		Meta: map[string]string{
			"resource_name": b.Name,
			"log_url":       b.LogUrl,
		},
	}
	it.GcloudCmd = buildGcloudCmd("describe", scope, it)
	return it
}

func buildGcloudCmd(verb string, sc auth.Scope, it resource.Item) []string {
	args := []string{"gcloud", "builds", verb, it.ID, "--project=" + sc.Project}
	if it.Location != "" && it.Location != "global" && it.Location != "-" {
		args = append(args, "--region="+it.Location)
	}
	return args
}

func summarizeSource(b *cbapi.Build) string {
	if repo := b.Substitutions["REPO_NAME"]; repo != "" {
		if br := b.Substitutions["BRANCH_NAME"]; br != "" {
			return repo + "@" + br
		}
		if tag := b.Substitutions["TAG_NAME"]; tag != "" {
			return repo + ":" + tag
		}
		if sha := b.Substitutions["SHORT_SHA"]; sha != "" {
			return repo + "@" + sha
		}
		return repo
	}
	if trig := b.Substitutions["TRIGGER_NAME"]; trig != "" {
		return trig
	}
	if b.Source != nil {
		if b.Source.RepoSource != nil && b.Source.RepoSource.RepoName != "" {
			ref := firstNonEmpty(b.Source.RepoSource.BranchName, b.Source.RepoSource.TagName, b.Source.RepoSource.CommitSha)
			if ref != "" {
				return b.Source.RepoSource.RepoName + "@" + ref
			}
			return b.Source.RepoSource.RepoName
		}
		if b.Source.GitSource != nil && b.Source.GitSource.Url != "" {
			return resource.ShortName(strings.TrimSuffix(b.Source.GitSource.Url, ".git"))
		}
		if b.Source.StorageSource != nil && b.Source.StorageSource.Bucket != "" {
			return "gs://" + b.Source.StorageSource.Bucket + "/" + resource.ShortName(b.Source.StorageSource.Object)
		}
	}
	if len(b.Images) > 0 {
		return resource.ShortName(b.Images[0])
	}
	if len(b.Tags) > 0 {
		return strings.Join(b.Tags, ", ")
	}
	return "-"
}

func parseLocation(fullName string) string {
	parts := strings.Split(fullName, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "locations" {
			return parts[i+1]
		}
	}
	return "global"
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func isActiveStatus(st string) bool {
	switch strings.ToUpper(st) {
	case "QUEUED", "WORKING", "PENDING":
		return true
	default:
		return false
	}
}

func buildTone(st string) resource.StatusTone {
	switch strings.ToUpper(st) {
	case "SUCCESS":
		return resource.ToneOK
	case "QUEUED", "WORKING", "PENDING":
		return resource.ToneWarn
	case "CANCELLED", "EXPIRED":
		return resource.ToneMuted
	default:
		return resource.ToneErr
	}
}

func formatDuration(startStr, endStr string, active bool) string {
	if startStr == "" {
		return "-"
	}
	start, err := time.Parse(time.RFC3339Nano, startStr)
	if err != nil {
		return "-"
	}
	var end time.Time
	if endStr != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, endStr); err == nil {
			end = parsed
		}
	}
	if end.IsZero() {
		if !active {
			return "-"
		}
		end = time.Now()
	}
	d := end.Sub(start).Truncate(time.Second)
	if d < 0 {
		d = 0
	}
	return d.String()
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
