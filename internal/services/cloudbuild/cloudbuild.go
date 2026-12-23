package cloudbuild

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	cbapi "google.golang.org/api/cloudbuild/v1"
	cbv2 "google.golang.org/api/cloudbuild/v2"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

// defaultBuildRegions is used as a fallback if cloudbuild/v2 Locations.List is unavailable.
var defaultBuildRegions = []string{
	"us-central1", "us-east1", "us-east4", "us-west1", "us-west2",
	"europe-west1", "europe-west2", "europe-west3", "europe-west4",
	"asia-south1", "asia-east1", "asia-northeast1", "asia-southeast1",
	"australia-southeast1",
}

type Provider struct {
	factory *auth.ClientFactory
	locMu   sync.Mutex
	locs    map[string][]string
}

func New(factory *auth.ClientFactory) *Provider {
	return &Provider{
		factory: factory,
		locs:    make(map[string][]string),
	}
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

func (p *Provider) locationsForProject(ctx context.Context, scope auth.Scope) []string {
	p.locMu.Lock()
	cached := p.locs[scope.Project]
	p.locMu.Unlock()

	if len(cached) > 0 {
		return mergeUniqueLocations(cached, scope.Region)
	}

	var discovered []string
	if opts, err := p.factory.Options(ctx, scope); err == nil {
		if svc2, err := cbv2.NewService(ctx, opts...); err == nil {
			parent := "projects/" + scope.Project
			pageToken := ""
			for {
				call := svc2.Projects.Locations.List(parent).PageSize(100).Context(ctx)
				if pageToken != "" {
					call = call.PageToken(pageToken)
				}
				resp, err := call.Do()
				if err != nil {
					discovered = nil
					break
				}
				for _, loc := range resp.Locations {
					if loc.LocationId != "" {
						discovered = append(discovered, loc.LocationId)
					}
				}
				if resp.NextPageToken == "" {
					break
				}
				pageToken = resp.NextPageToken
			}
		}
	}

	if len(discovered) == 0 {
		discovered = defaultBuildRegions
	}
	locs := mergeUniqueLocations(append([]string{"global"}, discovered...), scope.Region)

	p.locMu.Lock()
	p.locs[scope.Project] = locs
	p.locMu.Unlock()
	return locs
}

func mergeUniqueLocations(locs []string, extra string) []string {
	seen := make(map[string]struct{}, len(locs)+2)
	out := make([]string, 0, len(locs)+2)
	add := func(l string) {
		l = strings.TrimSpace(l)
		if l == "" {
			return
		}
		if _, ok := seen[l]; ok {
			return
		}
		seen[l] = struct{}{}
		out = append(out, l)
	}
	add("global")
	add(extra)
	for _, l := range locs {
		add(l)
	}
	return out
}

type locatedBuild struct {
	loc   string
	build *cbapi.Build
}

func (p *Provider) List(ctx context.Context, scope auth.Scope, _ string) ([]resource.Item, error) {
	if scope.Project == "" {
		return nil, fmt.Errorf("no active GCP project; press `p` to select a project")
	}
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}

	// Cloud Build v1 rejects locations/- wildcard, so query global + regional locations concurrently.
	locs := p.locationsForProject(ctx, scope)
	const maxWorkers = 12
	sem := make(chan struct{}, maxWorkers)

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		all      []locatedBuild
		okCount  int
		firstErr error
	)

	for _, loc := range locs {
		wg.Add(1)
		go func(region string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			parent := fmt.Sprintf("projects/%s/locations/%s", scope.Project, region)
			resp, err := svc.Projects.Locations.Builds.List(parent).PageSize(30).Context(ctx).Do()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			okCount++
			for _, b := range resp.Builds {
				all = append(all, locatedBuild{loc: region, build: b})
			}
		}(loc)
	}
	wg.Wait()

	if okCount == 0 && firstErr != nil {
		return nil, firstErr
	}

	merged := mergeAndSortBuilds(all, 60)
	items := make([]resource.Item, 0, len(merged))
	for _, lb := range merged {
		items = append(items, buildToItem(scope, lb.build, lb.loc))
	}
	return items, nil
}

func mergeAndSortBuilds(in []locatedBuild, limit int) []locatedBuild {
	seen := make(map[string]struct{}, len(in))
	dedup := make([]locatedBuild, 0, len(in))
	for _, lb := range in {
		if lb.build == nil || lb.build.Id == "" {
			continue
		}
		if _, ok := seen[lb.build.Id]; ok {
			continue
		}
		seen[lb.build.Id] = struct{}{}
		dedup = append(dedup, lb)
	}
	sort.SliceStable(dedup, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339Nano, dedup[i].build.CreateTime)
		tj, ej := time.Parse(time.RFC3339Nano, dedup[j].build.CreateTime)
		if ei == nil && ej == nil && !ti.Equal(tj) {
			return ti.After(tj)
		}
		return dedup[i].build.CreateTime > dedup[j].build.CreateTime
	})
	if limit > 0 && len(dedup) > limit {
		dedup = dedup[:limit]
	}
	return dedup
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

func buildToItem(scope auth.Scope, b *cbapi.Build, fallbackLoc string) resource.Item {
	loc := parseLocation(b.Name, fallbackLoc)
	sid := shortID(b.Id)
	src := summarizeSource(b)
	dur := formatDuration(b.StartTime, b.FinishTime, isActiveStatus(b.Status))
	created := resource.FormatTimestamp(b.CreateTime)
	tone := buildTone(b.Status)
	resName := b.Name
	if resName == "" && loc != "" && b.Id != "" {
		resName = fmt.Sprintf("projects/%s/locations/%s/builds/%s", scope.Project, loc, b.Id)
	}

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
			"resource_name": resName,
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

func parseLocation(fullName, fallback string) string {
	parts := strings.Split(fullName, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "locations" {
			return parts[i+1]
		}
	}
	if strings.TrimSpace(fallback) != "" {
		return fallback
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
