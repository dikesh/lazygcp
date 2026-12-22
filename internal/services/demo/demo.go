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
	"github.com/dikesh/lazygcp/internal/services/logs"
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
		newDemoStorage(),
		newDemoGKE(),
		logs.NewProvider(logFetcher),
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
			CopyFields: []resource.Field{
				{Key: "label:env", Value: "prod"},
				{Key: "label:service", Value: r.name},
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

func newDemoRun() *demoRun                 { return &demoRun{} }
func (d *demoRun) ID() string              { return "run" }
func (d *demoRun) Name() string            { return "Cloud Run" }
func (d *demoRun) Aliases() []string       { return []string{"cloudrun", "cr", "services"} }
func (d *demoRun) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "SERVICE", MinWidth: 16, Weight: 3},
		{Title: "REGION", MinWidth: 13, Weight: 2},
		{Title: "REVISION", MinWidth: 16, Weight: 2},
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
		items = append(items, resource.Item{
			ID:         fmt.Sprintf("projects/%s/locations/%s/services/%s", scope.Project, r.region, r.name),
			Name:       r.name,
			Location:   r.region,
			Status:     r.status,
			StatusTone: r.tone,
			Columns:    []string{r.name, r.region, r.rev, r.url, r.status},
			Summary: []resource.Field{
				{Key: "Region", Value: r.region},
				{Key: "URL", Value: r.url},
				{Key: "Ready Rev", Value: r.rev},
				{Key: "Traffic", Value: r.traffic},
				{Key: "Ingress", Value: "ALL"},
			},
			CopyFields: []resource.Field{
				{Key: "image", Value: fmt.Sprintf("europe-west1-docker.pkg.dev/%s/apps/%s:v1.4.2", scope.Project, r.name)},
				{Key: "env:NODE_ENV", Value: "production"},
				{Key: "env:API_BASE_URL", Value: r.url + "/v2"},
				{Key: "env:DB_HOST", Value: "10.128.4.10"},
				{Key: "env:STRIPE_API_KEY", Value: "sk_live_demo_99887766", Sensitive: true},
				{Key: "env:WEBHOOK_SECRET (secret)", Value: "secret:webhook-signing-key:latest"},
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

func newDemoStorage() *demoStorage     { return &demoStorage{} }
func (d *demoStorage) ID() string      { return "gcs" }
func (d *demoStorage) Name() string    { return "Cloud Storage" }
func (d *demoStorage) Aliases() []string { return []string{"storage", "buckets", "gs"} }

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

func (d *demoLogFetcher) Fetch(_ context.Context, _ auth.Scope, filter string, _ int64) ([]logs.Entry, error) {
	now := time.Now().UTC()
	lines := []struct {
		offset time.Duration
		sev    string
		res    string
		msg    string
	}{
		{-45 * time.Second, "INFO", "cloud_run_revision:checkout-api", "POST /v2/charges -> 200 (41ms)"},
		{-32 * time.Second, "INFO", "gce_instance:api-gateway-01", "healthz probe succeeded on :8080"},
		{-18 * time.Second, "WARNING", "cloud_run_revision:webhook-relay", "downstream timeout retry 1/3 for merchant_id=m_8842"},
		{-9 * time.Second, "ERROR", "k8s_container:core-eu-01", "redis pool exhausted (active=64/64); backing off 250ms"},
		{-2 * time.Second, "INFO", "gce_instance:api-gateway-01", "upstream pool recovered, latency p99=38ms"},
	}
	entries := make([]logs.Entry, 0, len(lines))
	for i, l := range lines {
		ts := now.Add(l.offset).Format(time.RFC3339)
		msg := l.msg
		if filter != "" && !strings.Contains(filter, "severity>=INFO") {
			msg = fmt.Sprintf("[%s] %s", filterShort(filter), l.msg)
		}
		entries = append(entries, logs.Entry{
			Timestamp: ts,
			Severity:  l.sev,
			Resource:  l.res,
			Message:   msg,
			InsertID:  fmt.Sprintf("demo-%d", i),
			Raw:       map[string]any{"timestamp": ts, "severity": l.sev, "resource": l.res, "message": msg},
		})
	}
	return entries, nil
}

func filterShort(filter string) string {
	if idx := strings.LastIndex(filter, `="`); idx >= 0 {
		rest := filter[idx+2:]
		if end := strings.Index(rest, `"`); end > 0 {
			return rest[:end]
		}
	}
	return "scoped"
}
