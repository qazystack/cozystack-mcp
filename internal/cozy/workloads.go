package cozy

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var workloadMonitorGVR = schema.GroupVersionResource{Group: "cozystack.io", Version: "v1alpha1", Resource: "workloadmonitors"}

// Workload is one WorkloadMonitor of an application: Cozystack's own view of whether its pods are up.
type Workload struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Replicas    int64  `json:"replicas,omitempty"`
	MinReplicas int64  `json:"minReplicas,omitempty"`
	Available   int64  `json:"available"`
	Operational bool   `json:"operational"`
}

// Workloads returns the application's WorkloadMonitors (labels apps.cozystack.io/application.{kind,name}).
func (c *Client) Workloads(ctx context.Context, namespace, kind, name string) ([]Workload, error) {
	ns, err := c.ns(namespace)
	if err != nil {
		return nil, err
	}
	sel := fmt.Sprintf("apps.cozystack.io/application.kind=%s,apps.cozystack.io/application.name=%s", kind, name)
	l, err := c.dyn.Resource(workloadMonitorGVR).Namespace(ns).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return nil, err
	}
	out := make([]Workload, 0, len(l.Items))
	for _, it := range l.Items {
		w := Workload{Name: it.GetName()}
		w.Type, _, _ = unstructured.NestedString(it.Object, "spec", "type")
		w.Replicas, _, _ = unstructured.NestedInt64(it.Object, "spec", "replicas")
		w.MinReplicas, _, _ = unstructured.NestedInt64(it.Object, "spec", "minReplicas")
		w.Available, _, _ = unstructured.NestedInt64(it.Object, "status", "availableReplicas")
		w.Operational, _, _ = unstructured.NestedBool(it.Object, "status", "operational")
		out = append(out, w)
	}
	return out, nil
}
