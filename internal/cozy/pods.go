package cozy

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
)

// Pod is what an operator looks at first when an application is not operational.
type Pod struct {
	Name       string      `json:"name"`
	Workload   string      `json:"workload"`
	Phase      string      `json:"phase"`
	Ready      bool        `json:"ready"`
	Node       string      `json:"node,omitempty"`
	StartedAt  string      `json:"startedAt,omitempty"`
	Containers []Container `json:"containers"`
}

type Container struct {
	Name           string `json:"name"`
	Image          string `json:"image"`
	Ready          bool   `json:"ready"`
	Restarts       int32  `json:"restarts"`
	State          string `json:"state"`                    // running / waiting: <reason> / terminated: <reason>
	LastTerminated string `json:"lastTerminated,omitempty"` // e.g. "OOMKilled (exit 137) at 2026-11-20T10:00:00Z"
	Requests       string `json:"requests,omitempty"`
	Limits         string `json:"limits,omitempty"`
	Logs           string `json:"logs,omitempty"`
	PreviousLogs   string `json:"previousLogs,omitempty" jsonschema:"tail of the previous (crashed) instance"`
}

// LogOptions limits what inspect returns: logs are untrusted data and can be large.
type LogOptions struct {
	Enabled     bool
	TailLines   int64
	Container   string
	OnlyFailing bool // logs only for containers that are not ready or have restarted
}

const maxLogBytes = 16 << 10

// AppPods finds the pods of an application through its WorkloadMonitors' selectors.
func (c *Client) AppPods(ctx context.Context, namespace, kind, name string, lo LogOptions) ([]Pod, error) {
	if c.kube == nil {
		return nil, fmt.Errorf("pods are not available with this client")
	}
	ns, err := c.ns(namespace)
	if err != nil {
		return nil, err
	}
	sel := fmt.Sprintf("apps.cozystack.io/application.kind=%s,apps.cozystack.io/application.name=%s", kind, name)
	wms, err := c.dyn.Resource(workloadMonitorGVR).Namespace(ns).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Pod
	for _, wm := range wms.Items {
		m, _, _ := unstructured.NestedStringMap(wm.Object, "spec", "selector")
		if len(m) == 0 {
			continue
		}
		pods, err := c.kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(m).String()})
		if err != nil {
			return nil, err
		}
		for i := range pods.Items {
			p := &pods.Items[i]
			if seen[p.Name] {
				continue
			}
			seen[p.Name] = true
			out = append(out, c.pod(ctx, p, wm.GetName(), lo))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (c *Client) pod(ctx context.Context, p *corev1.Pod, workload string, lo LogOptions) Pod {
	out := Pod{Name: p.Name, Workload: workload, Phase: string(p.Status.Phase), Node: p.Spec.NodeName}
	if p.Status.StartTime != nil {
		out.StartedAt = p.Status.StartTime.UTC().Format("2006-01-02T15:04:05Z")
	}
	for _, cond := range p.Status.Conditions {
		if cond.Type == corev1.PodReady {
			out.Ready = cond.Status == corev1.ConditionTrue
		}
	}
	spec := map[string]corev1.Container{}
	for _, ct := range p.Spec.Containers {
		spec[ct.Name] = ct
	}
	statuses := p.Status.ContainerStatuses
	for _, ct := range p.Spec.InitContainers {
		// native sidecars (restartPolicy Always) run for the pod's whole life, e.g. the CNPG barman plugin
		if ct.RestartPolicy != nil && *ct.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			spec[ct.Name] = ct
			for _, st := range p.Status.InitContainerStatuses {
				if st.Name == ct.Name {
					statuses = append(statuses, st)
				}
			}
		}
	}
	for _, st := range statuses {
		ct := Container{Name: st.Name, Image: st.Image, Ready: st.Ready, Restarts: st.RestartCount, State: state(st.State)}
		if t := st.LastTerminationState.Terminated; t != nil {
			ct.LastTerminated = fmt.Sprintf("%s (exit %d) at %s", t.Reason, t.ExitCode, t.FinishedAt.UTC().Format("2006-01-02T15:04:05Z"))
		}
		if s, ok := spec[st.Name]; ok {
			ct.Requests, ct.Limits = resources(s.Resources.Requests), resources(s.Resources.Limits)
		}
		wantLogs := lo.Enabled && (lo.Container == "" || lo.Container == st.Name) && (!lo.OnlyFailing || !st.Ready || st.RestartCount > 0)
		if wantLogs {
			ct.Logs = c.logs(ctx, p, st.Name, lo.TailLines, false)
			if st.RestartCount > 0 {
				ct.PreviousLogs = c.logs(ctx, p, st.Name, lo.TailLines, true)
			}
		}
		out.Containers = append(out.Containers, ct)
	}
	return out
}

func state(s corev1.ContainerState) string {
	switch {
	case s.Running != nil:
		return "running"
	case s.Waiting != nil:
		return "waiting: " + s.Waiting.Reason
	case s.Terminated != nil:
		return fmt.Sprintf("terminated: %s (exit %d)", s.Terminated.Reason, s.Terminated.ExitCode)
	}
	return "unknown"
}

func resources(l corev1.ResourceList) string {
	var parts []string
	for _, k := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
		if q, ok := l[k]; ok {
			parts = append(parts, fmt.Sprintf("%s=%s", k, q.String()))
		}
	}
	return strings.Join(parts, " ")
}

func (c *Client) logs(ctx context.Context, p *corev1.Pod, container string, tail int64, previous bool) string {
	limit := int64(maxLogBytes)
	r, err := c.kube.CoreV1().Pods(p.Namespace).GetLogs(p.Name, &corev1.PodLogOptions{
		Container: container, TailLines: &tail, LimitBytes: &limit, Previous: previous}).Stream(ctx)
	if err != nil {
		return "(logs unavailable: " + err.Error() + ")"
	}
	defer func() { _ = r.Close() }()
	b, _ := io.ReadAll(io.LimitReader(r, maxLogBytes))
	return Redact(string(b))
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key)["']?\s*[:=]\s*["']?)[^\s"',;&]+`),
	regexp.MustCompile(`(?i)(://[^:/@\s]+:)[^@\s]+(@)`),
}

// Redact masks credential-looking values in log lines. It is a safety net, not a guarantee: logs stay untrusted data.
func Redact(s string) string {
	s = secretPatterns[0].ReplaceAllString(s, "${1}[REDACTED]")
	s = secretPatterns[1].ReplaceAllString(s, "${1}[REDACTED]")
	return secretPatterns[2].ReplaceAllString(s, "${1}[REDACTED]${2}")
}
