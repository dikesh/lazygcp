package compute

import (
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/api/compute/v1"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

type Provider struct {
	factory *auth.ClientFactory
}

func New(factory *auth.ClientFactory) *Provider {
	return &Provider{factory: factory}
}

func (p *Provider) ID() string        { return "gce" }
func (p *Provider) Name() string      { return "Compute Engine" }
func (p *Provider) Aliases() []string { return []string{"compute", "vm", "vms", "instances"} }

func (p *Provider) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "NAME", MinWidth: 16, Weight: 3},
		{Title: "ZONE", MinWidth: 14, Weight: 2},
		{Title: "MACHINE", MinWidth: 12, Weight: 2},
		{Title: "INTERNAL IP", MinWidth: 13, Weight: 2},
		{Title: "EXTERNAL IP", MinWidth: 13, Weight: 2},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
}

func (p *Provider) client(ctx context.Context, scope auth.Scope) (*compute.Service, error) {
	opts, err := p.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	return compute.NewService(ctx, opts...)
}

func (p *Provider) List(ctx context.Context, scope auth.Scope, _ string) ([]resource.Item, error) {
	if scope.Project == "" {
		return nil, fmt.Errorf("no active GCP project; press `p` to select a project")
	}
	svc, err := p.client(ctx, scope)
	if err != nil {
		return nil, err
	}

	var items []resource.Item
	req := svc.Instances.AggregatedList(scope.Project)
	err = req.Pages(ctx, func(resp *compute.InstanceAggregatedList) error {
		for _, scoped := range resp.Items {
			for _, inst := range scoped.Instances {
				items = append(items, instanceToItem(scope, inst))
			}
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
	return svc.Instances.Get(scope.Project, item.Location, item.Name).Context(ctx).Do()
}

func (p *Provider) Actions(scope auth.Scope, item resource.Item) []resource.Action {
	zone := item.Location
	actions := []resource.Action{
		{
			Key:   "s",
			Label: "SSH via IAP tunnel",
			Kind:  resource.ActionExec,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return sshArgs(sc, it)
			},
			ExecCmd: func(sc auth.Scope, it resource.Item) *exec.Cmd {
				args := sshArgs(sc, it)
				return exec.Command(args[0], args[1:]...)
			},
		},
	}

	if strings.EqualFold(item.Status, "RUNNING") {
		actions = append(actions,
			resource.Action{
				Key:   "x",
				Label: "Stop instance",
				Kind:  resource.ActionDestructive,
				GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
					return []string{"gcloud", "compute", "instances", "stop", it.Name, "--zone=" + it.Location, "--project=" + sc.Project}
				},
				Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
					svc, err := p.client(ctx, sc)
					if err != nil {
						return resource.ActionResult{}, err
					}
					if _, err := svc.Instances.Stop(sc.Project, zone, it.Name).Context(ctx).Do(); err != nil {
						return resource.ActionResult{}, err
					}
					return resource.ActionResult{Message: "Stopping " + it.Name, Refresh: true}, nil
				},
			},
			resource.Action{
				Key:   "R",
				Label: "Reset instance",
				Kind:  resource.ActionDestructive,
				GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
					return []string{"gcloud", "compute", "instances", "reset", it.Name, "--zone=" + it.Location, "--project=" + sc.Project}
				},
				Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
					svc, err := p.client(ctx, sc)
					if err != nil {
						return resource.ActionResult{}, err
					}
					if _, err := svc.Instances.Reset(sc.Project, zone, it.Name).Context(ctx).Do(); err != nil {
						return resource.ActionResult{}, err
					}
					return resource.ActionResult{Message: "Resetting " + it.Name, Refresh: true}, nil
				},
			},
		)
	} else {
		actions = append(actions, resource.Action{
			Key:   "S",
			Label: "Start instance",
			Kind:  resource.ActionMutate,
			GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
				return []string{"gcloud", "compute", "instances", "start", it.Name, "--zone=" + it.Location, "--project=" + sc.Project}
			},
			Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
				svc, err := p.client(ctx, sc)
				if err != nil {
					return resource.ActionResult{}, err
				}
				if _, err := svc.Instances.Start(sc.Project, zone, it.Name).Context(ctx).Do(); err != nil {
					return resource.ActionResult{}, err
				}
				return resource.ActionResult{Message: "Starting " + it.Name, Refresh: true}, nil
			},
		})
	}

	actions = append(actions, resource.Action{
		Key:   "D",
		Label: "Delete instance",
		Kind:  resource.ActionDestructive,
		GcloudCmd: func(sc auth.Scope, it resource.Item) []string {
			return []string{"gcloud", "compute", "instances", "delete", it.Name, "--zone=" + it.Location, "--project=" + sc.Project}
		},
		Run: func(ctx context.Context, sc auth.Scope, it resource.Item) (resource.ActionResult, error) {
			svc, err := p.client(ctx, sc)
			if err != nil {
				return resource.ActionResult{}, err
			}
			if _, err := svc.Instances.Delete(sc.Project, zone, it.Name).Context(ctx).Do(); err != nil {
				return resource.ActionResult{}, err
			}
			return resource.ActionResult{Message: "Deleting " + it.Name, Refresh: true}, nil
		},
	})

	return actions
}

func sshArgs(sc auth.Scope, it resource.Item) []string {
	args := []string{"gcloud", "compute", "ssh", it.Name, "--zone=" + it.Location, "--project=" + sc.Project, "--tunnel-through-iap"}
	if sc.ConfigName != "" {
		args = append(args, "--configuration="+sc.ConfigName)
	}
	return args
}

func instanceToItem(scope auth.Scope, inst *compute.Instance) resource.Item {
	zone := resource.ShortName(inst.Zone)
	machine := resource.ShortName(inst.MachineType)
	internalIP, externalIP := "-", "-"
	if len(inst.NetworkInterfaces) > 0 {
		ni := inst.NetworkInterfaces[0]
		if ni.NetworkIP != "" {
			internalIP = ni.NetworkIP
		}
		if len(ni.AccessConfigs) > 0 && ni.AccessConfigs[0].NatIP != "" {
			externalIP = ni.AccessConfigs[0].NatIP
		}
	}

	sa := "-"
	if len(inst.ServiceAccounts) > 0 {
		sa = inst.ServiceAccounts[0].Email
	}
	disk := "-"
	if len(inst.Disks) > 0 {
		d := inst.Disks[0]
		disk = fmt.Sprintf("%d GB %s", d.DiskSizeGb, strings.ToLower(d.Type))
	}
	tags := "-"
	if inst.Tags != nil && len(inst.Tags.Items) > 0 {
		tags = strings.Join(inst.Tags.Items, ", ")
	}

	tone := statusTone(inst.Status)
	idStr := strconv.FormatUint(inst.Id, 10)
	it := resource.Item{
		ID:         zone + "/" + inst.Name,
		Name:       inst.Name,
		Location:   zone,
		Status:     inst.Status,
		StatusTone: tone,
		Columns:    []string{inst.Name, zone, machine, internalIP, externalIP, inst.Status},
		Summary: []resource.Field{
			{Key: "Zone", Value: zone},
			{Key: "Machine", Value: machine},
			{Key: "Internal IP", Value: internalIP},
			{Key: "External IP", Value: externalIP},
			{Key: "Service Acct", Value: sa},
			{Key: "Boot Disk", Value: disk},
			{Key: "Tags", Value: tags},
			{Key: "Created", Value: trimTime(inst.CreationTimestamp)},
		},
		CopyFields: extractInstanceCopyFields(inst, idStr),
		LogFilter:  fmt.Sprintf(`resource.type="gce_instance" AND resource.labels.instance_id="%s"`, idStr),
		Raw:       inst,
		Meta:      map[string]string{"instance_id": idStr},
	}
	it.GcloudCmd = sshArgs(scope, it)
	return it
}

func extractInstanceCopyFields(inst *compute.Instance, idStr string) []resource.Field {
	fields := []resource.Field{{Key: "Instance ID", Value: idStr}}
	if len(inst.Labels) > 0 {
		keys := make([]string, 0, len(inst.Labels))
		for k := range inst.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fields = append(fields, resource.Field{Key: "label:" + k, Value: inst.Labels[k]})
		}
	}
	if inst.Metadata != nil {
		for _, item := range inst.Metadata.Items {
			if item == nil || item.Value == nil || item.Key == "" {
				continue
			}
			fields = append(fields, resource.Field{
				Key:       "meta:" + item.Key,
				Value:     *item.Value,
				Sensitive: resource.IsSensitiveKey(item.Key),
			})
		}
	}
	return fields
}

func statusTone(status string) resource.StatusTone {
	switch strings.ToUpper(status) {
	case "RUNNING":
		return resource.ToneOK
	case "PROVISIONING", "STAGING", "STOPPING", "SUSPENDING", "REPAIRING":
		return resource.ToneWarn
	case "TERMINATED", "STOPPED", "SUSPENDED":
		return resource.ToneMuted
	default:
		return resource.ToneErr
	}
}

func trimTime(ts string) string {
	if len(ts) >= 19 {
		return strings.ReplaceAll(ts[:19], "T", " ")
	}
	if ts == "" {
		return "-"
	}
	return ts
}
