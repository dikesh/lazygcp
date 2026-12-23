package certmanager

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	cm "google.golang.org/api/certificatemanager/v1"
	"google.golang.org/api/googleapi"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

const (
	PathMaps    = "maps"
	PathCerts   = "certs"
	PathDNSAuth = "dnsauth"
)

// Provider lists and inspects Google Cloud Certificate Manager resources
// (Certificate Maps + Entries, Certificates, and DNS Authorizations).
type Provider struct {
	factory *auth.ClientFactory
}

func New(factory *auth.ClientFactory) *Provider {
	return &Provider{factory: factory}
}

func (p *Provider) ID() string        { return "certs" }
func (p *Provider) Name() string      { return "Cert Manager" }
func (p *Provider) Aliases() []string { return []string{"certmanager", "certificates", "tls", "ssl"} }

func (p *Provider) ParentPath(path string) string {
	if strings.HasPrefix(path, PathMaps+"/") {
		return PathMaps
	}
	return ""
}

func (p *Provider) FormatPath(path string) string {
	switch {
	case path == PathMaps:
		return "Certificate Maps"
	case strings.HasPrefix(path, PathMaps+"/"):
		mapName := strings.TrimPrefix(path, PathMaps+"/")
		return "Certificate Maps / " + resource.ShortName(mapName)
	case path == PathCerts:
		return "Certificates"
	case path == PathDNSAuth:
		return "DNS Authorizations"
	default:
		return path
	}
}

func (p *Provider) Columns(path string) []resource.Column {
	switch {
	case path == PathMaps:
		return []resource.Column{
			{Title: "CERTIFICATE MAP", MinWidth: 18, Weight: 3},
			{Title: "LOCATION", MinWidth: 10, Weight: 1},
			{Title: "TARGETS", MinWidth: 16, Weight: 3},
			{Title: "UPDATED", MinWidth: 16, Weight: 2},
			{Title: "STATUS", MinWidth: 10, Weight: 1},
		}
	case strings.HasPrefix(path, PathMaps+"/"):
		return []resource.Column{
			{Title: "ENTRY", MinWidth: 16, Weight: 2},
			{Title: "HOSTNAME / MATCHER", MinWidth: 20, Weight: 3},
			{Title: "CERTIFICATES", MinWidth: 16, Weight: 3},
			{Title: "UPDATED", MinWidth: 16, Weight: 2},
			{Title: "STATE", MinWidth: 10, Weight: 1},
		}
	case path == PathCerts:
		return []resource.Column{
			{Title: "CERTIFICATE", MinWidth: 18, Weight: 3},
			{Title: "TYPE", MinWidth: 10, Weight: 1},
			{Title: "DOMAINS", MinWidth: 20, Weight: 3},
			{Title: "EXPIRES", MinWidth: 16, Weight: 2},
			{Title: "STATE", MinWidth: 12, Weight: 1},
		}
	case path == PathDNSAuth:
		return []resource.Column{
			{Title: "NAME", MinWidth: 16, Weight: 2},
			{Title: "DOMAIN", MinWidth: 18, Weight: 2},
			{Title: "RECORD NAME", MinWidth: 20, Weight: 3},
			{Title: "RECORD DATA", MinWidth: 20, Weight: 3},
			{Title: "TYPE", MinWidth: 8, Weight: 1},
		}
	default:
		return []resource.Column{
			{Title: "RESOURCE", MinWidth: 20, Weight: 2},
			{Title: "COUNT", MinWidth: 7, Weight: 1},
			{Title: "DESCRIPTION", MinWidth: 30, Weight: 5},
			{Title: "STATUS", MinWidth: 10, Weight: 1},
		}
	}
}

func (p *Provider) client(ctx context.Context, scope auth.Scope) (*cm.Service, error) {
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	return cm.NewService(ctx, opts...)
}

func (p *Provider) List(ctx context.Context, scope auth.Scope, path string) ([]resource.Item, error) {
	if scope.Project == "" {
		return nil, fmt.Errorf("no GCP project selected (press `p` to choose one)")
	}
	switch {
	case path == "":
		return p.listHub(ctx, scope)
	case path == PathMaps:
		return p.listCertificateMaps(ctx, scope)
	case strings.HasPrefix(path, PathMaps+"/"):
		return p.listCertificateMapEntries(ctx, scope, strings.TrimPrefix(path, PathMaps+"/"))
	case path == PathCerts:
		return p.listCertificates(ctx, scope)
	case path == PathDNSAuth:
		return p.listDNSAuthorizations(ctx, scope)
	default:
		return p.listHub(ctx, scope)
	}
}

func (p *Provider) listHub(ctx context.Context, scope auth.Scope) ([]resource.Item, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}

	type probe struct {
		count int
		err   error
	}
	results := make([]probe, 3)
	var wg sync.WaitGroup
	fns := []func() (int, error){
		func() (int, error) {
			list, err := fetchWithLocationFallback(ctx, scope, func(parent string) ([]*cm.CertificateMap, error) {
				var out []*cm.CertificateMap
				err := svc.Projects.Locations.CertificateMaps.List(parent).Pages(ctx, func(page *cm.ListCertificateMapsResponse) error {
					out = append(out, page.CertificateMaps...)
					return nil
				})
				return out, err
			})
			return len(list), err
		},
		func() (int, error) {
			list, err := fetchWithLocationFallback(ctx, scope, func(parent string) ([]*cm.Certificate, error) {
				var out []*cm.Certificate
				err := svc.Projects.Locations.Certificates.List(parent).Pages(ctx, func(page *cm.ListCertificatesResponse) error {
					out = append(out, page.Certificates...)
					return nil
				})
				return out, err
			})
			return len(list), err
		},
		func() (int, error) {
			list, err := fetchWithLocationFallback(ctx, scope, func(parent string) ([]*cm.DnsAuthorization, error) {
				var out []*cm.DnsAuthorization
				err := svc.Projects.Locations.DnsAuthorizations.List(parent).Pages(ctx, func(page *cm.ListDnsAuthorizationsResponse) error {
					out = append(out, page.DnsAuthorizations...)
					return nil
				})
				return out, err
			})
			return len(list), err
		},
	}

	for i, fn := range fns {
		wg.Add(1)
		go func(idx int, run func() (int, error)) {
			defer wg.Done()
			n, err := run()
			results[idx] = probe{count: n, err: err}
		}(i, fn)
	}
	wg.Wait()

	// All 3 endpoints share certificatemanager.googleapis.com: if all failed (e.g., API disabled / 403), return the error cleanly.
	if results[0].err != nil && results[1].err != nil && results[2].err != nil {
		return nil, results[0].err
	}

	specs := []struct {
		id, name, path, desc string
		cmd                  []string
	}{
		{
			id: "maps", name: "Certificate Maps", path: PathMaps,
			desc: "TLS certificate maps & SNI hostname entries (Enter to drill into entries)",
			cmd:  []string{"gcloud", "certificate-manager", "maps", "list", "--project=" + scope.Project},
		},
		{
			id: "certs", name: "Certificates", path: PathCerts,
			desc: "Google-managed & self-managed TLS certificates, SANs, provisioning state & expiry",
			cmd:  []string{"gcloud", "certificate-manager", "certificates", "list", "--project=" + scope.Project},
		},
		{
			id: "dnsauth", name: "DNS Authorizations", path: PathDNSAuth,
			desc: "DNS-01 CNAME validation records for wildcard & managed certificates",
			cmd:  []string{"gcloud", "certificate-manager", "dns-authorizations", "list", "--project=" + scope.Project},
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
			Location:    "global",
			Status:      status,
			StatusTone:  tone,
			IsContainer: true,
			NextPath:    sp.path,
			Columns:     []string{sp.name, countStr, sp.desc, status},
			Summary: []resource.Field{
				{Key: "Count", Value: countStr},
				{Key: "Details", Value: sp.desc},
			},
			GcloudCmd: sp.cmd,
		})
	}
	return items, nil
}

func (p *Provider) listCertificateMaps(ctx context.Context, scope auth.Scope) ([]resource.Item, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}
	maps, err := fetchWithLocationFallback(ctx, scope, func(parent string) ([]*cm.CertificateMap, error) {
		var out []*cm.CertificateMap
		err := svc.Projects.Locations.CertificateMaps.List(parent).Pages(ctx, func(page *cm.ListCertificateMapsResponse) error {
			out = append(out, page.CertificateMaps...)
			return nil
		})
		return out, err
	})
	if err != nil {
		return nil, err
	}

	items := make([]resource.Item, 0, len(maps))
	for _, m := range maps {
		items = append(items, certMapToItem(scope, m))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (p *Provider) listCertificateMapEntries(ctx context.Context, scope auth.Scope, mapFullName string) ([]resource.Item, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}
	var items []resource.Item
	err = svc.Projects.Locations.CertificateMaps.CertificateMapEntries.List(mapFullName).Pages(ctx, func(page *cm.ListCertificateMapEntriesResponse) error {
		for _, entry := range page.CertificateMapEntries {
			items = append(items, certMapEntryToItem(scope, mapFullName, entry))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (p *Provider) listCertificates(ctx context.Context, scope auth.Scope) ([]resource.Item, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}
	certs, err := fetchWithLocationFallback(ctx, scope, func(parent string) ([]*cm.Certificate, error) {
		var out []*cm.Certificate
		err := svc.Projects.Locations.Certificates.List(parent).Pages(ctx, func(page *cm.ListCertificatesResponse) error {
			out = append(out, page.Certificates...)
			return nil
		})
		return out, err
	})
	if err != nil {
		return nil, err
	}

	items := make([]resource.Item, 0, len(certs))
	for _, c := range certs {
		items = append(items, certificateToItem(scope, c))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (p *Provider) listDNSAuthorizations(ctx context.Context, scope auth.Scope) ([]resource.Item, error) {
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}
	auths, err := fetchWithLocationFallback(ctx, scope, func(parent string) ([]*cm.DnsAuthorization, error) {
		var out []*cm.DnsAuthorization
		err := svc.Projects.Locations.DnsAuthorizations.List(parent).Pages(ctx, func(page *cm.ListDnsAuthorizationsResponse) error {
			out = append(out, page.DnsAuthorizations...)
			return nil
		})
		return out, err
	})
	if err != nil {
		return nil, err
	}

	items := make([]resource.Item, 0, len(auths))
	for _, a := range auths {
		items = append(items, dnsAuthToItem(scope, a))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

// fetchWithLocationFallback tries wildcard `locations/-` first, falling back to `locations/global` (+ active region) on HTTP 400.
func fetchWithLocationFallback[T any](ctx context.Context, scope auth.Scope, fn func(parent string) ([]T, error)) ([]T, error) {
	list, err := fn(fmt.Sprintf("projects/%s/locations/-", scope.Project))
	if err == nil {
		return list, nil
	}
	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		return nil, err
	}
	out, err := fn(fmt.Sprintf("projects/%s/locations/global", scope.Project))
	if err != nil {
		return nil, err
	}
	if scope.Region != "" && scope.Region != "global" {
		if regional, rerr := fn(fmt.Sprintf("projects/%s/locations/%s", scope.Project, scope.Region)); rerr == nil {
			out = append(out, regional...)
		}
	}
	return out, nil
}

func (p *Provider) Describe(ctx context.Context, scope auth.Scope, item resource.Item) (any, error) {
	if item.Raw == nil {
		return map[string]any{"resource": item.Name, "status": item.Status}, nil
	}
	svc, err := p.client(ctx, scope)
	if err != nil {
		return item.Raw, nil
	}

	switch raw := item.Raw.(type) {
	case *cm.CertificateMap:
		if fresh, err := svc.Projects.Locations.CertificateMaps.Get(raw.Name).Context(ctx).Do(); err == nil {
			return fresh, nil
		}
	case *cm.CertificateMapEntry:
		if fresh, err := svc.Projects.Locations.CertificateMaps.CertificateMapEntries.Get(raw.Name).Context(ctx).Do(); err == nil {
			return fresh, nil
		}
	case *cm.Certificate:
		if fresh, err := svc.Projects.Locations.Certificates.Get(raw.Name).Context(ctx).Do(); err == nil {
			return fresh, nil
		}
	case *cm.DnsAuthorization:
		if fresh, err := svc.Projects.Locations.DnsAuthorizations.Get(raw.Name).Context(ctx).Do(); err == nil {
			return fresh, nil
		}
	}
	return item.Raw, nil
}

func (p *Provider) Actions(_ auth.Scope, _ resource.Item) []resource.Action { return nil }

func certMapToItem(scope auth.Scope, m *cm.CertificateMap) resource.Item {
	short := resource.ShortName(m.Name)
	loc := extractLocation(m.Name)
	if loc == "" {
		loc = "global"
	}

	var targets, ips []string
	for _, t := range m.GclbTargets {
		if t.TargetHttpsProxy != "" {
			targets = append(targets, resource.ShortName(t.TargetHttpsProxy))
		}
		if t.TargetSslProxy != "" {
			targets = append(targets, resource.ShortName(t.TargetSslProxy))
		}
		for _, ip := range t.IpConfigs {
			if ip.IpAddress != "" {
				ips = append(ips, ip.IpAddress)
			}
		}
	}
	targetStr := "-"
	status := "UNATTACHED"
	tone := resource.ToneMuted
	if len(targets) > 0 {
		targetStr = strings.Join(targets, ", ")
		status = "ATTACHED"
		tone = resource.ToneOK
	}

	updated := shortTime(m.UpdateTime)
	cmd := []string{"gcloud", "certificate-manager", "maps", "describe", short, "--project=" + scope.Project}
	if loc != "global" {
		cmd = append(cmd, "--location="+loc)
	}

	summary := []resource.Field{
		{Key: "Location", Value: loc},
		{Key: "Targets", Value: targetStr},
		{Key: "Updated", Value: updated},
		{Key: "Created", Value: shortTime(m.CreateTime)},
	}
	if len(ips) > 0 {
		summary = append(summary, resource.Field{Key: "IPs", Value: strings.Join(ips, ", ")})
	}
	if m.Description != "" {
		summary = append(summary, resource.Field{Key: "Description", Value: m.Description})
	}

	return resource.Item{
		ID:          m.Name,
		Name:        short,
		Location:    loc,
		Status:      status,
		StatusTone:  tone,
		IsContainer: true,
		NextPath:    PathMaps + "/" + m.Name,
		Columns:     []string{short, loc, targetStr, updated, status},
		Summary:     summary,
		GcloudCmd:   cmd,
		Raw:         m,
	}
}

func certMapEntryToItem(scope auth.Scope, mapFullName string, e *cm.CertificateMapEntry) resource.Item {
	short := resource.ShortName(e.Name)
	mapShort := resource.ShortName(mapFullName)
	loc := extractLocation(e.Name)
	if loc == "" {
		loc = "global"
	}

	host := e.Hostname
	if host == "" {
		if e.Matcher != "" && e.Matcher != "MATCHER_UNSPECIFIED" {
			host = "[" + e.Matcher + "]"
		} else {
			host = "-"
		}
	}

	certs := make([]string, 0, len(e.Certificates))
	for _, c := range e.Certificates {
		certs = append(certs, resource.ShortName(c))
	}
	certStr := "-"
	if len(certs) > 0 {
		certStr = strings.Join(certs, ", ")
	}

	state := e.State
	if state == "" || state == "SERVING_STATE_UNSPECIFIED" {
		state = "UNKNOWN"
	}
	tone := resource.ToneMuted
	switch state {
	case "ACTIVE":
		tone = resource.ToneOK
	case "PENDING":
		tone = resource.ToneWarn
	}

	updated := shortTime(e.UpdateTime)
	cmd := []string{
		"gcloud", "certificate-manager", "maps", "entries", "describe", short,
		"--map=" + mapShort, "--project=" + scope.Project,
	}
	if loc != "global" {
		cmd = append(cmd, "--location="+loc)
	}

	summary := []resource.Field{
		{Key: "Map", Value: mapShort},
		{Key: "Hostname", Value: host},
		{Key: "Certificates", Value: certStr},
		{Key: "State", Value: state},
		{Key: "Updated", Value: updated},
		{Key: "Created", Value: shortTime(e.CreateTime)},
	}
	if e.Description != "" {
		summary = append(summary, resource.Field{Key: "Description", Value: e.Description})
	}

	return resource.Item{
		ID:         e.Name,
		Name:       short,
		Location:   loc,
		Status:     state,
		StatusTone: tone,
		Columns:    []string{short, host, certStr, updated, state},
		Summary:    summary,
		GcloudCmd:  cmd,
		Raw:        e,
	}
}

func certificateToItem(scope auth.Scope, c *cm.Certificate) resource.Item {
	short := resource.ShortName(c.Name)
	loc := extractLocation(c.Name)
	if loc == "" {
		loc = "global"
	}

	certType := "SELF"
	state := "ACTIVE"
	tone := resource.ToneOK
	var issue string
	if c.Managed != nil {
		certType = "MANAGED"
		if c.Managed.State != "" && c.Managed.State != "STATE_UNSPECIFIED" {
			state = c.Managed.State
		} else {
			state = "UNKNOWN"
		}
		switch state {
		case "ACTIVE":
			tone = resource.ToneOK
		case "PROVISIONING":
			tone = resource.ToneWarn
		case "FAILED":
			tone = resource.ToneErr
		default:
			tone = resource.ToneMuted
		}
		if c.Managed.ProvisioningIssue != nil && c.Managed.ProvisioningIssue.Reason != "" {
			issue = c.Managed.ProvisioningIssue.Reason
			if c.Managed.ProvisioningIssue.Details != "" {
				issue += ": " + c.Managed.ProvisioningIssue.Details
			}
		}
	} else if c.ManagedIdentity != nil {
		certType = "IDENTITY"
	}

	domains := c.SanDnsnames
	if len(domains) == 0 && c.Managed != nil {
		domains = c.Managed.Domains
	}
	domainStr := "-"
	if len(domains) > 0 {
		domainStr = strings.Join(domains, ", ")
	}
	expires := shortTime(c.ExpireTime)

	cmd := []string{"gcloud", "certificate-manager", "certificates", "describe", short, "--project=" + scope.Project}
	if loc != "global" {
		cmd = append(cmd, "--location="+loc)
	}

	summary := []resource.Field{
		{Key: "Location", Value: loc},
		{Key: "Type", Value: certType},
		{Key: "Domains", Value: domainStr},
		{Key: "Expires", Value: expires},
		{Key: "Scope", Value: defaultDash(c.Scope)},
		{Key: "Updated", Value: shortTime(c.UpdateTime)},
	}
	if issue != "" {
		summary = append(summary, resource.Field{Key: "Issue", Value: issue})
	}

	return resource.Item{
		ID:         c.Name,
		Name:       short,
		Location:   loc,
		Status:     state,
		StatusTone: tone,
		Columns:    []string{short, certType, domainStr, expires, state},
		Summary:    summary,
		GcloudCmd:  cmd,
		Raw:        c,
	}
}

func dnsAuthToItem(scope auth.Scope, a *cm.DnsAuthorization) resource.Item {
	short := resource.ShortName(a.Name)
	loc := extractLocation(a.Name)
	if loc == "" {
		loc = "global"
	}

	recName, recData, recType := "-", "-", "CNAME"
	if a.DnsResourceRecord != nil {
		recName = defaultDash(a.DnsResourceRecord.Name)
		recData = defaultDash(a.DnsResourceRecord.Data)
		recType = defaultDash(a.DnsResourceRecord.Type)
	}

	cmd := []string{"gcloud", "certificate-manager", "dns-authorizations", "describe", short, "--project=" + scope.Project}
	if loc != "global" {
		cmd = append(cmd, "--location="+loc)
	}

	return resource.Item{
		ID:         a.Name,
		Name:       short,
		Location:   loc,
		Status:     recType,
		StatusTone: resource.ToneOK,
		Columns:    []string{short, defaultDash(a.Domain), recName, recData, recType},
		Summary: []resource.Field{
			{Key: "Location", Value: loc},
			{Key: "Domain", Value: defaultDash(a.Domain)},
			{Key: "Record", Value: recName},
			{Key: "Data", Value: recData},
			{Key: "Type", Value: defaultDash(a.Type)},
			{Key: "Updated", Value: shortTime(a.UpdateTime)},
		},
		GcloudCmd: cmd,
		Raw:       a,
	}
}

func extractLocation(fullName string) string {
	parts := strings.Split(fullName, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "locations" {
			return parts[i+1]
		}
	}
	return ""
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

func defaultDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
