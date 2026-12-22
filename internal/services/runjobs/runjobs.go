package runjobs

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	runv1 "google.golang.org/api/run/v1"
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

func (p *Provider) ID() string        { return "jobs" }
func (p *Provider) Name() string      { return "Cloud Run Jobs" }
func (p *Provider) Aliases() []string { return []string{"runjobs", "job", "crj"} }

func (p *Provider) ParentPath(_ string) string { return "" }
func (p *Provider) FormatPath(path string) string {
	return "executions: " + resource.ShortName(path)
}

func (p *Provider) Columns(path string) []resource.Column {
	if path != "" {
		return []resource.Column{
			{Title: "EXECUTION", MinWidth: 20, Weight: 4},
			{Title: "TASKS", MinWidth: 10, Weight: 1},
			{Title: "DURATION", MinWidth: 10, Weight: 1},
			{Title: "STARTED", MinWidth: 18, Weight: 2},
			{Title: "STATUS", MinWidth: 11, Weight: 1},
		}
	}
	return []resource.Column{
		{Title: "JOB", MinWidth: 20, Weight: 4},
		{Title: "REGION", MinWidth: 12, Weight: 2},
		{Title: "LAST EXEC", MinWidth: 14, Weight: 2},
		{Title: "RUNS", MinWidth: 6, Weight: 1},
		{Title: "STATUS", MinWidth: 11, Weight: 1},
	}
}

func (p *Provider) client(ctx context.Context, scope auth.Scope) (*runapi.Service, error) {
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	return runapi.NewService(ctx, opts...)
}

func (p *Provider) List(ctx context.Context, scope auth.Scope, path string) ([]resource.Item, error) {
	if scope.Project == "" {
		return nil, fmt.Errorf("no active GCP project; press `p` to select a project")
	}
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}
	if path != "" {
		return p.listExecutions(ctx, svc, scope, path)
	}
	return p.listJobs(ctx, svc, scope)
}

func (p *Provider) listJobs(ctx context.Context, svcV2 *runapi.Service, scope auth.Scope) ([]resource.Item, error) {
	// Cloud Run v2 Jobs.List rejects the `locations/-` wildcard with HTTP 400.
	// Use Cloud Run v1's global multi-region aggregator (`namespaces/{project}/jobs`),
	// matching `gcloud run jobs list`, and fall back to regional v2 if needed.
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}

	var items []resource.Item
	svcV1, v1Err := runv1.NewService(ctx, opts...)
	if v1Err == nil {
		resp, listErr := svcV1.Namespaces.Jobs.List("namespaces/" + scope.Project).Context(ctx).Do()
		if listErr == nil {
			for _, j := range resp.Items {
				items = append(items, v1JobToItem(scope, j))
			}
			sortItems(items)
			return items, nil
		}
		v1Err = listErr
	}

	if scope.Region == "" {
		return nil, v1Err
	}
	parent := fmt.Sprintf("projects/%s/locations/%s", scope.Project, scope.Region)
	err = svcV2.Projects.Locations.Jobs.List(parent).Pages(ctx, func(resp *runapi.GoogleCloudRunV2ListJobsResponse) error {
		for _, j := range resp.Jobs {
			items = append(items, jobToItem(scope, j))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortItems(items)
	return items, nil
}

func sortItems(items []resource.Item) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].Location < items[j].Location
	})
}

func v1JobToItem(scope auth.Scope, j *runv1.Job) resource.Item {
	name := ""
	region := scope.Region
	created := "-"
	modifier := "-"
	if j.Metadata != nil {
		name = j.Metadata.Name
		if loc := j.Metadata.Labels["cloud.googleapis.com/location"]; loc != "" {
			region = loc
		}
		created = trimTime(j.Metadata.CreationTimestamp)
		if mod := j.Metadata.Annotations["run.googleapis.com/lastModifier"]; mod != "" {
			modifier = mod
		}
	}
	if region == "" {
		region = "-"
	}
	fullName := fmt.Sprintf("projects/%s/locations/%s/jobs/%s", scope.Project, region, name)

	lastExecFull := "-"
	lastExecShort := "-"
	lastRunTime := "-"
	runs := "0"
	status, tone := "READY", resource.ToneMuted

	if j.Status != nil {
		runs = strconv.FormatInt(j.Status.ExecutionCount, 10)
		if j.Status.LatestCreatedExecution != nil {
			ref := j.Status.LatestCreatedExecution
			lastExecFull = resource.ShortName(ref.Name)
			lastExecShort = strings.TrimPrefix(lastExecFull, name+"-")
			if lastExecShort == "" {
				lastExecShort = lastExecFull
			}
			lastRunTime = trimTime(ref.CreationTimestamp)
			status, tone = executionRefStatus(ref.CompletionStatus)
		}
	}

	return resource.Item{
		ID:          fullName,
		Name:        name,
		Location:    region,
		Status:      status,
		StatusTone:  tone,
		Columns:     []string{name, region, lastExecShort, runs, status},
		IsContainer: true,
		NextPath:    fullName,
		Summary: []resource.Field{
			{Key: "Region", Value: region},
			{Key: "Last Exec", Value: lastExecFull},
			{Key: "Last Run", Value: lastRunTime},
			{Key: "Executions", Value: runs},
			{Key: "Created", Value: created},
			{Key: "Modifier", Value: modifier},
		},
		LogFilter: fmt.Sprintf(`resource.type="cloud_run_job" AND resource.labels.job_name="%s" AND resource.labels.location="%s"`, name, region),
		GcloudCmd: []string{"gcloud", "run", "jobs", "execute", name, "--region=" + region, "--project=" + scope.Project},
		Raw:       j,
		Meta:      map[string]string{"kind": "job"},
	}
}

func (p *Provider) listExecutions(ctx context.Context, svc *runapi.Service, scope auth.Scope, jobName string) ([]resource.Item, error) {
	var items []resource.Item
	err := svc.Projects.Locations.Jobs.Executions.List(jobName).PageSize(50).Pages(ctx, func(resp *runapi.GoogleCloudRunV2ListExecutionsResponse) error {
		for _, e := range resp.Executions {
			items = append(items, executionToItem(scope, e))
		}
		return nil
	})
	if err != nil {
		return nil, err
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
	if item.Meta["kind"] == "execution" {
		return svc.Projects.Locations.Jobs.Executions.Get(item.ID).Context(ctx).Do()
	}
	return svc.Projects.Locations.Jobs.Get(item.ID).Context(ctx).Do()
}

func (p *Provider) Actions(_ auth.Scope, item resource.Item) []resource.Action {
	if item.Meta["kind"] == "execution" {
		var actions []resource.Action
		if item.Status == "RUNNING" || item.Status == "PENDING" {
			actions = append(actions, resource.Action{
				Key:   "x",
				Label: "Cancel execution",
				Kind:  resource.ActionDestructive,
				GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
					return []string{"gcloud", "run", "jobs", "executions", "cancel", it.Name, "--region=" + it.Location, "--project=" + sc.Project}
				},
				Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
					svc, err := p.client(ctx, sc)
					if err != nil {
						return resource.ActionResult{}, err
					}
					if _, err := svc.Projects.Locations.Jobs.Executions.Cancel(it.ID, &runapi.GoogleCloudRunV2CancelExecutionRequest{}).Context(ctx).Do(); err != nil {
						return resource.ActionResult{}, err
					}
					return resource.ActionResult{Message: "Cancelling execution " + it.Name, Refresh: true}, nil
				},
			})
		}
		actions = append(actions, resource.Action{
			Key:   "D",
			Label: "Delete execution",
			Kind:  resource.ActionDestructive,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "run", "jobs", "executions", "delete", it.Name, "--region=" + it.Location, "--project=" + sc.Project}
			},
			Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
				svc, err := p.client(ctx, sc)
				if err != nil {
					return resource.ActionResult{}, err
				}
				if _, err := svc.Projects.Locations.Jobs.Executions.Delete(it.ID).Context(ctx).Do(); err != nil {
					return resource.ActionResult{}, err
				}
				return resource.ActionResult{Message: "Deleting execution " + it.Name, Refresh: true}, nil
			},
		})
		return actions
	}

	return []resource.Action{
		{
			Key:   "e",
			Label: "Execute job",
			Kind:  resource.ActionMutate,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "run", "jobs", "execute", it.Name, "--region=" + it.Location, "--project=" + sc.Project}
			},
			Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
				svc, err := p.client(ctx, sc)
				if err != nil {
					return resource.ActionResult{}, err
				}
				if _, err := svc.Projects.Locations.Jobs.Run(it.ID, &runapi.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do(); err != nil {
					return resource.ActionResult{}, err
				}
				return resource.ActionResult{Message: "Triggered execution of " + it.Name, Refresh: true}, nil
			},
		},
		{
			Key:   "D",
			Label: "Delete job",
			Kind:  resource.ActionDestructive,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "run", "jobs", "delete", it.Name, "--region=" + it.Location, "--project=" + sc.Project}
			},
			Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
				svc, err := p.client(ctx, sc)
				if err != nil {
					return resource.ActionResult{}, err
				}
				if _, err := svc.Projects.Locations.Jobs.Delete(it.ID).Context(ctx).Do(); err != nil {
					return resource.ActionResult{}, err
				}
				return resource.ActionResult{Message: "Deleting Cloud Run job " + it.Name, Refresh: true}, nil
			},
		},
	}
}

func jobToItem(scope auth.Scope, j *runapi.GoogleCloudRunV2Job) resource.Item {
	name := resource.ShortName(j.Name)
	region := parseLocation(j.Name)

	lastExecFull := "-"
	lastExecShort := "-"
	lastRunTime := "-"
	status, tone := "READY", resource.ToneMuted

	if j.LatestCreatedExecution != nil {
		lastExecFull = resource.ShortName(j.LatestCreatedExecution.Name)
		lastExecShort = strings.TrimPrefix(lastExecFull, name+"-")
		if lastExecShort == "" {
			lastExecShort = lastExecFull
		}
		lastRunTime = trimTime(j.LatestCreatedExecution.CreateTime)
		status, tone = executionRefStatus(j.LatestCreatedExecution.CompletionStatus)
	} else if j.Reconciling {
		status, tone = "UPDATING", resource.ToneWarn
	}

	runs := strconv.FormatInt(j.ExecutionCount, 10)
	return resource.Item{
		ID:          j.Name,
		Name:        name,
		Location:    region,
		Status:      status,
		StatusTone:  tone,
		Columns:     []string{name, region, lastExecShort, runs, status},
		IsContainer: true,
		NextPath:    j.Name,
		Summary: []resource.Field{
			{Key: "Region", Value: region},
			{Key: "Last Exec", Value: lastExecFull},
			{Key: "Last Run", Value: lastRunTime},
			{Key: "Executions", Value: runs},
			{Key: "Updated", Value: trimTime(j.UpdateTime)},
			{Key: "Modifier", Value: nonEmpty(j.LastModifier, "-")},
		},
		LogFilter: fmt.Sprintf(`resource.type="cloud_run_job" AND resource.labels.job_name="%s" AND resource.labels.location="%s"`, name, region),
		GcloudCmd: []string{"gcloud", "run", "jobs", "execute", name, "--region=" + region, "--project=" + scope.Project},
		Raw:       j,
		Meta:      map[string]string{"kind": "job"},
	}
}

func executionToItem(scope auth.Scope, e *runapi.GoogleCloudRunV2Execution) resource.Item {
	name := resource.ShortName(e.Name)
	region := parseLocation(e.Name)
	tasks := fmt.Sprintf("%d/%d", e.SucceededCount, e.TaskCount)
	if e.FailedCount > 0 {
		tasks = fmt.Sprintf("%d/%d (%d fail)", e.SucceededCount, e.TaskCount, e.FailedCount)
	}
	status, tone := executionStatus(e)
	dur := formatDuration(e.StartTime, e.CompletionTime, status == "RUNNING")

	return resource.Item{
		ID:         e.Name,
		Name:       name,
		Location:   region,
		Status:     status,
		StatusTone: tone,
		Columns:    []string{name, tasks, dur, trimTime(firstNonEmpty(e.StartTime, e.CreateTime)), status},
		Summary: []resource.Field{
			{Key: "Job", Value: resource.ShortName(e.Job)},
			{Key: "Region", Value: region},
			{Key: "Tasks", Value: fmt.Sprintf("%d ok / %d fail / %d run (of %d)", e.SucceededCount, e.FailedCount, e.RunningCount, e.TaskCount)},
			{Key: "Duration", Value: dur},
			{Key: "Started", Value: trimTime(e.StartTime)},
			{Key: "Completed", Value: trimTime(e.CompletionTime)},
		},
		LogFilter: fmt.Sprintf(`resource.type="cloud_run_job" AND labels."run.googleapis.com/execution_name"="%s" AND resource.labels.location="%s"`, name, region),
		GcloudCmd: []string{"gcloud", "run", "jobs", "executions", "describe", name, "--region=" + region, "--project=" + scope.Project},
		Raw:       e,
		Meta:      map[string]string{"kind": "execution"},
	}
}

func executionRefStatus(cs string) (string, resource.StatusTone) {
	switch cs {
	case "EXECUTION_SUCCEEDED":
		return "SUCCEEDED", resource.ToneOK
	case "EXECUTION_RUNNING":
		return "RUNNING", resource.ToneWarn
	case "EXECUTION_PENDING":
		return "PENDING", resource.ToneWarn
	case "EXECUTION_FAILED":
		return "FAILED", resource.ToneErr
	case "EXECUTION_CANCELLED":
		return "CANCELLED", resource.ToneMuted
	default:
		return "READY", resource.ToneMuted
	}
}

func executionStatus(e *runapi.GoogleCloudRunV2Execution) (string, resource.StatusTone) {
	if e.CancelledCount > 0 {
		return "CANCELLED", resource.ToneMuted
	}
	if e.FailedCount > 0 {
		return "FAILED", resource.ToneErr
	}
	if e.RunningCount > 0 || (e.CompletionTime == "" && e.StartTime != "") {
		return "RUNNING", resource.ToneWarn
	}
	if e.CompletionTime == "" {
		return "PENDING", resource.ToneWarn
	}
	if e.TaskCount > 0 && e.SucceededCount >= e.TaskCount {
		return "SUCCEEDED", resource.ToneOK
	}
	return "COMPLETED", resource.ToneOK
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
