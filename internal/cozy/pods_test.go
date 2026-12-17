package cozy

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestRedact(t *testing.T) {
	in := `login password=hunter2 ok; Authorization: Bearer abcdefghijklmnop; dsn postgres://app:s3cr3t@db:5432/x token: "xyz123"`
	out := Redact(in)
	for _, leak := range []string{"hunter2", "abcdefghijklmnop", "s3cr3t", "xyz123"} {
		if strings.Contains(out, leak) {
			t.Fatalf("%q leaked: %s", leak, out)
		}
	}
	if !strings.Contains(out, "login") || !strings.Contains(out, "postgres://app:") {
		t.Fatalf("too much removed: %s", out)
	}
}

func TestAppPodsFollowsWorkloadMonitorSelector(t *testing.T) {
	wm := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cozystack.io/v1alpha1", "kind": "WorkloadMonitor",
		"metadata": map[string]any{"name": "postgres-db", "namespace": "tenant-a", "labels": map[string]any{
			"apps.cozystack.io/application.kind": "Postgres", "apps.cozystack.io/application.name": "db"}},
		"spec": map[string]any{"selector": map[string]any{"app.kubernetes.io/instance": "postgres-db"}},
	}}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{workloadMonitorGVR: "WorkloadMonitorList"}, wm)
	mk := func(name, inst string, restarts int32, ready bool) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tenant-a", Labels: map[string]string{"app.kubernetes.io/instance": inst}},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "postgres"}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
				Name: "postgres", Image: "pg:17", Ready: ready, RestartCount: restarts,
				State:                corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
			}}}}
	}
	kube := kubefake.NewSimpleClientset(mk("postgres-db-1", "postgres-db", 3, false), mk("postgres-db-2", "postgres-db", 0, true), mk("other-1", "other", 0, true))
	c := NewWithClients(dyn, kube, "tenant-a")
	pods, err := c.AppPods(context.Background(), "", "Postgres", "db", LogOptions{Enabled: true, TailLines: 10, OnlyFailing: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(pods) != 2 || pods[0].Name != "postgres-db-1" {
		t.Fatalf("want the 2 pods of the app, got %+v", pods)
	}
	ct := pods[0].Containers[0]
	if ct.Restarts != 3 || !strings.HasPrefix(ct.LastTerminated, "OOMKilled (exit 137)") || ct.Logs == "" {
		t.Fatalf("failing container details missing: %+v", ct)
	}
	if pods[1].Containers[0].Logs != "" {
		t.Fatal("OnlyFailing: a healthy container must not get logs")
	}
}
