package demo

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
	"github.com/dikesh/lazygcp/internal/services/certmanager"
	"github.com/dikesh/lazygcp/internal/services/loadbalancing"
	"github.com/dikesh/lazygcp/internal/services/logs"
	"github.com/dikesh/lazygcp/internal/services/storage"
)

// Projects returns sample projects for demo mode.
func Projects() []auth.ProjectInfo {
	return []auth.ProjectInfo{
		{ID: "prod-payments-eu", Name: "Payments Production EU", ConfigName: "prod", Source: "gcloud"},
		{ID: "staging-payments-eu", Name: "Payments Staging EU", ConfigName: "staging", Source: "gcloud"},
		{ID: "dev-sandbox-42", Name: "Developer Sandbox", ConfigName: "default", Source: "gcloud"},
		{ID: "shared-platform-ops", Name: "Platform Observability", Source: "api"},
	}
}

// NewProviders constructs realistic in-memory providers for offline demos and PTY testing.
func NewProviders() ([]resource.Provider, logs.Fetcher) {
	logFetcher := &demoLogFetcher{}
	return []resource.Provider{
		newDemoCompute(),
		newDemoRun(),
		newDemoRunJobs(),
		newDemoCloudBuild(),
		newDemoStorage(),
		newDemoGKE(),
		logs.NewProvider(logFetcher),
		newDemoLoadBalancing(),
		newDemoCertManager(),
	}, logFetcher
}

type demoCompute struct {
	mu       sync.Mutex
	statuses map[string]string
}

func newDemoCompute() *demoCompute {
	return &demoCompute{
		statuses: map[string]string{
			"api-gateway-01": "RUNNING",
			"api-gateway-02": "RUNNING",
			"api-worker-01":  "RUNNING",
			"api-canary-01":  "STAGING",
			"api-batch-old":  "TERMINATED",
		},
	}
}

func (d *demoCompute) ID() string        { return "gce" }
func (d *demoCompute) Name() string      { return "Compute Engine" }
func (d *demoCompute) Aliases() []string { return []string{"compute", "vm", "vms", "instances"} }
func (d *demoCompute) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "NAME", MinWidth: 16, Weight: 3},
		{Title: "ZONE", MinWidth: 14, Weight: 2},
		{Title: "MACHINE", MinWidth: 12, Weight: 2},
		{Title: "INTERNAL IP", MinWidth: 13, Weight: 2},
		{Title: "EXTERNAL IP", MinWidth: 13, Weight: 2},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
}

func (d *demoCompute) List(_ context.Context, scope auth.Scope, _ string) ([]resource.Item, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rows := []struct {
		name, zone, machine, ip, ext, disk, tags string
	}{
		{"api-gateway-01", "us-central1-a", "e2-standard-4", "10.128.0.14", "34.76.12.8", "50 GB pd-ssd", "http, iap-ssh"},
		{"api-gateway-02", "us-central1-b", "e2-standard-4", "10.128.0.15", "34.76.12.9", "50 GB pd-ssd", "http, iap-ssh"},
		{"api-worker-01", "us-central1-a", "n2-standard-8", "10.128.0.21", "-", "200 GB pd-balanced", "worker, iap-ssh"},
		{"api-canary-01", "us-central1-c", "e2-standard-2", "10.128.0.33", "-", "30 GB pd-ssd", "canary, iap-ssh"},
		{"api-batch-old", "us-central1-a", "e2-medium", "10.128.0.40", "-", "20 GB pd-standard", "batch"},
	}
	items := make([]resource.Item, 0, len(rows))
	for _, r := range rows {
		st := d.statuses[r.name]
		tone := resource.ToneOK
		if st == "STAGING" {
			tone = resource.ToneWarn
		} else if st == "TERMINATED" {
			tone = resource.ToneMuted
		}
		sa := fmt.Sprintf("api-sa@%s.iam.gserviceaccount.com", scope.Project)
		items = append(items, resource.Item{
			ID:         r.zone + "/" + r.name,
			Name:       r.name,
			Location:   r.zone,
			Status:     st,
			StatusTone: tone,
			Columns:    []string{r.name, r.zone, r.machine, r.ip, r.ext, st},
			Summary: []resource.Field{
				{Key: "Zone", Value: r.zone},
				{Key: "Machine", Value: r.machine},
				{Key: "Internal IP", Value: r.ip},
				{Key: "External IP", Value: r.ext},
				{Key: "Service Acct", Value: sa},
				{Key: "Boot Disk", Value: r.disk},
				{Key: "Tags", Value: r.tags},
			},
			LogFilter: fmt.Sprintf(`resource.type="gce_instance" AND resource.labels.instance_name="%s"`, r.name),
			GcloudCmd: []string{"gcloud", "compute", "ssh", r.name, "--zone=" + r.zone, "--project=" + scope.Project, "--tunnel-through-iap"},
			Raw: map[string]any{
				"name":        r.name,
				"project":     scope.Project,
				"zone":        r.zone,
				"machineType": r.machine,
				"status":      st,
				"networkInterfaces": []map[string]any{
					{"networkIP": r.ip, "externalIP": r.ext},
				},
				"serviceAccount": sa,
				"bootDisk":       r.disk,
				"tags":           strings.Split(r.tags, ", "),
			},
		})
	}
	return items, nil
}

func (d *demoCompute) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (d *demoCompute) Actions(_ auth.Scope, item resource.Item) []resource.Action {
	actions := []resource.Action{
		{
			Key:   "s",
			Label: "SSH via IAP tunnel (demo)",
			Kind:  resource.ActionExec,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "compute", "ssh", it.Name, "--zone=" + it.Location, "--project=" + sc.Project, "--tunnel-through-iap"}
			},
			ExecCmd: func(sc auth.Scope, it resource.Item) *exec.Cmd {
				return exec.Command("sh", "-c", fmt.Sprintf("printf '[demo] Would run: gcloud compute ssh %s --zone=%s --project=%s --tunnel-through-iap\\nPress Enter to return...'; read _", it.Name, it.Location, sc.Project))
			},
		},
	}
	if item.Status == "RUNNING" {
		actions = append(actions, resource.Action{
			Key:   "x",
			Label: "Stop instance",
			Kind:  resource.ActionDestructive,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "compute", "instances", "stop", it.Name, "--zone=" + it.Location, "--project=" + sc.Project}
			},
			Run: func(_ context.Context, _ auth.Scope, it resource.Item) (resource.ActionResult, error) {
				d.mu.Lock()
				d.statuses[it.Name] = "TERMINATED"
				d.mu.Unlock()
				return resource.ActionResult{Message: "[demo] Stopped " + it.Name, Refresh: true}, nil
			},
		})
	} else {
		actions = append(actions, resource.Action{
			Key:   "S",
			Label: "Start instance",
			Kind:  resource.ActionMutate,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "compute", "instances", "start", it.Name, "--zone=" + it.Location, "--project=" + sc.Project}
			},
			Run: func(_ context.Context, _ auth.Scope, it resource.Item) (resource.ActionResult, error) {
				d.mu.Lock()
				d.statuses[it.Name] = "RUNNING"
				d.mu.Unlock()
				return resource.ActionResult{Message: "[demo] Started " + it.Name, Refresh: true}, nil
			},
		})
	}
	return actions
}

type demoRun struct{}

func newDemoRun() *demoRun           { return &demoRun{} }
func (d *demoRun) ID() string        { return "run" }
func (d *demoRun) Name() string      { return "Cloud Run" }
func (d *demoRun) Aliases() []string { return []string{"cloudrun", "cr", "services"} }
func (d *demoRun) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "SERVICE", MinWidth: 20, Weight: 4},
		{Title: "REGION", MinWidth: 12, Weight: 2},
		{Title: "REV", MinWidth: 11, Weight: 1},
		{Title: "URL", MinWidth: 24, Weight: 4},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
}

func (d *demoRun) List(_ context.Context, scope auth.Scope, _ string) ([]resource.Item, error) {
	rows := []struct {
		name, region, rev, url, status, traffic string
		tone                                    resource.StatusTone
	}{
		{"checkout-api", "europe-west1", "checkout-api-00042-kx9", "https://checkout-api-a8f2.a.run.app", "READY", "100% checkout-api-00042-kx9", resource.ToneOK},
		{"webhook-relay", "europe-west1", "webhook-relay-00019-pq2", "https://webhook-relay-a8f2.a.run.app", "READY", "90% 00019-pq2, 10% 00020-canary", resource.ToneOK},
		{"invoice-pdf", "us-central1", "invoice-pdf-00008-zz1", "https://invoice-pdf-a8f2.a.run.app", "DEPLOYING", "100% invoice-pdf-00007-ab4", resource.ToneWarn},
	}
	items := make([]resource.Item, 0, len(rows))
	for _, r := range rows {
		shortRev := strings.TrimPrefix(r.rev, r.name+"-")
		items = append(items, resource.Item{
			ID:         fmt.Sprintf("projects/%s/locations/%s/services/%s", scope.Project, r.region, r.name),
			Name:       r.name,
			Location:   r.region,
			Status:     r.status,
			StatusTone: r.tone,
			Columns:    []string{r.name, r.region, shortRev, r.url, r.status},
			Summary: []resource.Field{
				{Key: "Region", Value: r.region},
				{Key: "URL", Value: r.url},
				{Key: "Ready Rev", Value: r.rev},
				{Key: "Traffic", Value: r.traffic},
				{Key: "Ingress", Value: "ALL"},
			},
			LogFilter: fmt.Sprintf(`resource.type="cloud_run_revision" AND resource.labels.service_name="%s"`, r.name),
			GcloudCmd: []string{"gcloud", "run", "services", "describe", r.name, "--region=" + r.region, "--project=" + scope.Project},
			Raw: map[string]any{
				"name":                r.name,
				"region":              r.region,
				"latestReadyRevision": r.rev,
				"uri":                 r.url,
				"status":              r.status,
				"traffic":             r.traffic,
				"template": map[string]any{
					"containers": []map[string]any{
						{
							"image": fmt.Sprintf("europe-west1-docker.pkg.dev/%s/apps/%s:v1.4.2", scope.Project, r.name),
							"env": []map[string]any{
								{"name": "NODE_ENV", "value": "production"},
								{"name": "API_BASE_URL", "value": r.url + "/v2"},
								{"name": "DB_HOST", "value": "10.128.4.10"},
							},
						},
					},
				},
			},
			Meta: map[string]string{"uri": r.url},
		})
	}
	return items, nil
}

func (d *demoRun) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (d *demoRun) Actions(_ auth.Scope, _ resource.Item) []resource.Action {
	return nil
}

type demoStorage struct{}

func newDemoStorage() *demoStorage                   { return &demoStorage{} }
func (d *demoStorage) ID() string                    { return "gcs" }
func (d *demoStorage) Name() string                  { return "Cloud Storage" }
func (d *demoStorage) Aliases() []string             { return []string{"storage", "buckets", "gs"} }
func (d *demoStorage) ParentPath(path string) string { return storage.ParentPath(path) }
func (d *demoStorage) FormatPath(path string) string { return "gs://" + path }

func (d *demoStorage) Columns(path string) []resource.Column {
	if path == "" {
		return []resource.Column{
			{Title: "BUCKET", MinWidth: 20, Weight: 4},
			{Title: "LOCATION", MinWidth: 12, Weight: 2},
			{Title: "CLASS", MinWidth: 12, Weight: 2},
			{Title: "CREATED", MinWidth: 14, Weight: 2},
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

func (d *demoStorage) List(_ context.Context, scope auth.Scope, path string) ([]resource.Item, error) {
	if path == "" {
		b1 := scope.Project + "-artifacts"
		b2 := scope.Project + "-tfstate"
		return []resource.Item{
			{
				ID: b1, Name: b1, Location: "EU", Status: "uniform", StatusTone: resource.ToneOK,
				Columns:     []string{b1, "EU", "STANDARD", "2025-04-11", "uniform"},
				IsContainer: true, NextPath: b1 + "/",
				Summary:   []resource.Field{{Key: "URI", Value: "gs://" + b1}, {Key: "Class", Value: "STANDARD"}, {Key: "Access", Value: "uniform"}},
				GcloudCmd: []string{"gcloud", "storage", "ls", "gs://" + b1},
				Raw:       map[string]any{"name": b1, "location": "EU", "storageClass": "STANDARD", "uniformBucketLevelAccess": true},
				Meta:      map[string]string{"uri": "gs://" + b1, "kind": "bucket"},
			},
			{
				ID: b2, Name: b2, Location: "EUROPE-WEST1", Status: "uniform", StatusTone: resource.ToneOK,
				Columns:     []string{b2, "EUROPE-WEST1", "STANDARD", "2024-11-02", "uniform"},
				IsContainer: true, NextPath: b2 + "/",
				Summary:   []resource.Field{{Key: "URI", Value: "gs://" + b2}, {Key: "Class", Value: "STANDARD"}, {Key: "Versioning", Value: "enabled"}},
				GcloudCmd: []string{"gcloud", "storage", "ls", "gs://" + b2},
				Raw:       map[string]any{"name": b2, "location": "EUROPE-WEST1", "storageClass": "STANDARD", "versioning": true},
				Meta:      map[string]string{"uri": "gs://" + b2, "kind": "bucket"},
			},
		}, nil
	}
	if strings.HasSuffix(path, "releases/") {
		uri := "gs://" + path + "v1.4.2-manifest.json"
		return []resource.Item{
			{
				ID: uri, Name: "v1.4.2-manifest.json", Location: path, Status: "1.2 KiB", StatusTone: resource.ToneOK,
				Columns:   []string{"v1.4.2-manifest.json", "json", "1.2 KiB", "2026-12-22 10:15:00"},
				Summary:   []resource.Field{{Key: "URI", Value: uri}, {Key: "Size", Value: "1.2 KiB"}, {Key: "Type", Value: "application/json"}},
				GcloudCmd: []string{"gcloud", "storage", "cat", uri},
				Raw:       map[string]any{"uri": uri, "preview": "{\n  \"version\": \"1.4.2\",\n  \"sha\": \"9f81c2e\"\n}"},
				Meta:      map[string]string{"uri": uri, "kind": "object"},
			},
		}, nil
	}
	relPath := path + "releases/"
	cfgURI := "gs://" + path + "config.yaml"
	return []resource.Item{
		{
			ID: "gs://" + relPath, Name: "releases/", Location: path, Status: "DIR", StatusTone: resource.ToneMuted,
			Columns:     []string{"releases/", "prefix/", "-", "-"},
			IsContainer: true, NextPath: relPath,
			Summary:   []resource.Field{{Key: "URI", Value: "gs://" + relPath}},
			GcloudCmd: []string{"gcloud", "storage", "ls", "gs://" + relPath},
			Meta:      map[string]string{"uri": "gs://" + relPath, "kind": "prefix"},
		},
		{
			ID: cfgURI, Name: "config.yaml", Location: path, Status: "482 B", StatusTone: resource.ToneOK,
			Columns:   []string{"config.yaml", "yaml", "482 B", "2026-12-21 18:40:12"},
			Summary:   []resource.Field{{Key: "URI", Value: cfgURI}, {Key: "Size", Value: "482 B"}, {Key: "Type", Value: "text/yaml"}},
			GcloudCmd: []string{"gcloud", "storage", "cat", cfgURI},
			Raw:       map[string]any{"uri": cfgURI, "preview": "env: production\nreplicas: 4\ntimeout: 30s\n"},
			Meta:      map[string]string{"uri": cfgURI, "kind": "object"},
		},
	}, nil
}

func (d *demoStorage) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (d *demoStorage) Actions(_ auth.Scope, _ resource.Item) []resource.Action {
	return nil
}

type demoRunJobs struct{}

func newDemoRunJobs() *demoRunJobs                { return &demoRunJobs{} }
func (d *demoRunJobs) ID() string                 { return "jobs" }
func (d *demoRunJobs) Name() string               { return "Cloud Run Jobs" }
func (d *demoRunJobs) Aliases() []string          { return []string{"runjobs", "job", "crj"} }
func (d *demoRunJobs) ParentPath(_ string) string { return "" }
func (d *demoRunJobs) FormatPath(path string) string {
	return "executions: " + resource.ShortName(path)
}

func (d *demoRunJobs) Columns(path string) []resource.Column {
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

func (d *demoRunJobs) List(_ context.Context, scope auth.Scope, path string) ([]resource.Item, error) {
	if path != "" {
		jobName := resource.ShortName(path)
		return []resource.Item{
			{
				ID: path + "/executions/" + jobName + "-8f2ab", Name: jobName + "-8f2ab", Location: "asia-south1",
				Status: "RUNNING", StatusTone: resource.ToneWarn,
				Columns: []string{jobName + "-8f2ab", "2/4", "42s", "2026-12-22 14:58:10", "RUNNING"},
				Summary: []resource.Field{
					{Key: "Job", Value: jobName},
					{Key: "Region", Value: "asia-south1"},
					{Key: "Tasks", Value: "2 ok / 0 fail / 2 run (of 4)"},
					{Key: "Duration", Value: "42s"},
				},
				LogFilter: fmt.Sprintf(`resource.type="cloud_run_job" AND labels."run.googleapis.com/execution_name"="%s-8f2ab"`, jobName),
				GcloudCmd: []string{"gcloud", "run", "jobs", "executions", "describe", jobName + "-8f2ab", "--region=asia-south1", "--project=" + scope.Project},
				Raw:       map[string]any{"name": jobName + "-8f2ab", "job": jobName, "status": "RUNNING", "taskCount": 4, "succeededCount": 2},
				Meta:      map[string]string{"kind": "execution"},
			},
			{
				ID: path + "/executions/" + jobName + "-7c10e", Name: jobName + "-7c10e", Location: "asia-south1",
				Status: "SUCCEEDED", StatusTone: resource.ToneOK,
				Columns: []string{jobName + "-7c10e", "4/4", "1m18s", "2026-12-22 06:00:02", "SUCCEEDED"},
				Summary: []resource.Field{
					{Key: "Job", Value: jobName},
					{Key: "Region", Value: "asia-south1"},
					{Key: "Tasks", Value: "4 ok / 0 fail / 0 run (of 4)"},
					{Key: "Duration", Value: "1m18s"},
				},
				LogFilter: fmt.Sprintf(`resource.type="cloud_run_job" AND labels."run.googleapis.com/execution_name"="%s-7c10e"`, jobName),
				GcloudCmd: []string{"gcloud", "run", "jobs", "executions", "describe", jobName + "-7c10e", "--region=asia-south1", "--project=" + scope.Project},
				Raw:       map[string]any{"name": jobName + "-7c10e", "job": jobName, "status": "SUCCEEDED", "taskCount": 4, "succeededCount": 4},
				Meta:      map[string]string{"kind": "execution"},
			},
		}, nil
	}

	j1 := fmt.Sprintf("projects/%s/locations/asia-south1/jobs/nightly-reconcile", scope.Project)
	j2 := fmt.Sprintf("projects/%s/locations/europe-west1/jobs/invoice-backfill", scope.Project)
	return []resource.Item{
		{
			ID: j1, Name: "nightly-reconcile", Location: "asia-south1", Status: "SUCCEEDED", StatusTone: resource.ToneOK,
			Columns:     []string{"nightly-reconcile", "asia-south1", "7c10e", "48", "SUCCEEDED"},
			IsContainer: true, NextPath: j1,
			Summary: []resource.Field{
				{Key: "Region", Value: "asia-south1"},
				{Key: "Last Exec", Value: "nightly-reconcile-7c10e"},
				{Key: "Executions", Value: "48"},
				{Key: "Updated", Value: "2026-12-22 06:00:02"},
			},
			LogFilter: `resource.type="cloud_run_job" AND resource.labels.job_name="nightly-reconcile"`,
			GcloudCmd: []string{"gcloud", "run", "jobs", "execute", "nightly-reconcile", "--region=asia-south1", "--project=" + scope.Project},
			Raw:       map[string]any{"name": "nightly-reconcile", "region": "asia-south1", "executionCount": 48, "status": "SUCCEEDED"},
			Meta:      map[string]string{"kind": "job"},
		},
		{
			ID: j2, Name: "invoice-backfill", Location: "europe-west1", Status: "FAILED", StatusTone: resource.ToneErr,
			Columns:     []string{"invoice-backfill", "europe-west1", "9a01f", "12", "FAILED"},
			IsContainer: true, NextPath: j2,
			Summary: []resource.Field{
				{Key: "Region", Value: "europe-west1"},
				{Key: "Last Exec", Value: "invoice-backfill-9a01f"},
				{Key: "Executions", Value: "12"},
				{Key: "Updated", Value: "2026-12-21 22:14:09"},
			},
			LogFilter: `resource.type="cloud_run_job" AND resource.labels.job_name="invoice-backfill"`,
			GcloudCmd: []string{"gcloud", "run", "jobs", "execute", "invoice-backfill", "--region=europe-west1", "--project=" + scope.Project},
			Raw:       map[string]any{"name": "invoice-backfill", "region": "europe-west1", "executionCount": 12, "status": "FAILED"},
			Meta:      map[string]string{"kind": "job"},
		},
	}, nil
}

func (d *demoRunJobs) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (d *demoRunJobs) Actions(_ auth.Scope, item resource.Item) []resource.Action {
	if item.Meta["kind"] == "execution" {
		return nil
	}
	return []resource.Action{
		{
			Key:   "e",
			Label: "Execute job",
			Kind:  resource.ActionMutate,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "run", "jobs", "execute", it.Name, "--region=" + it.Location, "--project=" + sc.Project}
			},
			Run: func(_ context.Context, _ auth.Scope, it resource.Item) (resource.ActionResult, error) {
				return resource.ActionResult{Message: "[demo] Triggered " + it.Name, Refresh: true}, nil
			},
		},
	}
}

type demoCloudBuild struct{}

func newDemoCloudBuild() *demoCloudBuild    { return &demoCloudBuild{} }
func (d *demoCloudBuild) ID() string        { return "build" }
func (d *demoCloudBuild) Name() string      { return "Cloud Build" }
func (d *demoCloudBuild) Aliases() []string { return []string{"builds", "cb", "cloudbuild"} }
func (d *demoCloudBuild) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "BUILD ID", MinWidth: 10, Weight: 1},
		{Title: "SOURCE / TARGET", MinWidth: 22, Weight: 4},
		{Title: "LOCATION", MinWidth: 12, Weight: 2},
		{Title: "DURATION", MinWidth: 9, Weight: 1},
		{Title: "CREATED", MinWidth: 18, Weight: 2},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
}

func (d *demoCloudBuild) List(_ context.Context, scope auth.Scope, _ string) ([]resource.Item, error) {
	rows := []struct {
		id, src, loc, dur, created, status, trigger string
		tone                                        resource.StatusTone
	}{
		{"a91f4c02-7b21-4d19-8a01-9c22f1000001", "checkout-api@main", "asia-south1", "1m42s", "2026-12-22 14:40:12", "WORKING", "deploy-checkout-prod", resource.ToneWarn},
		{"7d33e811-1c02-4a88-9b12-1e88a2000002", "webhook-relay@main", "global", "2m15s", "2026-12-22 12:15:04", "SUCCESS", "deploy-webhook-prod", resource.ToneOK},
		{"4b09c512-9a14-4f22-b441-5a77c3000003", "invoice-pdf@feat/v2", "global", "54s", "2026-12-22 11:02:49", "FAILURE", "pr-check-invoice", resource.ToneErr},
	}
	items := make([]resource.Item, 0, len(rows))
	for _, r := range rows {
		sid := r.id[:8]
		logURL := fmt.Sprintf("https://console.cloud.google.com/cloud-build/builds;region=%s/%s?project=%s", r.loc, r.id, scope.Project)
		items = append(items, resource.Item{
			ID:         r.id,
			Name:       sid,
			Location:   r.loc,
			Status:     r.status,
			StatusTone: r.tone,
			Columns:    []string{sid, r.src, r.loc, r.dur, r.created, r.status},
			Summary: []resource.Field{
				{Key: "Build ID", Value: r.id},
				{Key: "Location", Value: r.loc},
				{Key: "Source", Value: r.src},
				{Key: "Trigger", Value: r.trigger},
				{Key: "Duration", Value: r.dur},
				{Key: "Steps", Value: "4 steps"},
				{Key: "Log URL", Value: logURL},
			},
			LogFilter: fmt.Sprintf(`resource.type="build" AND resource.labels.build_id="%s"`, r.id),
			GcloudCmd: []string{"gcloud", "builds", "describe", r.id, "--project=" + scope.Project},
			Raw:       map[string]any{"id": r.id, "source": r.src, "location": r.loc, "trigger": r.trigger, "status": r.status, "logUrl": logURL},
			Meta:      map[string]string{"log_url": logURL},
		})
	}
	return items, nil
}

func (d *demoCloudBuild) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (d *demoCloudBuild) Actions(_ auth.Scope, _ resource.Item) []resource.Action {
	return []resource.Action{
		{
			Key:   "R",
			Label: "Retry build",
			Kind:  resource.ActionMutate,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "builds", "retry", it.ID, "--project=" + sc.Project}
			},
			Run: func(_ context.Context, _ auth.Scope, it resource.Item) (resource.ActionResult, error) {
				return resource.ActionResult{Message: "[demo] Retried build " + it.Name, Refresh: true}, nil
			},
		},
	}
}

type demoGKE struct{}

func newDemoGKE() *demoGKE           { return &demoGKE{} }
func (d *demoGKE) ID() string        { return "gke" }
func (d *demoGKE) Name() string      { return "GKE Clusters" }
func (d *demoGKE) Aliases() []string { return []string{"clusters", "k8s", "container"} }
func (d *demoGKE) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "CLUSTER", MinWidth: 16, Weight: 3},
		{Title: "LOCATION", MinWidth: 13, Weight: 2},
		{Title: "VERSION", MinWidth: 14, Weight: 2},
		{Title: "NODES", MinWidth: 7, Weight: 1},
		{Title: "MODE", MinWidth: 10, Weight: 1},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
}

func (d *demoGKE) List(_ context.Context, scope auth.Scope, _ string) ([]resource.Item, error) {
	return []resource.Item{
		{
			ID: "core-eu-01", Name: "core-eu-01", Location: "europe-west1", Status: "RUNNING", StatusTone: resource.ToneOK,
			Columns:   []string{"core-eu-01", "europe-west1", "1.31.4-gke.1100", "12", "Standard", "RUNNING"},
			Summary:   []resource.Field{{Key: "Location", Value: "europe-west1"}, {Key: "Master Ver", Value: "1.31.4-gke.1100"}, {Key: "Mode", Value: "Standard"}, {Key: "Nodes", Value: "12"}},
			LogFilter: `resource.type="k8s_container" AND resource.labels.cluster_name="core-eu-01"`,
			GcloudCmd: []string{"gcloud", "container", "clusters", "get-credentials", "core-eu-01", "--region=europe-west1", "--project=" + scope.Project},
			Raw:       map[string]any{"name": "core-eu-01", "location": "europe-west1", "version": "1.31.4-gke.1100", "nodes": 12, "status": "RUNNING"},
		},
		{
			ID: "jobs-auto", Name: "jobs-auto", Location: "us-central1", Status: "RUNNING", StatusTone: resource.ToneOK,
			Columns:   []string{"jobs-auto", "us-central1", "1.31.4-gke.1100", "auto", "Autopilot", "RUNNING"},
			Summary:   []resource.Field{{Key: "Location", Value: "us-central1"}, {Key: "Master Ver", Value: "1.31.4-gke.1100"}, {Key: "Mode", Value: "Autopilot"}},
			LogFilter: `resource.type="k8s_container" AND resource.labels.cluster_name="jobs-auto"`,
			GcloudCmd: []string{"gcloud", "container", "clusters", "get-credentials", "jobs-auto", "--region=us-central1", "--project=" + scope.Project},
			Raw:       map[string]any{"name": "jobs-auto", "location": "us-central1", "mode": "Autopilot", "status": "RUNNING"},
		},
	}, nil
}

func (d *demoGKE) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (d *demoGKE) Actions(_ auth.Scope, _ resource.Item) []resource.Action {
	return nil
}

type demoLogFetcher struct{}

func (d *demoLogFetcher) FetchPage(_ context.Context, _ auth.Scope, q logs.Query) (logs.Page, error) {
	now := time.Now().UTC()
	mk := func(offset time.Duration, sev, res, msg string, extra map[string]any) logs.Entry {
		ts := now.Add(offset).Format(time.RFC3339)
		raw := map[string]any{
			"timestamp": ts,
			"severity":  sev,
			"resource":  res,
			"message":   msg,
			"filter":    q.Filter,
		}
		for k, v := range extra {
			raw[k] = v
		}
		return logs.Entry{
			Timestamp: ts,
			Severity:  sev,
			Resource:  res,
			Message:   msg,
			InsertID:  fmt.Sprintf("demo-%d", -int(offset.Seconds())),
			Raw:       raw,
		}
	}

	page1 := []logs.Entry{
		mk(-2*time.Second, "INFO", "run:checkout-api", "POST 201 41ms /v2/charges order=ord_7742", map[string]any{
			"httpRequest": map[string]any{"requestMethod": "POST", "status": 201, "latency": "0.041s", "requestUrl": "/v2/charges"},
			"jsonPayload": map[string]any{"order_id": "ord_7742", "amount_cents": 4900},
		}),
		mk(-9*time.Second, "ERROR", "gke:core-eu-01", "redis pool exhausted (active=64/64); backing off 250ms", map[string]any{
			"jsonPayload": map[string]any{"error": "pool_exhausted", "active": 64, "max": 64},
		}),
		mk(-18*time.Second, "WARNING", "run:webhook-relay", "downstream timeout retry 1/3 for merchant_id=m_8842", map[string]any{
			"jsonPayload": map[string]any{"merchant_id": "m_8842", "attempt": 1},
		}),
		mk(-32*time.Second, "INFO", "gce:api-gateway-01", "healthz probe succeeded on :8080", nil),
		mk(-45*time.Second, "INFO", "run:checkout-api", "google.cloud.run.v2.Services.UpdateService checkout-api by dikesh@corp.dev", map[string]any{
			"protoPayload": map[string]any{"methodName": "google.cloud.run.v2.Services.UpdateService", "principalEmail": "dikesh@corp.dev"},
		}),
	}
	page2 := []logs.Entry{
		mk(-180*time.Second, "ERROR", "job:invoice-backfill", "task 2 failed: connection reset by peer", map[string]any{
			"jsonPayload": map[string]any{"task_index": 2, "error": "connection reset by peer"},
		}),
		mk(-240*time.Second, "INFO", "build:a91f4c02", "Step #3 - push: pushed image checkout-api:sha-99a1", nil),
	}

	sevRank := func(s string) int {
		switch strings.ToUpper(s) {
		case "ERROR", "CRITICAL", "ALERT", "EMERGENCY":
			return 4
		case "WARNING", "WARN":
			return 3
		case "INFO", "NOTICE":
			return 2
		default:
			return 1
		}
	}
	minRank := 0
	up := strings.ToUpper(q.Filter)
	switch {
	case strings.Contains(up, "SEVERITY>=ERROR"):
		minRank = 4
	case strings.Contains(up, "SEVERITY>=WARNING"):
		minRank = 3
	case strings.Contains(up, "SEVERITY>=INFO"):
		minRank = 2
	}

	apply := func(in []logs.Entry) []logs.Entry {
		out := make([]logs.Entry, 0, len(in))
		for _, e := range in {
			if sevRank(e.Severity) < minRank {
				continue
			}
			out = append(out, e)
		}
		return out
	}

	if q.PageToken == "page-2" {
		return logs.Page{Entries: apply(page2)}, nil
	}
	return logs.Page{
		Entries:       apply(page1),
		NextPageToken: "page-2",
	}, nil
}

type demoLoadBalancing struct{}

func newDemoLoadBalancing() *demoLoadBalancing { return &demoLoadBalancing{} }

func (d *demoLoadBalancing) ID() string   { return "lb" }
func (d *demoLoadBalancing) Name() string { return "Load Balancing" }
func (d *demoLoadBalancing) Aliases() []string {
	return []string{"loadbalancing", "loadbalancer", "gclb"}
}
func (d *demoLoadBalancing) ParentPath(path string) string {
	return (&loadbalancing.Provider{}).ParentPath(path)
}
func (d *demoLoadBalancing) FormatPath(path string) string {
	return (&loadbalancing.Provider{}).FormatPath(path)
}
func (d *demoLoadBalancing) Columns(path string) []resource.Column {
	return (&loadbalancing.Provider{}).Columns(path)
}
func (d *demoLoadBalancing) List(_ context.Context, scope auth.Scope, path string) ([]resource.Item, error) {
	switch {
	case path == "":
		return []resource.Item{
			{
				ID: "backends", Name: "Backend Services", Location: "Global + Regional",
				Status: "READY", StatusTone: resource.ToneOK, IsContainer: true, NextPath: loadbalancing.PathBackends,
				Columns:   []string{"Backend Services", "Global + Regional", "3", "HTTP(S)/TCP backends, NEGs, health checks, CDN, IAP & Cloud Armor", "READY"},
				Summary:   []resource.Field{{Key: "Scope", Value: "Global + Regional"}, {Key: "Count", Value: "3"}},
				GcloudCmd: []string{"gcloud", "compute", "backend-services", "list", "--project=" + scope.Project},
			},

			{
				ID: "urlmaps", Name: "URL Maps", Location: "Global + Regional",
				Status: "READY", StatusTone: resource.ToneOK, IsContainer: true, NextPath: loadbalancing.PathURLMaps,
				Columns:   []string{"URL Maps", "Global + Regional", "2", "HTTP(S) host & path routing rules to backend services", "READY"},
				Summary:   []resource.Field{{Key: "Scope", Value: "Global + Regional"}, {Key: "Count", Value: "2"}},
				GcloudCmd: []string{"gcloud", "compute", "url-maps", "list", "--project=" + scope.Project},
			},
			{
				ID: "frontends", Name: "Forwarding Rules", Location: "Global + Regional",
				Status: "READY", StatusTone: resource.ToneOK, IsContainer: true, NextPath: loadbalancing.PathFrontends,
				Columns:   []string{"Forwarding Rules", "Global + Regional", "2", "Frontend IP addresses, ports, schemes & target proxies", "READY"},
				Summary:   []resource.Field{{Key: "Scope", Value: "Global + Regional"}, {Key: "Count", Value: "2"}},
				GcloudCmd: []string{"gcloud", "compute", "forwarding-rules", "list", "--project=" + scope.Project},
			},
		}, nil
	case path == loadbalancing.PathBackends:
		return []resource.Item{
			{
				ID: "global/checkout-backend", Name: "checkout-backend", Location: "global",
				Status: "2 backends", StatusTone: resource.ToneOK,
				Columns: []string{"checkout-backend", "global", "EXTERNAL_MANAGED", "HTTPS", "2", "CDN,ARMOR,LOGS"},
				Summary: []resource.Field{
					{Key: "Scope", Value: "global"},
					{Key: "Scheme", Value: "EXTERNAL_MANAGED"},
					{Key: "Protocol", Value: "HTTPS"},
					{Key: "Backends", Value: "checkout-neg-eu, checkout-neg-us"},
					{Key: "Health Check", Value: "hc-https-443"},
					{Key: "Features", Value: "CDN,ARMOR,LOGS"},
				},
				GcloudCmd: []string{"gcloud", "compute", "backend-services", "describe", "checkout-backend", "--global", "--project=" + scope.Project},
				LogFilter: `resource.type="http_load_balancer" AND resource.labels.backend_service_name="checkout-backend"`,
				Raw:       map[string]any{"name": "checkout-backend", "loadBalancingScheme": "EXTERNAL_MANAGED", "protocol": "HTTPS", "enableCDN": true, "securityPolicy": "prod-edge-waf"},
			},
			{
				ID: "global/admin-backend", Name: "admin-backend", Location: "global",
				Status: "1 backends", StatusTone: resource.ToneOK,
				Columns: []string{"admin-backend", "global", "EXTERNAL_MANAGED", "HTTPS", "1", "IAP,ARMOR"},
				Summary: []resource.Field{
					{Key: "Scope", Value: "global"},
					{Key: "Scheme", Value: "EXTERNAL_MANAGED"},
					{Key: "Protocol", Value: "HTTPS"},
					{Key: "Backends", Value: "admin-neg-eu"},
					{Key: "Features", Value: "IAP,ARMOR"},
				},
				GcloudCmd: []string{"gcloud", "compute", "backend-services", "describe", "admin-backend", "--global", "--project=" + scope.Project},
				LogFilter: `resource.type="http_load_balancer" AND resource.labels.backend_service_name="admin-backend"`,
				Raw:       map[string]any{"name": "admin-backend", "loadBalancingScheme": "EXTERNAL_MANAGED", "protocol": "HTTPS", "iap": map[string]any{"enabled": true}},
			},
			{
				ID: "asia-south1/internal-ledger-be", Name: "internal-ledger-be", Location: "asia-south1",
				Status: "1 backends", StatusTone: resource.ToneOK,
				Columns: []string{"internal-ledger-be", "asia-south1", "INTERNAL_MANAGED", "HTTP2", "1", "LOGS"},
				Summary: []resource.Field{
					{Key: "Scope", Value: "asia-south1"},
					{Key: "Scheme", Value: "INTERNAL_MANAGED"},
					{Key: "Protocol", Value: "HTTP2"},
					{Key: "Backends", Value: "ledger-mig-south1"},
				},
				GcloudCmd: []string{"gcloud", "compute", "backend-services", "describe", "internal-ledger-be", "--region=asia-south1", "--project=" + scope.Project},
				LogFilter: `resource.type="http_load_balancer" AND resource.labels.backend_service_name="internal-ledger-be"`,
				Raw:       map[string]any{"name": "internal-ledger-be", "region": "asia-south1", "loadBalancingScheme": "INTERNAL_MANAGED", "protocol": "HTTP2"},
			},
		}, nil

	case path == loadbalancing.PathURLMaps:
		return []resource.Item{
			{
				ID: "global/prod-edge-urlmap", Name: "prod-edge-urlmap", Location: "global",
				Status: "ACTIVE", StatusTone: resource.ToneOK,
				Columns: []string{"prod-edge-urlmap", "global", "checkout-backend", "2", "2"},
				Summary: []resource.Field{
					{Key: "Scope", Value: "global"},
					{Key: "Default Svc", Value: "checkout-backend"},
					{Key: "Hosts", Value: "api.payments.example.com, admin.payments.example.com"},
				},
				GcloudCmd: []string{"gcloud", "compute", "url-maps", "describe", "prod-edge-urlmap", "--global", "--project=" + scope.Project},
				LogFilter: `resource.type="http_load_balancer" AND resource.labels.url_map_name="prod-edge-urlmap"`,
				Raw:       map[string]any{"name": "prod-edge-urlmap", "defaultService": "checkout-backend"},
			},
		}, nil
	case path == loadbalancing.PathFrontends:
		return []resource.Item{
			{
				ID: "global/prod-https-fr", Name: "prod-https-fr", Location: "global",
				Status: "ACTIVE", StatusTone: resource.ToneOK,
				Columns: []string{"prod-https-fr", "global", "34.111.22.33:443", "EXTERNAL_MANAGED", "prod-https-proxy"},
				Summary: []resource.Field{
					{Key: "Scope", Value: "global"},
					{Key: "Address", Value: "34.111.22.33:443"},
					{Key: "Scheme", Value: "EXTERNAL_MANAGED"},
					{Key: "Target", Value: "prod-https-proxy"},
				},
				GcloudCmd: []string{"gcloud", "compute", "forwarding-rules", "describe", "prod-https-fr", "--global", "--project=" + scope.Project},
				LogFilter: `resource.type="http_load_balancer" AND resource.labels.forwarding_rule_name="prod-https-fr"`,
				Raw:       map[string]any{"name": "prod-https-fr", "IPAddress": "34.111.22.33", "portRange": "443", "target": "prod-https-proxy"},
			},
		}, nil
	}
	return nil, nil
}
func (d *demoLoadBalancing) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}
func (d *demoLoadBalancing) Actions(_ auth.Scope, _ resource.Item) []resource.Action { return nil }

type demoCertManager struct{}

func newDemoCertManager() *demoCertManager { return &demoCertManager{} }

func (d *demoCertManager) ID() string   { return "certs" }
func (d *demoCertManager) Name() string { return "Cert Manager" }
func (d *demoCertManager) Aliases() []string {
	return []string{"certmanager", "certificates", "tls", "ssl"}
}
func (d *demoCertManager) ParentPath(path string) string {
	return (&certmanager.Provider{}).ParentPath(path)
}
func (d *demoCertManager) FormatPath(path string) string {
	return (&certmanager.Provider{}).FormatPath(path)
}
func (d *demoCertManager) Columns(path string) []resource.Column {
	return (&certmanager.Provider{}).Columns(path)
}
func (d *demoCertManager) List(_ context.Context, scope auth.Scope, path string) ([]resource.Item, error) {
	switch {
	case path == "":
		return []resource.Item{
			{
				ID: "maps", Name: "Certificate Maps", Location: "global",
				Status: "READY", StatusTone: resource.ToneOK, IsContainer: true, NextPath: certmanager.PathMaps,
				Columns:   []string{"Certificate Maps", "2", "TLS certificate maps & SNI hostname entries (Enter to drill into entries)", "READY"},
				Summary:   []resource.Field{{Key: "Count", Value: "2"}},
				GcloudCmd: []string{"gcloud", "certificate-manager", "maps", "list", "--project=" + scope.Project},
			},
			{
				ID: "certs", Name: "Certificates", Location: "global",
				Status: "READY", StatusTone: resource.ToneOK, IsContainer: true, NextPath: certmanager.PathCerts,
				Columns:   []string{"Certificates", "2", "Google-managed & self-managed TLS certificates, SANs, provisioning state & expiry", "READY"},
				Summary:   []resource.Field{{Key: "Count", Value: "2"}},
				GcloudCmd: []string{"gcloud", "certificate-manager", "certificates", "list", "--project=" + scope.Project},
			},
			{
				ID: "dnsauth", Name: "DNS Authorizations", Location: "global",
				Status: "READY", StatusTone: resource.ToneOK, IsContainer: true, NextPath: certmanager.PathDNSAuth,
				Columns:   []string{"DNS Authorizations", "1", "DNS-01 CNAME validation records for wildcard & managed certificates", "READY"},
				Summary:   []resource.Field{{Key: "Count", Value: "1"}},
				GcloudCmd: []string{"gcloud", "certificate-manager", "dns-authorizations", "list", "--project=" + scope.Project},
			},
		}, nil
	case path == certmanager.PathMaps:
		edgeFull := fmt.Sprintf("projects/%s/locations/global/certificateMaps/prod-edge-map", scope.Project)
		stagingFull := fmt.Sprintf("projects/%s/locations/global/certificateMaps/staging-map", scope.Project)
		return []resource.Item{
			{
				ID: edgeFull, Name: "prod-edge-map", Location: "global",
				Status: "ATTACHED", StatusTone: resource.ToneOK,
				IsContainer: true, NextPath: certmanager.PathMaps + "/" + edgeFull,
				Columns: []string{"prod-edge-map", "global", "prod-https-proxy", "2026-12-22 10:15:00", "ATTACHED"},
				Summary: []resource.Field{
					{Key: "Location", Value: "global"},
					{Key: "Targets", Value: "prod-https-proxy"},
					{Key: "IPs", Value: "34.111.22.33"},
					{Key: "Updated", Value: "2026-12-22 10:15:00"},
				},
				GcloudCmd: []string{"gcloud", "certificate-manager", "maps", "describe", "prod-edge-map", "--project=" + scope.Project},
				Raw:       map[string]any{"name": edgeFull, "gclbTargets": []map[string]any{{"targetHttpsProxy": "prod-https-proxy", "ipConfigs": []map[string]any{{"ipAddress": "34.111.22.33"}}}}},
			},
			{
				ID: stagingFull, Name: "staging-map", Location: "global",
				Status: "UNATTACHED", StatusTone: resource.ToneMuted,
				IsContainer: true, NextPath: certmanager.PathMaps + "/" + stagingFull,
				Columns:   []string{"staging-map", "global", "-", "2026-12-19 08:40:12", "UNATTACHED"},
				Summary:   []resource.Field{{Key: "Location", Value: "global"}, {Key: "Targets", Value: "-"}, {Key: "Updated", Value: "2026-12-19 08:40:12"}},
				GcloudCmd: []string{"gcloud", "certificate-manager", "maps", "describe", "staging-map", "--project=" + scope.Project},
				Raw:       map[string]any{"name": stagingFull},
			},
		}, nil
	case strings.HasPrefix(path, certmanager.PathMaps+"/"):
		mapShort := resource.ShortName(strings.TrimPrefix(path, certmanager.PathMaps+"/"))
		return []resource.Item{
			{
				ID: mapShort + "/api-entry", Name: "api-entry", Location: "global",
				Status: "ACTIVE", StatusTone: resource.ToneOK,
				Columns: []string{"api-entry", "api.payments.example.com", "api-payments-tls", "2026-12-22 10:14:20", "ACTIVE"},
				Summary: []resource.Field{
					{Key: "Map", Value: mapShort},
					{Key: "Hostname", Value: "api.payments.example.com"},
					{Key: "Certificates", Value: "api-payments-tls"},
					{Key: "State", Value: "ACTIVE"},
				},
				GcloudCmd: []string{"gcloud", "certificate-manager", "maps", "entries", "describe", "api-entry", "--map=" + mapShort, "--project=" + scope.Project},
				Raw:       map[string]any{"name": "api-entry", "hostname": "api.payments.example.com", "certificates": []string{"api-payments-tls"}, "state": "ACTIVE"},
			},
			{
				ID: mapShort + "/wildcard-entry", Name: "wildcard-entry", Location: "global",
				Status: "PENDING", StatusTone: resource.ToneWarn,
				Columns: []string{"wildcard-entry", "*.payments.example.com", "wildcard-payments-tls", "2026-12-23 09:02:11", "PENDING"},
				Summary: []resource.Field{
					{Key: "Map", Value: mapShort},
					{Key: "Hostname", Value: "*.payments.example.com"},
					{Key: "Certificates", Value: "wildcard-payments-tls"},
					{Key: "State", Value: "PENDING"},
				},
				GcloudCmd: []string{"gcloud", "certificate-manager", "maps", "entries", "describe", "wildcard-entry", "--map=" + mapShort, "--project=" + scope.Project},
				Raw:       map[string]any{"name": "wildcard-entry", "hostname": "*.payments.example.com", "certificates": []string{"wildcard-payments-tls"}, "state": "PENDING"},
			},
		}, nil
	case path == certmanager.PathCerts:
		return []resource.Item{
			{
				ID: "api-payments-tls", Name: "api-payments-tls", Location: "global",
				Status: "ACTIVE", StatusTone: resource.ToneOK,
				Columns:   []string{"api-payments-tls", "MANAGED", "api.payments.example.com", "2027-03-15 00:00:00", "ACTIVE"},
				Summary:   []resource.Field{{Key: "Type", Value: "MANAGED"}, {Key: "Domains", Value: "api.payments.example.com"}, {Key: "Expires", Value: "2027-03-15 00:00:00"}},
				GcloudCmd: []string{"gcloud", "certificate-manager", "certificates", "describe", "api-payments-tls", "--project=" + scope.Project},
				Raw:       map[string]any{"name": "api-payments-tls", "sanDnsnames": []string{"api.payments.example.com"}, "managed": map[string]any{"state": "ACTIVE"}},
			},
			{
				ID: "wildcard-payments-tls", Name: "wildcard-payments-tls", Location: "global",
				Status: "PROVISIONING", StatusTone: resource.ToneWarn,
				Columns:   []string{"wildcard-payments-tls", "MANAGED", "*.payments.example.com", "-", "PROVISIONING"},
				Summary:   []resource.Field{{Key: "Type", Value: "MANAGED"}, {Key: "Domains", Value: "*.payments.example.com"}, {Key: "Issue", Value: "AUTHORIZATION_ISSUE: Waiting for CNAME"}},
				GcloudCmd: []string{"gcloud", "certificate-manager", "certificates", "describe", "wildcard-payments-tls", "--project=" + scope.Project},
				Raw:       map[string]any{"name": "wildcard-payments-tls", "sanDnsnames": []string{"*.payments.example.com"}, "managed": map[string]any{"state": "PROVISIONING"}},
			},
		}, nil
	case path == certmanager.PathDNSAuth:
		return []resource.Item{
			{
				ID: "payments-dns-auth", Name: "payments-dns-auth", Location: "global",
				Status: "CNAME", StatusTone: resource.ToneOK,
				Columns:   []string{"payments-dns-auth", "payments.example.com", "_acme-challenge.payments.example.com.", "9a8b7c.authorize.certificatemanager.goog.", "CNAME"},
				Summary:   []resource.Field{{Key: "Domain", Value: "payments.example.com"}, {Key: "Record", Value: "_acme-challenge.payments.example.com."}, {Key: "Data", Value: "9a8b7c.authorize.certificatemanager.goog."}},
				GcloudCmd: []string{"gcloud", "certificate-manager", "dns-authorizations", "describe", "payments-dns-auth", "--project=" + scope.Project},
				Raw:       map[string]any{"name": "payments-dns-auth", "domain": "payments.example.com", "dnsResourceRecord": map[string]any{"name": "_acme-challenge.payments.example.com.", "type": "CNAME", "data": "9a8b7c.authorize.certificatemanager.goog."}},
			},
		}, nil
	}
	return nil, nil
}
func (d *demoCertManager) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}
func (d *demoCertManager) Actions(_ auth.Scope, _ resource.Item) []resource.Action { return nil }
