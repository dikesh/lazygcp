package gke

import (
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	container "google.golang.org/api/container/v1"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

type Provider struct {
	factory *auth.ClientFactory
}

func New(factory *auth.ClientFactory) *Provider {
	return &Provider{factory: factory}
}

func (p *Provider) ID() string        { return "gke" }
func (p *Provider) Name() string      { return "GKE Clusters" }
func (p *Provider) Aliases() []string { return []string{"clusters", "k8s", "container"} }

func (p *Provider) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "CLUSTER", MinWidth: 16, Weight: 3},
		{Title: "LOCATION", MinWidth: 13, Weight: 2},
		{Title: "VERSION", MinWidth: 14, Weight: 2},
		{Title: "NODES", MinWidth: 7, Weight: 1},
		{Title: "MODE", MinWidth: 10, Weight: 1},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
}

func (p *Provider) client(ctx context.Context, scope auth.Scope) (*container.Service, error) {
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	return container.NewService(ctx, opts...)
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
	resp, err := svc.Projects.Locations.Clusters.List(parent).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	items := make([]resource.Item, 0, len(resp.Clusters))
	for _, c := range resp.Clusters {
		items = append(items, clusterToItem(scope, c))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (p *Provider) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (p *Provider) Actions(_ auth.Scope, _ resource.Item) []resource.Action {
	actions := []resource.Action{
		{
			Key:   "k",
			Label: "Get kubeconfig credentials",
			Kind:  resource.ActionExec,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return credArgs(sc, it)
			},
			ExecCmd: func(sc auth.Scope, it resource.Item) *exec.Cmd {
				args := credArgs(sc, it)
				return exec.Command(args[0], args[1:]...)
			},
		},
	}
	if _, err := exec.LookPath("k9s"); err == nil {
		actions = append(actions, resource.Action{
			Key:   "K",
			Label: "Launch k9s for cluster",
			Kind:  resource.ActionExec,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				ctxName := fmt.Sprintf("gke_%s_%s_%s", sc.Project, it.Location, it.Name)
				return []string{"k9s", "--context", ctxName}
			},
			ExecCmd: func(sc auth.Scope, it resource.Item) *exec.Cmd {
				ctxName := fmt.Sprintf("gke_%s_%s_%s", sc.Project, it.Location, it.Name)
				return exec.Command("k9s", "--context", ctxName)
			},
		})
	}
	return actions
}

func credArgs(sc auth.Scope, it resource.Item) []string {
	locFlag := "--region=" + it.Location
	if strings.Count(it.Location, "-") == 2 {
		locFlag = "--zone=" + it.Location
	}
	return []string{"gcloud", "container", "clusters", "get-credentials", it.Name, locFlag, "--project=" + sc.Project}
}

func clusterToItem(scope auth.Scope, c *container.Cluster) resource.Item {
	mode := "Standard"
	if c.Autopilot != nil && c.Autopilot.Enabled {
		mode = "Autopilot"
	}
	nodes := strconv.FormatInt(c.CurrentNodeCount, 10)
	if mode == "Autopilot" && c.CurrentNodeCount == 0 {
		nodes = "auto"
	}
	tone := resource.ToneOK
	switch strings.ToUpper(c.Status) {
	case "RUNNING":
		tone = resource.ToneOK
	case "PROVISIONING", "RECONCILING", "STOPPING":
		tone = resource.ToneWarn
	default:
		tone = resource.ToneErr
	}

	it := resource.Item{
		ID:         c.SelfLink,
		Name:       c.Name,
		Location:   c.Location,
		Status:     c.Status,
		StatusTone: tone,
		Columns:    []string{c.Name, c.Location, c.CurrentMasterVersion, nodes, mode, c.Status},
		Summary: []resource.Field{
			{Key: "Location", Value: c.Location},
			{Key: "Master Ver", Value: c.CurrentMasterVersion},
			{Key: "Mode", Value: mode},
			{Key: "Nodes", Value: nodes},
			{Key: "Endpoint", Value: c.Endpoint},
			{Key: "Network", Value: c.Network},
		},
		LogFilter: fmt.Sprintf(`resource.type="k8s_container" AND resource.labels.cluster_name="%s" AND resource.labels.location="%s"`, c.Name, c.Location),
		Raw:       c,
	}
	it.GcloudCmd = credArgs(scope, it)
	return it
}
