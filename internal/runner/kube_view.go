package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Decode only the fields we show. Annotations, commands and environment variables
// can contain credentials, even on objects that aren't Secrets.
type kubeObject struct {
	Metadata struct {
		Name, Namespace, UID, CreationTimestamp string
		OwnerReferences                         []struct{ Kind, Name string }
	}
	Spec struct {
		podSpec
		Template                      struct{ Spec podSpec }
		Replicas                      *int
		Type, ClusterIP, ExternalName string
		Ports                         []struct {
			Port     int
			Protocol string
		}
		Rules []struct{ Host string }
	}
	Status struct {
		Phase, Reason, PodIP                                                  string
		ReadyReplicas, AvailableReplicas, DesiredNumberScheduled, NumberReady int
		Active, Succeeded, Failed                                             int
		Conditions                                                            []struct{ Type, Status, Reason string }
		ContainerStatuses                                                     []struct {
			Name         string
			Ready        bool
			RestartCount int
			State        struct {
				Waiting, Terminated struct{ Reason string }
			}
		}
		NodeInfo     struct{ KubeletVersion, OSImage string }
		LoadBalancer struct {
			Ingress []struct{ IP, Hostname string }
		}
	}
	InvolvedObject                                  struct{ Kind, Name, UID string }
	Type, Reason, Message, LastTimestamp, EventTime string
	Series                                          struct{ LastObservedTime string }
}

type podSpec struct {
	NodeName                   string
	Containers, InitContainers []struct{ Name, Image string }
}

func (k *kubeClient) list(ctx context.Context, kind string, namespaces []string) (string, error) {
	var b strings.Builder
	b.WriteString("NAMESPACE\tNAME\tSTATUS\tCONDITIONS\n")
	for _, ns := range namespaces {
		var list struct{ Items []kubeObject }
		if err := k.read(ctx, kubePath(kind, ns), &list); err != nil {
			return "", err
		}
		for _, obj := range list.Items {
			if ns != "" && obj.Metadata.Namespace != "" && obj.Metadata.Namespace != ns {
				continue
			}
			fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", cmp.Or(obj.Metadata.Namespace, ns, "-"), obj.Metadata.Name, obj.summary(kind), obj.conditions())
		}
	}
	return b.String(), nil
}

func (o *kubeObject) conditions() string {
	var conditions []string
	for _, c := range o.Status.Conditions {
		text := c.Type + "=" + c.Status
		if c.Reason != "" {
			text += " (" + c.Reason + ")"
		}
		conditions = append(conditions, text)
	}
	return cmp.Or(strings.Join(conditions, ", "), "-")
}

func (o *kubeObject) summary(kind string) string {
	s := &o.Status
	switch kind {
	case "pods":
		ready, restarts := 0, 0
		state := cmp.Or(s.Reason, s.Phase)
		for _, c := range s.ContainerStatuses {
			if c.Ready {
				ready++
			}
			restarts += c.RestartCount
			state = cmp.Or(c.State.Waiting.Reason, c.State.Terminated.Reason, state)
		}
		return fmt.Sprintf("%s %d/%d ready, %d restarts", state, ready, len(o.Spec.Containers), restarts)
	case "deployments", "statefulsets":
		desired := 1
		if o.Spec.Replicas != nil {
			desired = *o.Spec.Replicas
		}
		return fmt.Sprintf("%d/%d ready, %d available", s.ReadyReplicas, desired, s.AvailableReplicas)
	case "daemonsets":
		return fmt.Sprintf("%d/%d ready", s.NumberReady, s.DesiredNumberScheduled)
	case "jobs":
		return fmt.Sprintf("%d active, %d succeeded, %d failed", s.Active, s.Succeeded, s.Failed)
	case "nodes":
		return s.NodeInfo.KubeletVersion + " " + s.NodeInfo.OSImage
	case "services":
		parts := []string{o.Spec.Type, cmp.Or(o.Spec.ExternalName, o.Spec.ClusterIP)}
		for _, p := range o.Spec.Ports {
			parts = append(parts, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
		}
		return strings.Join(parts, " ")
	case "ingresses":
		var parts []string
		for _, r := range o.Spec.Rules {
			parts = append(parts, r.Host)
		}
		for _, i := range s.LoadBalancer.Ingress {
			parts = append(parts, cmp.Or(i.IP, i.Hostname))
		}
		return strings.Join(parts, " ")
	case "events":
		return fmt.Sprintf("%s %s %s %s/%s %s", o.eventTime(), o.Type, o.Reason, o.InvolvedObject.Kind, o.InvolvedObject.Name, strings.Join(strings.Fields(o.Message), " "))
	}
	return ""
}

func (o *kubeObject) eventTime() string {
	return cmp.Or(o.Series.LastObservedTime, o.LastTimestamp, o.EventTime, o.Metadata.CreationTimestamp)
}

func (o *kubeObject) details(kind string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s/%s in %s\nCreated: %s\nStatus: %s\nConditions: %s\n", kind, o.Metadata.Name, cmp.Or(o.Metadata.Namespace, "cluster"), o.Metadata.CreationTimestamp, o.summary(kind), o.conditions())
	for _, owner := range o.Metadata.OwnerReferences {
		fmt.Fprintf(&b, "Owner: %s/%s\n", owner.Kind, owner.Name)
	}
	spec := o.Spec.Template.Spec
	if kind == "pods" {
		spec = o.Spec.podSpec
		fmt.Fprintf(&b, "Node: %s  IP: %s\n", spec.NodeName, o.Status.PodIP)
	}
	for _, c := range spec.InitContainers {
		fmt.Fprintf(&b, "Init container: %s (%s)\n", c.Name, c.Image)
	}
	for _, c := range spec.Containers {
		fmt.Fprintf(&b, "Container: %s (%s)\n", c.Name, c.Image)
	}
	for _, c := range o.Status.ContainerStatuses {
		fmt.Fprintf(&b, "%s: ready=%t, %d restarts %s\n", c.Name, c.Ready, c.RestartCount, cmp.Or(c.State.Waiting.Reason, c.State.Terminated.Reason))
	}
	return b.String()
}

func (k *kubeClient) describe(ctx context.Context, kind, ns, path string) (string, error) {
	var obj kubeObject
	if err := k.read(ctx, path, &obj); err != nil {
		return "", err
	}
	if obj.Metadata.UID == "" || (obj.Metadata.Namespace != "" && obj.Metadata.Namespace != ns) {
		return "", errors.New("the Kubernetes API returned an unexpected object")
	}
	q := url.Values{"fieldSelector": {"involvedObject.uid=" + obj.Metadata.UID}}
	var events struct{ Items []kubeObject }
	if err := k.read(ctx, kubePath("events", ns)+"?"+q.Encode(), &events); err != nil {
		return obj.details(kind), err
	}
	slices.SortStableFunc(events.Items, func(a, b kubeObject) int { return strings.Compare(b.eventTime(), a.eventTime()) })
	var b strings.Builder
	b.WriteString(obj.details(kind))
	b.WriteString("Recent events:\n")
	for _, event := range events.Items[:min(10, len(events.Items))] {
		b.WriteString(event.summary("events") + "\n")
	}
	if len(events.Items) == 0 {
		b.WriteString("None.\n")
	}
	return b.String(), nil
}
