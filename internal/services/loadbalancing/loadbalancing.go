package loadbalancing

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	computeapi "google.golang.org/api/compute/v1"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

const (
	PathBackends  = "backends"
	PathURLMaps   = "urlmaps"
	PathFrontends = "frontends"
)

// Provider lists and inspects Compute Engine Cloud Load Balancing resources
// (Backend Services, URL Maps, and Forwarding Rules).
type Provider struct {
	factory *auth.ClientFactory
}

func New(factory *auth.ClientFactory) *Provider {
	return &Provider{factory: factory}
}

func (p *Provider) ID() string        { return "lb" }
func (p *Provider) Name() string      { return "Load Balancing" }
func (p *Provider) Aliases() []string { return []string{"loadbalancing", "loadbalancer", "gclb"} }

func (p *Provider) ParentPath(_ string) string { return "" }

func (p *Provider) FormatPath(path string) string {
	switch path {
	case PathBackends:
		return "Backend Services"
	case PathURLMaps:
		return "URL Maps"
	case PathFrontends:
		return "Forwarding Rules"
	default:
		return path
	}
}

func (p *Provider) Columns(path string) []resource.Column {
	switch path {
	case PathBackends:
		return []resource.Column{
			{Title: "BACKEND SERVICE", MinWidth: 18, Weight: 3},
			{Title: "SCOPE", MinWidth: 10, Weight: 2},
			{Title: "SCHEME", MinWidth: 12, Weight: 2},
			{Title: "PROTO", MinWidth: 6, Weight: 1},
			{Title: "BACKENDS", MinWidth: 8, Weight: 1},
			{Title: "FEATURES", MinWidth: 10, Weight: 2},
		}
	case PathURLMaps:
		return []resource.Column{
			{Title: "URL MAP", MinWidth: 18, Weight: 3},
			{Title: "SCOPE", MinWidth: 10, Weight: 2},
			{Title: "DEFAULT SERVICE", MinWidth: 18, Weight: 3},
			{Title: "HOSTS", MinWidth: 7, Weight: 1},
			{Title: "MATCHERS", MinWidth: 8, Weight: 1},
		}
	case PathFrontends:
		return []resource.Column{
			{Title: "FORWARDING RULE", MinWidth: 18, Weight: 3},
			{Title: "SCOPE", MinWidth: 10, Weight: 2},
			{Title: "ADDRESS:PORT", MinWidth: 18, Weight: 2},
			{Title: "SCHEME", MinWidth: 12, Weight: 2},
			{Title: "TARGET", MinWidth: 16, Weight: 2},
		}
	default:
		return []resource.Column{
			{Title: "RESOURCE", MinWidth: 18, Weight: 2},
			{Title: "SCOPE", MinWidth: 18, Weight: 2},
			{Title: "COUNT", MinWidth: 7, Weight: 1},
			{Title: "DESCRIPTION", MinWidth: 26, Weight: 4},
			{Title: "STATUS", MinWidth: 10, Weight: 1},
		}
	}
}

func (p *Provider) client(ctx context.Context, scope auth.Scope) (*computeapi.Service, error) {
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	return computeapi.NewService(ctx, opts...)
}

func (p *Provider) List(ctx context.Context, scope auth.Scope, path string) ([]resource.Item, error) {
	if scope.Project == "" {
		return nil, fmt.Errorf("no GCP project selected (press `p` to choose one)")
	}
	switch path {
	case "":
		return p.listHub(ctx, scope)
	case PathBackends:
		return p.listBackendServices(ctx, scope)
	case PathURLMaps:
		return p.listURLMaps(ctx, scope)
	case PathFrontends:
		return p.listForwardingRules(ctx, scope)
	default:
		return p.listHub(ctx, scope)
	}
}

func (p *Provider) listHub(ctx context.Context, scope auth.Scope) ([]resource.Item, error) {
	type probe struct {
		count int
		err   error
	}
	results := make([]probe, 3)
	var wg sync.WaitGroup
	fns := []func() ([]resource.Item, error){
		func() ([]resource.Item, error) { return p.listBackendServices(ctx, scope) },
		func() ([]resource.Item, error) { return p.listURLMaps(ctx, scope) },
		func() ([]resource.Item, error) { return p.listForwardingRules(ctx, scope) },
	}
	for i, fn := range fns {
		wg.Add(1)
		go func(idx int, run func() ([]resource.Item, error)) {
			defer wg.Done()
			items, err := run()
			results[idx] = probe{count: len(items), err: err}
		}(i, fn)
	}
	wg.Wait()

	if results[0].err != nil && results[1].err != nil && results[2].err != nil {
		return nil, results[0].err
	}

	specs := []struct {
		id, name, path, desc string
		cmd                  []string
	}{
		{
			id: "backends", name: "Backend Services", path: PathBackends,
			desc: "HTTP(S)/TCP backends, NEGs, health checks, CDN, IAP & Cloud Armor",
			cmd:  []string{"gcloud", "compute", "backend-services", "list", "--project=" + scope.Project},
		},
		{
			id: "urlmaps", name: "URL Maps", path: PathURLMaps,
			desc: "HTTP(S) host & path routing rules to backend services",
			cmd:  []string{"gcloud", "compute", "url-maps", "list", "--project=" + scope.Project},
		},
		{
			id: "frontends", name: "Forwarding Rules", path: PathFrontends,
			desc: "Frontend IP addresses, ports, schemes & target proxies",
			cmd:  []string{"gcloud", "compute", "forwarding-rules", "list", "--project=" + scope.Project},
		},
	}

	items := make([]resource.Item, 0, len(specs))
	for i, sp := range specs {
		r := results[i]
		countStr := strconv.Itoa(r.count)
		status := "READY"
		tone := resource.ToneOK
		if r.err != nil {
			countStr = "-"
			status = "ERROR"
			tone = resource.ToneErr
		} else if r.count == 0 {
			tone = resource.ToneMuted
		}

		items = append(items, resource.Item{
			ID:          sp.id,
			Name:        sp.name,
			Location:    "Global + Regional",
			Status:      status,
			StatusTone:  tone,
			IsContainer: true,
			NextPath:    sp.path,
			Columns:     []string{sp.name, "Global + Regional", countStr, sp.desc, status},
			Summary: []resource.Field{
				{Key: "Scope", Value: "Global + Regional"},
				{Key: "Count", Value: countStr},
				{Key: "Details", Value: sp.desc},
			},
			GcloudCmd: sp.cmd,
		})
	}
	return items, nil
}

func (p *Provider) listBackendServices(ctx context.Context, scope auth.Scope) ([]resource.Item, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}

	var items []resource.Item
	err = svc.BackendServices.AggregatedList(scope.Project).Pages(ctx, func(page *computeapi.BackendServiceAggregatedList) error {
		for _, scoped := range page.Items {
			for _, bs := range scoped.BackendServices {
				items = append(items, backendServiceToItem(scope, bs))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Name == items[j].Name {
			return items[i].Location < items[j].Location
		}
		return items[i].Name < items[j].Name
	})
	return items, nil
}

func (p *Provider) listURLMaps(ctx context.Context, scope auth.Scope) ([]resource.Item, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}

	var items []resource.Item
	err = svc.UrlMaps.AggregatedList(scope.Project).Pages(ctx, func(page *computeapi.UrlMapsAggregatedList) error {
		for _, scoped := range page.Items {
			for _, um := range scoped.UrlMaps {
				items = append(items, urlMapToItem(scope, um))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (p *Provider) listForwardingRules(ctx context.Context, scope auth.Scope) ([]resource.Item, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}

	var items []resource.Item
	err = svc.ForwardingRules.AggregatedList(scope.Project).Pages(ctx, func(page *computeapi.ForwardingRuleAggregatedList) error {
		for _, scoped := range page.Items {
			for _, fr := range scoped.ForwardingRules {
				items = append(items, forwardingRuleToItem(scope, fr))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (p *Provider) Describe(ctx context.Context, scope auth.Scope, item resource.Item) (any, error) {
	if item.Raw == nil {
		return map[string]any{"resource": item.Name, "scope": item.Location, "status": item.Status}, nil
	}
	svc, err := p.client(ctx, scope)
	if err != nil {
		return item.Raw, nil
	}

	switch raw := item.Raw.(type) {
	case *computeapi.BackendService:
		if region := resource.ShortName(raw.Region); region != "" {
			if fresh, err := svc.RegionBackendServices.Get(scope.Project, region, raw.Name).Context(ctx).Do(); err == nil {
				return fresh, nil
			}
		} else if fresh, err := svc.BackendServices.Get(scope.Project, raw.Name).Context(ctx).Do(); err == nil {
			return fresh, nil
		}
	case *computeapi.UrlMap:
		if region := resource.ShortName(raw.Region); region != "" {
			if fresh, err := svc.RegionUrlMaps.Get(scope.Project, region, raw.Name).Context(ctx).Do(); err == nil {
				return fresh, nil
			}
		} else if fresh, err := svc.UrlMaps.Get(scope.Project, raw.Name).Context(ctx).Do(); err == nil {
			return fresh, nil
		}
	case *computeapi.ForwardingRule:
		if region := resource.ShortName(raw.Region); region != "" {
			if fresh, err := svc.ForwardingRules.Get(scope.Project, region, raw.Name).Context(ctx).Do(); err == nil {
				return fresh, nil
			}
		} else if fresh, err := svc.GlobalForwardingRules.Get(scope.Project, raw.Name).Context(ctx).Do(); err == nil {
			return fresh, nil
		}
	}
	return item.Raw, nil
}

func (p *Provider) Actions(_ auth.Scope, _ resource.Item) []resource.Action { return nil }

func backendServiceToItem(scope auth.Scope, bs *computeapi.BackendService) resource.Item {
	loc := "global"
	scopeFlag := "--global"
	if r := resource.ShortName(bs.Region); r != "" {
		loc = r
		scopeFlag = "--region=" + r
	}

	var features []string
	if bs.EnableCDN {
		features = append(features, "CDN")
	}
	if bs.Iap != nil && bs.Iap.Enabled {
		features = append(features, "IAP")
	}
	if bs.SecurityPolicy != "" || bs.EdgeSecurityPolicy != "" {
		features = append(features, "ARMOR")
	}
	if bs.LogConfig != nil && bs.LogConfig.Enable {
		features = append(features, "LOGS")
	}
	featStr := "-"
	if len(features) > 0 {
		featStr = strings.Join(features, ",")
	}

	backendGroups := make([]string, 0, len(bs.Backends))
	for _, b := range bs.Backends {
		if b.Group != "" {
			backendGroups = append(backendGroups, resource.ShortName(b.Group))
		}
	}
	groupsStr := "-"
	if len(backendGroups) > 0 {
		groupsStr = strings.Join(backendGroups, ", ")
	}

	hcs := make([]string, 0, len(bs.HealthChecks))
	for _, hc := range bs.HealthChecks {
		hcs = append(hcs, resource.ShortName(hc))
	}
	hcStr := "-"
	if len(hcs) > 0 {
		hcStr = strings.Join(hcs, ", ")
	}

	scheme := bs.LoadBalancingScheme
	if scheme == "" {
		scheme = "-"
	}
	proto := bs.Protocol
	if proto == "" {
		proto = "-"
	}

	status := fmt.Sprintf("%d backends", len(bs.Backends))
	tone := resource.ToneOK
	if len(bs.Backends) == 0 {
		status = "NO BACKENDS"
		tone = resource.ToneWarn
	}

	summary := []resource.Field{
		{Key: "Scope", Value: loc},
		{Key: "Scheme", Value: scheme},
		{Key: "Protocol", Value: proto},
		{Key: "Backends", Value: groupsStr},
		{Key: "Health Check", Value: hcStr},
		{Key: "Features", Value: featStr},
	}
	if bs.SecurityPolicy != "" {
		summary = append(summary, resource.Field{Key: "Armor Policy", Value: resource.ShortName(bs.SecurityPolicy)})
	}
	if bs.TimeoutSec > 0 {
		summary = append(summary, resource.Field{Key: "Timeout", Value: fmt.Sprintf("%ds", bs.TimeoutSec)})
	}

	return resource.Item{
		ID:         loc + "/" + bs.Name,
		Name:       bs.Name,
		Location:   loc,
		Status:     status,
		StatusTone: tone,
		Columns: []string{
			bs.Name,
			loc,
			scheme,
			proto,
			strconv.Itoa(len(bs.Backends)),
			featStr,
		},
		Summary: summary,
		GcloudCmd: []string{
			"gcloud", "compute", "backend-services", "describe", bs.Name,
			scopeFlag, "--project=" + scope.Project,
		},
		LogFilter: fmt.Sprintf(
			`resource.type="http_load_balancer" AND resource.labels.backend_service_name="%s"`,
			bs.Name,
		),
		Raw: bs,
	}
}

func urlMapToItem(scope auth.Scope, um *computeapi.UrlMap) resource.Item {
	loc := "global"
	scopeFlag := "--global"
	if r := resource.ShortName(um.Region); r != "" {
		loc = r
		scopeFlag = "--region=" + r
	}

	defSvc := resource.ShortName(um.DefaultService)
	if defSvc == "" {
		if um.DefaultUrlRedirect != nil {
			defSvc = "(redirect)"
		} else {
			defSvc = "-"
		}
	}

	var hosts []string
	for _, hr := range um.HostRules {
		hosts = append(hosts, hr.Hosts...)
	}
	hostStr := "-"
	if len(hosts) > 0 {
		hostStr = strings.Join(hosts, ", ")
	}

	return resource.Item{
		ID:         loc + "/" + um.Name,
		Name:       um.Name,
		Location:   loc,
		Status:     "ACTIVE",
		StatusTone: resource.ToneOK,
		Columns: []string{
			um.Name,
			loc,
			defSvc,
			strconv.Itoa(len(hosts)),
			strconv.Itoa(len(um.PathMatchers)),
		},
		Summary: []resource.Field{
			{Key: "Scope", Value: loc},
			{Key: "Default Svc", Value: defSvc},
			{Key: "Hosts", Value: hostStr},
			{Key: "Path Matchers", Value: strconv.Itoa(len(um.PathMatchers))},
			{Key: "Created", Value: shortTime(um.CreationTimestamp)},
		},
		GcloudCmd: []string{
			"gcloud", "compute", "url-maps", "describe", um.Name,
			scopeFlag, "--project=" + scope.Project,
		},
		LogFilter: fmt.Sprintf(
			`resource.type="http_load_balancer" AND resource.labels.url_map_name="%s"`,
			um.Name,
		),
		Raw: um,
	}
}

func forwardingRuleToItem(scope auth.Scope, fr *computeapi.ForwardingRule) resource.Item {
	loc := "global"
	scopeFlag := "--global"
	if r := resource.ShortName(fr.Region); r != "" {
		loc = r
		scopeFlag = "--region=" + r
	}

	addr := fr.IPAddress
	if addr == "" {
		addr = "-"
	}
	portPart := fr.PortRange
	if portPart == "" && len(fr.Ports) > 0 {
		portPart = strings.Join(fr.Ports, ",")
	} else if portPart == "" && fr.AllPorts {
		portPart = "ALL"
	}
	if portPart != "" && addr != "-" {
		addr = addr + ":" + portPart
	}

	target := resource.ShortName(fr.Target)
	if target == "" {
		target = resource.ShortName(fr.BackendService)
	}
	if target == "" {
		target = "-"
	}

	scheme := fr.LoadBalancingScheme
	if scheme == "" {
		scheme = "-"
	}

	return resource.Item{
		ID:         loc + "/" + fr.Name,
		Name:       fr.Name,
		Location:   loc,
		Status:     "ACTIVE",
		StatusTone: resource.ToneOK,
		Columns: []string{
			fr.Name,
			loc,
			addr,
			scheme,
			target,
		},
		Summary: []resource.Field{
			{Key: "Scope", Value: loc},
			{Key: "Address", Value: addr},
			{Key: "Protocol", Value: fr.IPProtocol},
			{Key: "Scheme", Value: scheme},
			{Key: "Tier", Value: fr.NetworkTier},
			{Key: "Target", Value: target},
		},
		GcloudCmd: []string{
			"gcloud", "compute", "forwarding-rules", "describe", fr.Name,
			scopeFlag, "--project=" + scope.Project,
		},
		LogFilter: fmt.Sprintf(
			`resource.type="http_load_balancer" AND resource.labels.forwarding_rule_name="%s"`,
			fr.Name,
		),
		Raw: fr,
	}
}

func shortTime(ts string) string {
	if len(ts) >= 19 {
		return strings.ReplaceAll(ts[:19], "T", " ")
	}
	if ts == "" {
		return "-"
	}
	return ts
}
